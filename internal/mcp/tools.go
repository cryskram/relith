package mcp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/cryskram/relith/internal/contextstore"
	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/indexer"
	"github.com/cryskram/relith/internal/search"
)

const (
	maxFileLines = 2000
	maxFileBytes = 10 * 1024 * 1024
)

func (s *Server) findRepo(ctx context.Context, repoName string) (db.Repository, error) {
	repos, err := s.queries.ListRepos(ctx)
	if err != nil {
		return db.Repository{}, fmt.Errorf("list repos: %w", err)
	}
	if len(repos) == 0 {
		return db.Repository{}, errors.New(noReposHelp)
	}
	if repoName == "" {
		return db.Repository{}, errors.New("repo_name is required")
	}

	var exact, folded []db.Repository
	for _, repo := range repos {
		if repo.Name == repoName {
			exact = append(exact, repo)
		} else if strings.EqualFold(repo.Name, repoName) {
			folded = append(folded, repo)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return db.Repository{}, fmt.Errorf("repository name %q is ambiguous; use a unique registered name", repoName)
	}
	if len(folded) == 1 {
		return folded[0], nil
	}
	if len(folded) > 1 {
		return db.Repository{}, fmt.Errorf("repository name %q is ambiguous; use the exact registered spelling", repoName)
	}
	return db.Repository{}, fmt.Errorf("repository not found: %s; use list_repositories to find the registered name", repoName)
}

// repoFilter resolves the optional repo_name parameter. Without it, the result
// is empty.
func (s *Server) repoFilter(ctx context.Context, params map[string]any) (db.Repository, error) {
	name := strParam(params, "repo_name")
	if name == "" {
		return db.Repository{}, nil
	}
	return s.findRepo(ctx, name)
}

// findFile resolves the repo_name and path parameters.
func (s *Server) findFile(ctx context.Context, params map[string]any) (db.Repository, db.Document, error) {
	repo, err := s.findRepo(ctx, strParam(params, "repo_name"))
	if err != nil {
		return repo, db.Document{}, err
	}
	doc, err := s.findDocument(ctx, repo, strParam(params, "path"))
	return repo, doc, err
}

func (s *Server) findDocument(ctx context.Context, repo db.Repository, path string) (db.Document, error) {
	if path == "" {
		return db.Document{}, errors.New("path is required")
	}
	doc, err := s.queries.GetDocumentByPath(ctx, db.GetDocumentByPathParams{RepoID: repo.ID, Path: filepath.Clean(path)})
	if errors.Is(err, sql.ErrNoRows) {
		return doc, fmt.Errorf("file not found: %s in %s", path, repo.Name)
	}
	return doc, err
}

// none explains an empty result, which may just mean nothing is indexed yet.
func (s *Server) none(ctx context.Context, message, notes string) CallToolResult {
	if repos, err := s.queries.ListRepos(ctx); err == nil && len(repos) == 0 {
		message += " (" + noReposHelp + ")"
	}
	return s.textContent(message + "\n" + notes)
}

func (s *Server) handleSearchCode(ctx context.Context, params map[string]any) CallToolResult {
	query := strParam(params, "query")
	if query == "" {
		return s.errorContent("query is required")
	}
	repo, err := s.repoFilter(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	files, total, err := s.searcher.SearchFiles(ctx, query, max(intParam(params, "max_results", 5), 1), search.Filters{
		RepoName:   repo.Name,
		Language:   strParam(params, "language"),
		PathPrefix: strParam(params, "path"),
	})
	if err != nil {
		return s.errorContent(err.Error())
	}
	var docIDs []int64
	for _, f := range files {
		docIDs = append(docIDs, f.DocumentID)
	}
	notes := s.writeNotes(ctx, repo.ID, query, docIDs, true)
	if len(files) == 0 {
		return s.none(ctx, "No results found in code.", notes)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Showing %d of %d files, best first:\n", len(files), total)
	for _, f := range files {
		partial := ""
		if f.Partial {
			partial = " (partial: only some of the words)"
		}
		fmt.Fprintf(&sb, "\n[%s] %s:%d%s\n%s\n", f.RepoName, f.Path, f.Line, partial, strings.TrimRight(f.Content, "\n"))
		if len(f.MoreLines) > 0 {
			fmt.Fprintf(&sb, "(also at line %s)\n", lineList(f.MoreLines))
		}
	}
	return s.textContent(sb.String() + notes)
}

// maxLineList bounds how many line numbers lineList names.
const maxLineList = 8

func lineList(lines []int) string {
	var parts []string
	for _, line := range lines[:min(len(lines), maxLineList)] {
		parts = append(parts, strconv.Itoa(line))
	}
	list := strings.Join(parts, ", ")
	if more := len(lines) - maxLineList; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	return list
}

func (s *Server) handleGetFileOutline(ctx context.Context, params map[string]any) CallToolResult {
	repo, doc, err := s.findFile(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Outline of %s/%s (%s, %d bytes)\n", repo.Name, doc.Path, doc.Language.String, doc.Size)
	for _, section := range []struct{ title, query string }{
		{"Symbols", `SELECT line, name || ' (' || kind || ')' FROM symbols WHERE doc_id = ? ORDER BY line`},
		{"Calls", `SELECT line, name FROM refs WHERE doc_id = ? ORDER BY line LIMIT 40`},
	} {
		fmt.Fprintf(&sb, "\n%s:\n", section.title)
		if err := s.writeLines(ctx, &sb, section.query, doc.ID); err != nil {
			return s.errorContent(fmt.Sprintf("read outline: %v", err))
		}
	}
	sb.WriteString(s.notes(ctx, repo.ID, "", doc.ID))
	return s.textContent(sb.String())
}

// writeLines prints rows of (line number, text).
func (s *Server) writeLines(ctx context.Context, sb *strings.Builder, query string, docID int64) error {
	rows, err := s.db.QueryContext(ctx, query, docID)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for ; rows.Next(); count++ {
		var line int
		var text string
		if err := rows.Scan(&line, &text); err != nil {
			return err
		}
		fmt.Fprintf(sb, "%5d  %s\n", line, text)
	}
	if count == 0 {
		sb.WriteString("  (none)\n")
	}
	return rows.Err()
}

func (s *Server) handleGetFileContent(ctx context.Context, params map[string]any) CallToolResult {
	repo, doc, err := s.findFile(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	content, err := indexer.ReadFileContent(filepath.Join(repo.Path, doc.Path), maxFileBytes)
	if err != nil {
		return s.errorContent(fmt.Sprintf("read file: %v", err))
	}
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	start := max(intParam(params, "start_line", 1), 1)
	if start > len(lines) {
		return s.errorContent(fmt.Sprintf("%s has %d lines", doc.Path, len(lines)))
	}
	end := min(max(intParam(params, "end_line", len(lines)), start), len(lines), start+maxFileLines-1)

	var sb strings.Builder
	// Notes go first: below the code they would look like a part of it.
	fmt.Fprintf(&sb, "File: %s (lines %d-%d of %d)\n%s\n", doc.Path, start, end, len(lines), s.notes(ctx, repo.ID, "", doc.ID))
	sb.WriteString(strings.Join(lines[start-1:end], "\n"))
	if end-start+1 == maxFileLines && end < len(lines) {
		fmt.Fprintf(&sb, "\n\n(cut after %d lines; continue with start_line=%d)", maxFileLines, end+1)
	}
	return s.textContent(sb.String())
}

func (s *Server) handleListRepos(ctx context.Context, params map[string]any) CallToolResult {
	repos, err := s.queries.ListRepos(ctx)
	if err != nil {
		return s.errorContent(fmt.Sprintf("failed to list repos: %v", err))
	}

	if len(repos) == 0 {
		return s.textContent("No repositories tracked. Add one with `relith repo add <path>`.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Tracked repositories (%d):\n\n", len(repos))
	for _, r := range repos {
		lastIndexed := "never"
		if r.LastIndexedAt.Valid {
			lastIndexed = r.LastIndexedAt.Time.Format("2006-01-02 15:04:05")
		}
		fmt.Fprintf(&sb, "  ID:      %d\n", r.ID)
		fmt.Fprintf(&sb, "  Name:    %s\n", r.Name)
		fmt.Fprintf(&sb, "  Path:    %s\n", r.Path)
		fmt.Fprintf(&sb, "  Status:  %s\n", r.Status)
		fmt.Fprintf(&sb, "  Files:   %d\n", r.FileCount)
		fmt.Fprintf(&sb, "  Indexed: %s\n", lastIndexed)
		sb.WriteString("\n")
	}

	return s.textContent(sb.String())
}

func (s *Server) handleSaveContext(ctx context.Context, params map[string]any) CallToolResult {
	repoName := strParam(params, "repo_name")
	kind := strParam(params, "kind")
	title := strParam(params, "title")
	content := strParam(params, "content")
	id := intParam(params, "id", 0)
	// Taking a bad id for a missing one would save a duplicate.
	if params["id"] != nil && id == 0 {
		return s.errorContent("id must be a positive integer; leave it out to save a new note")
	}
	if repoName == "" {
		return s.errorContent("repo_name is required")
	}
	if id == 0 && (kind == "" || title == "" || content == "") {
		return s.errorContent("kind, title, and content are required for a new note")
	}

	repo, err := s.findRepo(ctx, repoName)
	if err != nil {
		return s.errorContent(err.Error())
	}
	entry, err := s.contextStore.Save(ctx, contextstore.SaveRequest{
		ID:      int64(id),
		RepoID:  repo.ID,
		Kind:    kind,
		Title:   title,
		Content: content,
		Path:    strParam(params, "path"),
		Source:  strParam(params, "source"),
		Author:  s.clientName,
	})
	if err != nil {
		return s.errorContent(fmt.Sprintf("save context: %v", err))
	}
	return s.jsonContent(entry)
}

func (s *Server) handleArchiveContext(ctx context.Context, params map[string]any) CallToolResult {
	repoName := strParam(params, "repo_name")
	entryID := intParam(params, "id", 0)
	if repoName == "" || entryID <= 0 {
		return s.errorContent("repo_name and positive id are required")
	}
	repo, err := s.findRepo(ctx, repoName)
	if err != nil {
		return s.errorContent(err.Error())
	}
	if err := s.contextStore.Archive(ctx, repo.ID, int64(entryID)); err != nil {
		return s.errorContent(fmt.Sprintf("archive context: %v", err))
	}
	return s.textContent(fmt.Sprintf(`{"id":%d,"repo_name":%q,"status":"archived"}`, entryID, repo.Name))
}

func (s *Server) handleGetRepoSummary(ctx context.Context, params map[string]any) CallToolResult {
	repo, err := s.findRepo(ctx, strParam(params, "repo_name"))
	if err != nil {
		return s.errorContent(err.Error())
	}
	docs, err := s.queries.ListDocuments(ctx, repo.ID)
	if err != nil {
		return s.errorContent(fmt.Sprintf("list documents: %v", err))
	}
	chunks, err := s.queries.CountRepoChunks(ctx, repo.ID)
	if err != nil {
		return s.errorContent(fmt.Sprintf("count chunks: %v", err))
	}
	lastIndexed := "never"
	if repo.LastIndexedAt.Valid {
		lastIndexed = repo.LastIndexedAt.Time.Format("2006-01-02 15:04:05")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Repository: %s\nPath: %s\nStatus: %s\nFiles: %d\nChunks: %d\nLast indexed: %s\n",
		repo.Name, repo.Path, repo.Status, len(docs), chunks, lastIndexed)
	if len(docs) > 0 {
		sb.WriteByte('\n')
		writeLanguages(&sb, docs)
	}
	return s.textContent(sb.String())
}

func (s *Server) handleGetFileTree(ctx context.Context, params map[string]any) CallToolResult {
	repoName := strParam(params, "repo_name")
	if repoName == "" {
		return s.errorContent("repo_name is required")
	}
	dir := strings.Trim(filepath.ToSlash(filepath.Clean(strParam(params, "path"))), "/")
	prefix := ""
	if dir != "." && dir != "" {
		prefix = dir + "/"
	}

	repo, err := s.findRepo(ctx, repoName)
	if err != nil {
		return s.errorContent(err.Error())
	}

	paths, err := s.queries.ListDocPathsByPrefix(ctx, db.ListDocPathsByPrefixParams{
		RepoID: repo.ID,
		Prefix: filepath.FromSlash(prefix),
	})
	if err != nil {
		return s.errorContent(fmt.Sprintf("list paths failed: %v", err))
	}
	if len(paths) == 0 {
		return s.textContent(fmt.Sprintf("No directory %s/%s in the index.", repo.Name, prefix))
	}

	type entry struct {
		name  string
		isDir bool
	}
	seen := map[string]entry{}
	for _, p := range paths {
		name, _, isDir := strings.Cut(filepath.ToSlash(p)[len(prefix):], "/")
		seen[name] = entry{name: name, isDir: isDir}
	}

	var dirs, files []entry
	for _, e := range seen {
		if e.isDir {
			dirs = append(dirs, e)
		} else {
			files = append(files, e)
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].name < dirs[j].name })
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })

	var sb strings.Builder
	fmt.Fprintf(&sb, "File Tree: %s/%s\n", repo.Name, prefix)
	fmt.Fprintf(&sb, "  %d directories, %d files\n\n", len(dirs), len(files))
	for _, d := range dirs {
		fmt.Fprintf(&sb, "  [DIR]  %s/\n", d.name)
	}
	for _, f := range files {
		fmt.Fprintf(&sb, "  [FILE] %s\n", f.name)
	}
	return s.textContent(sb.String())
}
