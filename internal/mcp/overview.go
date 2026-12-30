package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cryskram/relith/internal/db"
)

// maxOverviewRows bounds each list about one repository.
const maxOverviewRows = 10

func (s *Server) handleGetOverview(ctx context.Context, params map[string]any) CallToolResult {
	name, dir := strParam(params, "repo_name"), strParam(params, "path")
	if name == "" && dir == "" {
		return s.allRepos(ctx)
	}
	repo, err := s.findRepo(ctx, name)
	if err != nil {
		return s.errorContent(err.Error())
	}
	describe := func() (string, error) { return s.describeRepo(ctx, repo) }
	if dir != "" {
		describe = func() (string, error) { return s.listDirectory(ctx, repo, dir) }
	}
	text, err := describe()
	if err != nil {
		return s.errorContent(err.Error())
	}
	return s.textContent(text)
}

func (s *Server) allRepos(ctx context.Context) CallToolResult {
	repos, err := s.queries.ListRepos(ctx)
	if err != nil {
		return s.errorContent(fmt.Sprintf("list repositories: %v", err))
	}
	if len(repos) == 0 {
		return s.textContent(noReposHelp)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s:\n", plural(len(repos), "repository", "repositories"))
	for _, r := range repos {
		sb.WriteString(repoLine(r) + "\n")
	}
	return s.textContent(sb.String())
}

func repoLine(r db.Repository) string {
	indexed := "never indexed"
	if r.LastIndexedAt.Valid {
		indexed = "indexed " + r.LastIndexedAt.Time.Format("2006-01-02 15:04")
	}
	return fmt.Sprintf("%s: %s, %s, %s, %s", r.Name, plural(int(r.FileCount), "file", "files"), r.Status, indexed, r.Path)
}

func (s *Server) describeRepo(ctx context.Context, repo db.Repository) (string, error) {
	docs, err := s.queries.ListDocuments(ctx, repo.ID)
	if err != nil {
		return "", fmt.Errorf("list documents: %w", err)
	}
	repo.FileCount = int64(len(docs))
	var sb strings.Builder
	sb.WriteString(repoLine(repo) + "\n")
	if len(docs) == 0 {
		sb.WriteString("Run `relith index` first.\n")
		return sb.String(), nil
	}

	languages, dirs := map[string]int{}, map[string]int{}
	for _, d := range docs {
		languages[cmp.Or(d.Language.String, "unknown")]++
		dirs[filepath.Dir(d.Path)]++
	}
	writeCounts(&sb, "Languages (files)", languages)
	writeCounts(&sb, "Largest directories (files)", dirs)

	hubs, err := s.queries.GetHubFiles(ctx, db.GetHubFilesParams{RepoID: repo.ID, MaxResults: maxOverviewRows})
	if err != nil {
		return "", fmt.Errorf("find connected files: %w", err)
	}
	if len(hubs) > 0 {
		sb.WriteString("\nMost connected files (links):\n")
		for _, h := range hubs {
			fmt.Fprintf(&sb, "%4d  %s\n", h.EdgeCount, h.Path)
		}
	}
	entries, err := s.entryPoints(ctx, repo.ID)
	if err != nil {
		return "", fmt.Errorf("find entry points: %w", err)
	}
	writeCounts(&sb, "Entry points, which import others and are imported by none (imports)", entries)
	if err := s.writeConnectedRepos(ctx, &sb, repo.ID); err != nil {
		return "", err
	}
	return sb.String(), nil
}

// writeCounts lists the highest counts under a title, and nothing without any.
func writeCounts(sb *strings.Builder, title string, counts map[string]int) {
	if len(counts) == 0 {
		return
	}
	names := sortedByCount(counts)
	shown := names[:min(len(names), maxOverviewRows)]
	sb.WriteString("\n" + title)
	writeCut(sb, len(shown), len(names))
	for _, name := range shown {
		fmt.Fprintf(sb, "%4d  %s\n", counts[name], name)
	}
}

func (s *Server) listDirectory(ctx context.Context, repo db.Repository, dir string) (string, error) {
	prefix := strings.Trim(filepath.ToSlash(filepath.Clean(dir)), "/") + "/"
	if prefix == "./" || prefix == "/" {
		prefix = ""
	}
	paths, err := s.queries.ListDocPathsByPrefix(ctx, db.ListDocPathsByPrefixParams{
		RepoID: repo.ID,
		Prefix: filepath.FromSlash(prefix),
	})
	if err != nil {
		return "", fmt.Errorf("list paths: %w", err)
	}
	if len(paths) == 0 {
		if _, err := s.findDocument(ctx, repo, dir); err == nil {
			return "", fmt.Errorf("%s is a file; use get_file_outline or get_file_content", dir)
		}
		return "", errors.New("No directory " + dir + " in the index of " + repo.Name)
	}
	var dirs, files []string
	for _, p := range paths {
		name, _, isDir := strings.Cut(filepath.ToSlash(p)[len(prefix):], "/")
		if !isDir {
			files = append(files, name)
		} else if !slices.Contains(dirs, name+"/") {
			dirs = append(dirs, name+"/")
		}
	}
	title := repo.Name
	if prefix != "" {
		title += "/" + prefix
	}
	return fmt.Sprintf("%s: %s, %s\n%s\n", title, plural(len(dirs), "directory", "directories"), plural(len(files), "file", "files"),
		strings.Join(slices.Concat(dirs, files), "\n")), nil
}

// entryPoints returns files that import others but are not imported, with their
// number of imports.
func (s *Server) entryPoints(ctx context.Context, repoID int64) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT src.path, dst.path
		FROM graph_edges ge
		JOIN documents src ON src.id = ge.source_doc_id
		JOIN documents dst ON dst.id = ge.target_doc_id
		WHERE ge.repo_id = ? AND ge.kind = 'imports'`, repoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Go imports packages, so one imported file stands for its whole directory.
	unit := func(path string) string {
		if filepath.Ext(path) == ".go" {
			return filepath.Dir(path)
		}
		return path
	}
	imports, imported := map[string]int{}, map[string]bool{}
	for rows.Next() {
		var source, target string
		if err := rows.Scan(&source, &target); err != nil {
			return nil, err
		}
		imports[source]++
		imported[unit(target)] = true
	}
	for path := range imports {
		if imported[unit(path)] {
			delete(imports, path)
		}
	}
	return imports, rows.Err()
}

func sortedByCount(counts map[string]int) []string {
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b))
	})
	return names
}
