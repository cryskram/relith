package mcp

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cryskram/relith/internal/db"
)

const (
	outbound = "outbound"
	inbound  = "inbound"

	// maxTracedFiles bounds trace_dependency however deep it recurses.
	maxTracedFiles = 200
)

type neighbor struct {
	docID  int64
	path   string
	kind   string
	weight int64
}

// neighbors returns a file's direct dependencies (outbound) or dependents
// (inbound), imports first. It drains the rows before returning: the database
// has a single connection, so callers could not query again otherwise.
func (s *Server) neighbors(ctx context.Context, docID int64, direction string, limit int) ([]neighbor, error) {
	self, other := "source_doc_id", "target_doc_id"
	if direction == inbound {
		self, other = other, self
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.id, d.path, ge.kind, ge.weight
		FROM graph_edges ge JOIN documents d ON d.id = ge.`+other+`
		WHERE ge.`+self+` = ?
		ORDER BY ge.kind, ge.weight DESC, d.path LIMIT ?`, docID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var found []neighbor
	for rows.Next() {
		var n neighbor
		if err := rows.Scan(&n.docID, &n.path, &n.kind, &n.weight); err != nil {
			return nil, err
		}
		found = append(found, n)
	}
	return found, rows.Err()
}

func (s *Server) handleGetRelatedFiles(ctx context.Context, params map[string]any) CallToolResult {
	repo, doc, err := s.findFile(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	return s.relatedFiles(ctx, repo, doc, intParam(params, "max_results", 12))
}

func (s *Server) relatedFiles(ctx context.Context, repo db.Repository, doc db.Document, maxResults int) CallToolResult {
	rows, err := s.queries.GetDocumentNeighbors(ctx, db.GetDocumentNeighborsParams{DocID: doc.ID, MaxResults: int64(maxResults)})
	if err != nil {
		return s.errorContent(fmt.Sprintf("query graph: %v", err))
	}
	if len(rows) == 0 {
		return s.textContent(fmt.Sprintf("No files are linked to %s.", doc.Path))
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Files linked to %s/%s:\n", repo.Name, doc.Path)
	for _, r := range rows {
		direction, path := "->", r.TargetPath
		if r.TargetID == doc.ID {
			direction, path = "<-", r.SourcePath
		}
		fmt.Fprintf(&sb, "%s %s (%s, weight %d)\n", direction, path, r.Kind, r.Weight)
	}
	return s.textContent(sb.String())
}

func (s *Server) handleListHubFiles(ctx context.Context, params map[string]any) CallToolResult {
	var repoID int64
	if name := strParam(params, "repo_name"); name != "" {
		repo, err := s.findRepo(ctx, name)
		if err != nil {
			return s.errorContent(err.Error())
		}
		repoID = repo.ID
	}
	return s.hubFiles(ctx, repoID, intParam(params, "max_results", 15))
}

func (s *Server) hubFiles(ctx context.Context, repoID int64, maxResults int) CallToolResult {
	hubs, err := s.queries.GetHubFiles(ctx, db.GetHubFilesParams{RepoID: repoID, MaxResults: int64(maxResults)})
	if err != nil {
		return s.errorContent(fmt.Sprintf("query hub files: %v", err))
	}
	if len(hubs) == 0 {
		return s.textContent("No graph edges yet. Run `relith index` first.")
	}
	var sb strings.Builder
	sb.WriteString("Most connected files (number of links):\n")
	for _, h := range hubs {
		fmt.Fprintf(&sb, "%4d  %s", h.EdgeCount, h.Path)
		if repoID == 0 {
			fmt.Fprintf(&sb, "  [%s]", h.RepoName)
		}
		sb.WriteByte('\n')
	}
	return s.textContent(sb.String())
}

func (s *Server) handleQueryGraph(ctx context.Context, params map[string]any) CallToolResult {
	mode := strParam(params, "mode")
	maxResults := intParam(params, "max_results", 20)
	switch mode {
	case "hotspots":
		repo, err := s.findRepo(ctx, strParam(params, "repo_name"))
		if err != nil {
			return s.errorContent(err.Error())
		}
		return s.hubFiles(ctx, repo.ID, maxResults)
	case "neighbors", "path":
		repo, doc, err := s.findFile(ctx, params)
		if err != nil {
			return s.errorContent(err.Error())
		}
		if mode == "neighbors" {
			return s.relatedFiles(ctx, repo, doc, maxResults)
		}
		target, err := s.findDocument(ctx, repo, strParam(params, "target_path"))
		if err != nil {
			return s.errorContent("target_path: " + err.Error())
		}
		return s.graphPath(ctx, repo, doc, target)
	default:
		return s.errorContent(fmt.Sprintf("unknown mode %q (use neighbors, hotspots, or path)", mode))
	}
}

// graphPath finds a shortest dependency chain with a breadth-first search.
func (s *Server) graphPath(ctx context.Context, repo db.Repository, from, to db.Document) CallToolResult {
	next, err := s.repoEdges(ctx, repo.ID)
	if err != nil {
		return s.errorContent(fmt.Sprintf("load graph: %v", err))
	}

	cameFrom := map[int64]int64{from.ID: 0}
	queue := []int64{from.ID}
	for len(queue) > 0 && cameFrom[to.ID] == 0 && from.ID != to.ID {
		id := queue[0]
		queue = queue[1:]
		for _, target := range next[id] {
			if _, seen := cameFrom[target]; !seen {
				cameFrom[target] = id
				queue = append(queue, target)
			}
		}
	}

	header := fmt.Sprintf("Dependency path from %s to %s:\n", from.Path, to.Path)
	if _, reached := cameFrom[to.ID]; !reached {
		return s.textContent(header + "(no path found)")
	}
	var path []string
	for id := to.ID; id != 0; id = cameFrom[id] {
		doc, err := s.queries.GetDocument(ctx, id)
		if err != nil {
			return s.errorContent(fmt.Sprintf("get document: %v", err))
		}
		path = append(path, doc.Path)
	}
	slices.Reverse(path)
	return s.textContent(header + strings.Join(path, "\n-> "))
}

func (s *Server) repoEdges(ctx context.Context, repoID int64) (map[int64][]int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT source_doc_id, target_doc_id FROM graph_edges
		WHERE repo_id = ? ORDER BY source_doc_id, target_doc_id`, repoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	edges := map[int64][]int64{}
	for rows.Next() {
		var source, target int64
		if err := rows.Scan(&source, &target); err != nil {
			return nil, err
		}
		edges[source] = append(edges[source], target)
	}
	return edges, rows.Err()
}

func (s *Server) handleTraceDependency(ctx context.Context, params map[string]any) CallToolResult {
	repo, doc, err := s.findFile(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	var directions []string
	switch direction := strParam(params, "direction"); direction {
	case "", "both":
		directions = []string{outbound, inbound}
	case outbound, inbound:
		directions = []string{direction}
	default:
		return s.errorContent(fmt.Sprintf("unknown direction %q (use outbound, inbound, or both)", direction))
	}
	depth := intParam(params, "depth", 1)
	perFile := intParam(params, "max_results", 20)

	var sb strings.Builder
	fmt.Fprintf(&sb, "Dependencies of %s/%s:\n", repo.Name, doc.Path)
	for _, direction := range directions {
		fmt.Fprintf(&sb, "%s:\n", direction)
		seen := map[int64]bool{doc.ID: true}
		var walk func(docID int64, level int) error
		walk = func(docID int64, level int) error {
			found, err := s.neighbors(ctx, docID, direction, perFile)
			if err != nil {
				return err
			}
			for _, n := range found {
				if seen[n.docID] {
					continue
				}
				if len(seen) > maxTracedFiles {
					return nil
				}
				seen[n.docID] = true
				fmt.Fprintf(&sb, "%s%s (%s, weight %d)\n", strings.Repeat("  ", level+1), n.path, n.kind, n.weight)
				if level < depth {
					if err := walk(n.docID, level+1); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := walk(doc.ID, 0); err != nil {
			return s.errorContent(fmt.Sprintf("trace dependencies: %v", err))
		}
		if len(seen) == 1 {
			sb.WriteString("  (none)\n")
		} else if len(seen) > maxTracedFiles {
			fmt.Fprintf(&sb, "  (stopped after %d files; lower depth or max_results)\n", maxTracedFiles)
		}
	}
	return s.textContent(sb.String())
}

func (s *Server) handleGetArchitecture(ctx context.Context, params map[string]any) CallToolResult {
	repo, err := s.findRepo(ctx, strParam(params, "repo_name"))
	if err != nil {
		return s.errorContent(err.Error())
	}
	maxResults := intParam(params, "max_results", 10)
	docs, err := s.queries.ListDocuments(ctx, repo.ID)
	if err != nil {
		return s.errorContent(fmt.Sprintf("list documents: %v", err))
	}
	if len(docs) == 0 {
		return s.textContent("No files indexed. Run `relith index` first.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Architecture of %s (%d files)\n\n", repo.Name, len(docs))
	writeLanguages(&sb, docs)

	perDir := map[string]int{}
	for _, d := range docs {
		perDir[filepath.Dir(d.Path)]++
	}
	dirs := sortedByCount(perDir)
	sb.WriteString("\nLargest directories:\n")
	for _, dir := range dirs[:min(len(dirs), maxResults)] {
		fmt.Fprintf(&sb, "%4d  %s\n", perDir[dir], dir)
	}

	if hubs := s.hubFiles(ctx, repo.ID, maxResults); !hubs.IsError {
		sb.WriteString("\n" + hubs.Content[0].Text)
	}

	entries, err := s.entryPoints(ctx, repo.ID)
	if err != nil {
		return s.errorContent(fmt.Sprintf("find entry points: %v", err))
	}
	if len(entries) > 0 {
		sb.WriteString("\nEntry points (import others, imported by none):\n")
		for _, path := range sortedByCount(entries)[:min(len(entries), maxResults)] {
			fmt.Fprintf(&sb, "%4d  %s\n", entries[path], path)
		}
	}
	return s.textContent(sb.String())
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

func writeLanguages(sb *strings.Builder, docs []db.Document) {
	counts := map[string]int{}
	for _, d := range docs {
		counts[cmp.Or(d.Language.String, "unknown")]++
	}
	sb.WriteString("Languages:\n")
	for _, lang := range sortedByCount(counts) {
		fmt.Fprintf(sb, "%4d  %s (%.1f%%)\n", counts[lang], lang, float64(counts[lang])/float64(len(docs))*100)
	}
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
