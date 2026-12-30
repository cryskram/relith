package mcp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/cryskram/relith/internal/contextstore"
	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/indexer"
	"github.com/cryskram/relith/internal/reasoning"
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

// repoFilter resolves the optional repo_name parameter to the registered name.
func (s *Server) repoFilter(ctx context.Context, params map[string]any) (string, error) {
	name := strParam(params, "repo_name")
	if name == "" {
		return "", nil
	}
	repo, err := s.findRepo(ctx, name)
	return repo.Name, err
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
func (s *Server) none(ctx context.Context, message string) CallToolResult {
	if repos, err := s.queries.ListRepos(ctx); err == nil && len(repos) == 0 {
		message += " (" + noReposHelp + ")"
	}
	return s.textContent(message)
}

// writeCut tells the client that a listing stopped at max_results.
func writeCut(sb *strings.Builder, shown, maxResults int) {
	if shown >= maxResults {
		fmt.Fprintf(sb, "(stopped at %d; raise max_results or narrow the name for more)\n", maxResults)
	}
}

func (s *Server) handleSearchCode(ctx context.Context, params map[string]any) CallToolResult {
	query := strParam(params, "query")
	if query == "" {
		return s.errorContent("query is required")
	}
	repoName, err := s.repoFilter(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	results, err := s.searcher.SearchWithFilters(ctx, query, intParam(params, "max_results", 20), search.Filters{
		RepoName: repoName,
		Language: strParam(params, "language"),
	})
	if err != nil {
		return s.errorContent(err.Error())
	}
	if len(results) == 0 {
		return s.none(ctx, "No results found.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %d result(s):\n", len(results))
	var docIDs []int64
	for _, r := range results {
		fmt.Fprintf(&sb, "\n[%s] %s:%d\n%s\n", r.RepoName, r.Path, r.Line, r.Content)
		docIDs = append(docIDs, r.DocumentID)
	}
	sb.WriteString(notesText(s.notes(ctx, query, docIDs...)))
	return s.textContent(sb.String())
}

func (s *Server) handleFindReferences(ctx context.Context, params map[string]any) CallToolResult {
	name := strParam(params, "name")
	if name == "" {
		return s.errorContent("name is required")
	}
	repoName, err := s.repoFilter(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	maxResults := intParam(params, "max_results", 50)
	rows, err := s.queries.FindRefs(ctx, db.FindRefsParams{Prefix: name, RepoName: repoName, MaxResults: int64(maxResults)})
	if err != nil {
		return s.errorContent(fmt.Sprintf("find references: %v", err))
	}
	if len(rows) == 0 {
		return s.none(ctx, "No references found matching: "+name)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %d reference(s) to %q:\n", len(rows), name)
	for _, r := range rows {
		fmt.Fprintf(&sb, "[%s] %s:%d: %s\n", r.RepoName, r.Path, r.Line, s.searcher.LineText(ctx, r.DocID, r.Line, r.Col))
	}
	writeCut(&sb, len(rows), maxResults)
	return s.textContent(sb.String())
}

func (s *Server) handleFindSymbol(ctx context.Context, params map[string]any) CallToolResult {
	name := strParam(params, "name")
	if name == "" {
		return s.errorContent("name is required")
	}
	repoName, err := s.repoFilter(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	maxResults := intParam(params, "max_results", 50)
	rows, err := s.queries.FindSymbols(ctx, db.FindSymbolsParams{
		Prefix: name, RepoName: repoName, Kind: strParam(params, "kind"), MaxResults: int64(maxResults),
	})
	if err != nil {
		return s.errorContent(fmt.Sprintf("find symbols: %v", err))
	}
	if len(rows) == 0 {
		return s.none(ctx, "No symbols found matching: "+name)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %d symbol(s) matching %q:\n", len(rows), name)
	for _, r := range rows {
		fmt.Fprintf(&sb, "[%s] %s:%d  %s (%s)\n", r.RepoName, r.Path, r.Line, r.Name, r.Kind)
	}
	writeCut(&sb, len(rows), maxResults)
	return s.textContent(sb.String())
}

// exactSymbols returns the definitions of exactly name, for tools that must not
// confuse Get with GetAll.
func (s *Server) exactSymbols(ctx context.Context, params map[string]any) ([]db.FindSymbolsRow, error) {
	name := strParam(params, "name")
	if name == "" {
		return nil, errors.New("name is required")
	}
	repoName, err := s.repoFilter(ctx, params)
	if err != nil {
		return nil, err
	}
	// Results are ordered by length, so exact matches come first.
	rows, err := s.queries.FindSymbols(ctx, db.FindSymbolsParams{
		Prefix: name, RepoName: repoName, Kind: strings.ToLower(strParam(params, "kind")), MaxResults: 200,
	})
	if err != nil {
		return nil, fmt.Errorf("find symbols: %w", err)
	}
	var exact []db.FindSymbolsRow
	for _, row := range rows {
		if row.Name == name {
			exact = append(exact, row)
		}
	}
	return exact, nil
}

func (s *Server) handleGetSymbolDefinition(ctx context.Context, params map[string]any) CallToolResult {
	rows, err := s.exactSymbols(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	name := strParam(params, "name")
	if len(rows) == 0 {
		return s.none(ctx, "No symbol definitions found matching: "+name)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Definition(s) of %q:\n", name)
	var docIDs []int64
	for _, row := range rows[:min(len(rows), intParam(params, "max_results", 10))] {
		fmt.Fprintf(&sb, "\n[%s] %s:%d (%s)\n", row.RepoName, row.Path, row.Line, row.Kind)
		docIDs = append(docIDs, row.DocID)
		content, err := indexer.ReadFileContent(filepath.Join(row.RepoPath, row.Path), maxFileBytes)
		if err != nil {
			fmt.Fprintf(&sb, "(source unavailable: %v)\n", err)
			continue
		}
		sb.WriteString(lineWindow(content, int(row.Line), 3, 15))
	}
	sb.WriteString(notesText(s.notes(ctx, name, docIDs...)))
	return s.textContent(sb.String())
}

// lineWindow shows the lines around a one-based line number, marking it.
func lineWindow(content string, line, before, after int) string {
	lines := strings.Split(content, "\n")
	var sb strings.Builder
	for n := max(line-before, 1); n <= min(line+after, len(lines)); n++ {
		marker := " "
		if n == line {
			marker = ">"
		}
		fmt.Fprintf(&sb, "%s %4d | %s\n", marker, n, lines[n-1])
	}
	return sb.String()
}

func (s *Server) handleFindCallees(ctx context.Context, params map[string]any) CallToolResult {
	rows, err := s.exactSymbols(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	name := strParam(params, "name")
	maxResults := intParam(params, "max_results", 15)

	var sb strings.Builder
	for _, sym := range rows {
		callees, err := s.calleesInFile(ctx, sym.DocID, name, maxResults)
		if err != nil {
			return s.errorContent(fmt.Sprintf("find callees: %v", err))
		}
		if len(callees) > 0 {
			fmt.Fprintf(&sb, "[%s] %s:%d calls: %s\n", sym.RepoName, sym.Path, sym.Line, strings.Join(callees, ", "))
		}
	}
	if sb.Len() == 0 {
		return s.none(ctx, "No callees found for: "+name)
	}
	return s.textContent(fmt.Sprintf("Calls made in the file(s) defining %q:\n%s", name, sb.String()))
}

func (s *Server) calleesInFile(ctx context.Context, docID int64, except string, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT name, COUNT(*) AS calls FROM refs WHERE doc_id = ? AND name != ?
		GROUP BY name ORDER BY calls DESC, name LIMIT ?`, docID, except, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var callees []string
	for rows.Next() {
		var name string
		var calls int
		if err := rows.Scan(&name, &calls); err != nil {
			return nil, err
		}
		callees = append(callees, fmt.Sprintf("%s (%d)", name, calls))
	}
	return callees, rows.Err()
}

func (s *Server) handleFindCallers(ctx context.Context, params map[string]any) CallToolResult {
	name := strParam(params, "name")
	if name == "" {
		return s.errorContent("name is required")
	}
	repoName, err := s.repoFilter(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	maxResults := intParam(params, "max_results", 20)
	// Ordered by length, so calls of exactly this name come first.
	rows, err := s.queries.FindRefs(ctx, db.FindRefsParams{Prefix: name, RepoName: repoName, MaxResults: int64(maxResults)})
	if err != nil {
		return s.errorContent(fmt.Sprintf("find callers: %v", err))
	}
	rows = slices.DeleteFunc(rows, func(r db.FindRefsRow) bool { return r.Name != name })
	if len(rows) == 0 {
		return s.none(ctx, "No callers found for: "+name)
	}

	var sb strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&sb, "[%s] %s:%d: %s\n", r.RepoName, r.Path, r.Line, s.searcher.LineText(ctx, r.DocID, r.Line, r.Col))
	}
	writeCut(&sb, len(rows), maxResults)
	return s.textContent(fmt.Sprintf("Callers of %q:\n%s", name, sb.String()))
}

func (s *Server) handleTraceContext(ctx context.Context, params map[string]any) CallToolResult {
	query := strParam(params, "query")
	if query == "" {
		return s.errorContent("query is required")
	}

	repoName, err := s.repoFilter(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	maxResults := intParam(params, "max_results", 8)
	bundle, err := s.reasoner.Trace(ctx, reasoning.TraceRequest{Query: query, RepoName: repoName, MaxResults: maxResults})
	if err != nil {
		return s.errorContent(fmt.Sprintf("trace context failed: %v", err))
	}
	bundle.Notes = s.notes(ctx, strings.Join(bundle.FocusTerms, " "), shownDocuments(bundle, math.MaxInt)...)
	return s.textContent(bundle.Text())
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
	sb.WriteString(notesText(s.notes(ctx, "", doc.ID)))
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
	fmt.Fprintf(&sb, "File: %s (lines %d-%d of %d)\n%s\n", doc.Path, start, end, len(lines), notesText(s.notes(ctx, "", doc.ID)))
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

func (s *Server) handleSearchContext(ctx context.Context, params map[string]any) CallToolResult {
	repoName := strParam(params, "repo_name")
	query := strParam(params, "query")
	if repoName == "" || query == "" {
		return s.errorContent("repo_name and query are required")
	}
	repo, err := s.findRepo(ctx, repoName)
	if err != nil {
		return s.errorContent(err.Error())
	}
	entries, err := s.contextStore.Search(ctx, repo.ID, query, intParam(params, "max_results", contextstore.DefaultSearchLimit))
	if err != nil {
		return s.errorContent(fmt.Sprintf("search context: %v", err))
	}
	return s.jsonContent(entries)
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
