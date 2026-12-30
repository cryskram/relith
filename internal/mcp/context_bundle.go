package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/cryskram/relith/internal/reasoning"
	"github.com/cryskram/relith/internal/search"
)

const (
	defaultContextBundleFiles = 3
	maxContextBundleFiles     = 5
	maxContextBundleChars     = 1200
)

func (s *Server) handleGetContextBundle(ctx context.Context, params map[string]any) CallToolResult {
	query := strParam(params, "query")
	if query == "" {
		return s.errorContent("query is required")
	}

	repoName := strParam(params, "repo_name")
	if repoName != "" {
		repo, err := s.findRepo(ctx, repoName)
		if err != nil {
			return s.errorContent(err.Error())
		}
		repoName = repo.Name
	}

	maxFiles := intParam(params, "max_files", defaultContextBundleFiles)
	if maxFiles <= 0 {
		maxFiles = defaultContextBundleFiles
	}
	if maxFiles > maxContextBundleFiles {
		maxFiles = maxContextBundleFiles
	}
	focusQueries, err := contextBundleFocusQueries(params)
	if err != nil {
		return s.errorContent(err.Error())
	}

	bundle, err := s.reasoner.Trace(ctx, reasoning.TraceRequest{
		Query: query, RepoName: repoName, MaxResults: maxFiles,
	})
	if err != nil {
		return s.errorContent(fmt.Sprintf("context bundle failed: %v", err))
	}
	bundle.SearchHits, err = s.expandContextBundleHits(ctx, bundle, maxFiles, focusQueries)
	if err != nil {
		return s.errorContent(fmt.Sprintf("context bundle search failed: %v", err))
	}
	notes := s.notes(ctx, strings.Join(bundle.FocusTerms, " "), shownDocuments(bundle, maxFiles)...)
	return s.textContent(formatContextBundle(bundle, maxFiles) + notesText(notes))
}

// shownDocuments lists the files formatContextBundle picks: search hits first,
// then related files, up to maxFiles.
func shownDocuments(bundle reasoning.TraceBundle, maxFiles int) []int64 {
	var ids []int64
	for _, hit := range bundle.SearchHits {
		ids = append(ids, hit.DocumentID)
	}
	for _, file := range bundle.RelatedFiles {
		ids = append(ids, file.DocID)
	}
	seen := map[int64]bool{}
	ids = slices.DeleteFunc(ids, func(id int64) bool {
		duplicate := seen[id]
		seen[id] = true
		return duplicate
	})
	return ids[:min(len(ids), maxFiles)]
}

func contextBundleFocusQueries(params map[string]any) ([]string, error) {
	raw, ok := params["focus_queries"]
	if !ok || raw == nil {
		return nil, nil
	}
	var values []any
	switch queries := raw.(type) {
	case []any:
		values = queries
	case []string:
		for _, query := range queries {
			values = append(values, query)
		}
	default:
		return nil, fmt.Errorf("focus_queries must be an array of strings")
	}
	if len(values) > 3 {
		return nil, fmt.Errorf("focus_queries accepts at most 3 subqueries")
	}

	queries := make([]string, 0, len(values))
	for _, value := range values {
		query, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("focus_queries must contain only strings")
		}
		query = strings.TrimSpace(query)
		if query == "" {
			continue
		}
		if len(query) > 256 {
			return nil, fmt.Errorf("focus query exceeds 256 bytes")
		}
		queries = append(queries, query)
	}
	return queries, nil
}

func (s *Server) expandContextBundleHits(ctx context.Context, bundle reasoning.TraceBundle, maxFiles int, focusQueries []string) ([]search.Result, error) {
	maxHits := maxFiles * 2
	seenChunks := make(map[string]bool, maxHits)
	selectedDocuments := make(map[int64]bool, maxFiles)
	perDocument := make(map[int64]int, maxFiles)
	hits := make([]search.Result, 0, maxHits)
	add := func(hit search.Result) bool {
		key := fmt.Sprintf("%d:%d", hit.DocumentID, hit.ChunkIndex)
		if seenChunks[key] || perDocument[hit.DocumentID] >= 2 || len(hits) >= maxHits {
			return false
		}
		if !selectedDocuments[hit.DocumentID] && len(selectedDocuments) >= maxFiles {
			return false
		}
		seenChunks[key] = true
		selectedDocuments[hit.DocumentID] = true
		perDocument[hit.DocumentID]++
		hits = append(hits, hit)
		return true
	}

	queries := focusQueries
	if len(queries) == 0 {
		for _, hit := range bundle.SearchHits {
			add(hit)
		}
		queries = bundle.FocusTerms
	}
	seenQueries := make(map[string]bool, len(queries))
	for _, query := range queries {
		query = strings.TrimSpace(query)
		key := strings.ToLower(query)
		if query == "" || seenQueries[key] {
			continue
		}
		seenQueries[key] = true
		results, err := s.searcher.SearchWithFilters(ctx, query, maxHits, search.Filters{RepoName: bundle.RepoName})
		if err != nil {
			return nil, err
		}
		for _, hit := range results {
			if add(hit) {
				break
			}
		}
		if len(hits) >= maxHits {
			break
		}
	}

	// The trace's combined-query hits are a useful fallback if one or more
	// focus queries had no match or did not fill the bounded bundle.
	for _, hit := range bundle.SearchHits {
		add(hit)
	}
	if len(hits) < maxHits && len(focusQueries) > 0 {
		for _, term := range bundle.FocusTerms {
			results, err := s.searcher.SearchWithFilters(ctx, term, maxHits, search.Filters{RepoName: bundle.RepoName})
			if err != nil {
				return nil, err
			}
			for _, hit := range results {
				add(hit)
			}
			if len(hits) >= maxHits {
				break
			}
		}
	}
	return hits, nil
}

func formatContextBundle(bundle reasoning.TraceBundle, maxFiles int) string {
	type fileExcerpt struct {
		repoName string
		path     string
		language string
		reasons  []string
		snippets []string
	}

	var files []fileExcerpt
	fileIndex := make(map[string]int)
	addFile := func(repoName, path, language, reason, snippet string) {
		key := repoName + "\x00" + path
		if index, ok := fileIndex[key]; ok {
			file := &files[index]
			if snippet != "" && len(file.snippets) < 2 {
				duplicate := false
				for _, existing := range file.snippets {
					if existing == snippet {
						duplicate = true
						break
					}
				}
				if !duplicate {
					file.snippets = append(file.snippets, snippet)
				}
			}
			if reason != "" {
				found := false
				for _, existing := range file.reasons {
					if existing == reason {
						found = true
						break
					}
				}
				if !found {
					file.reasons = append(file.reasons, reason)
				}
			}
			return
		}
		if len(files) >= maxFiles {
			return
		}
		fileIndex[key] = len(files)
		file := fileExcerpt{repoName: repoName, path: path, language: language}
		if snippet != "" {
			file.snippets = []string{snippet}
		}
		if reason != "" {
			file.reasons = []string{reason}
		}
		files = append(files, file)
	}

	// Prefer lexical FTS hits first, then fill remaining slots with structural
	// and graph-ranked files. This avoids returning duplicate excerpts for files
	// that appear in both parts of the trace bundle.
	for _, hit := range bundle.SearchHits {
		addFile(hit.RepoName, hit.Path, hit.Language, "full-text match", hit.Content)
	}
	for _, file := range bundle.RelatedFiles {
		addFile(file.RepoName, file.Path, file.Language, file.Reason, file.Snippet)
	}

	var out strings.Builder
	fmt.Fprintf(&out, "Context bundle for %q", bundle.Query)
	if bundle.RepoName != "" {
		fmt.Fprintf(&out, " (repo: %s)", bundle.RepoName)
	}
	out.WriteString("\n")
	if len(bundle.FocusTerms) > 0 {
		fmt.Fprintf(&out, "Focus terms: %s\n", strings.Join(bundle.FocusTerms, ", "))
	}

	selectedFiles := make(map[string]bool, len(files))
	if len(files) == 0 {
		out.WriteString("\nNo matching code context found.\n")
	} else {
		out.WriteString("\nRelevant files and excerpts:\n")
		for i, file := range files {
			selectedFiles[contextBundleFileKey(file.repoName, file.path)] = true
			fmt.Fprintf(&out, "\n%d. Repo: %s\n   Path: %s\n", i+1, file.repoName, file.path)
			if file.language != "" {
				fmt.Fprintf(&out, "   Language: %s\n", file.language)
			}
			if len(file.reasons) > 0 {
				fmt.Fprintf(&out, "   Match: %s\n", strings.Join(file.reasons, ", "))
			}
			for _, snippet := range file.snippets {
				writeBoundedExcerpt(&out, snippet, maxContextBundleChars)
			}
		}
	}

	if len(bundle.Symbols) > 0 {
		out.WriteString("\nSymbols:\n")
		count := 0
		for _, symbol := range bundle.Symbols {
			if !selectedFiles[contextBundleFileKey(symbol.RepoName, symbol.Path)] {
				continue
			}
			fmt.Fprintf(&out, "- %s (%s) at %s/%s:%d:%d\n", symbol.Name, symbol.Kind, symbol.RepoName, symbol.Path, symbol.Line, symbol.Col)
			count++
			if count >= maxFiles*2 {
				break
			}
		}
	}
	if len(bundle.References) > 0 {
		out.WriteString("\nReferences:\n")
		count := 0
		for _, ref := range bundle.References {
			if !selectedFiles[contextBundleFileKey(ref.RepoName, ref.Path)] {
				continue
			}
			fmt.Fprintf(&out, "- %s at %s/%s:%d:%d: %s\n", ref.Name, ref.RepoName, ref.Path, ref.Line, ref.Col, truncateBundleText(ref.Context, 240))
			count++
			if count >= maxFiles*2 {
				break
			}
		}
	}
	if bundle.RepoName != "" && len(bundle.RelatedEdges) > 0 {
		out.WriteString("\nRelated graph edges:\n")
		count := 0
		for _, edge := range bundle.RelatedEdges {
			if !selectedFiles[contextBundleFileKey(bundle.RepoName, edge.SourcePath)] && !selectedFiles[contextBundleFileKey(bundle.RepoName, edge.TargetPath)] {
				continue
			}
			fmt.Fprintf(&out, "- %s → %s (weight %d)\n", edge.SourcePath, edge.TargetPath, edge.Weight)
			count++
			if count >= maxFiles*2 {
				break
			}
		}
	}
	return out.String()
}

func contextBundleFileKey(repoName, path string) string {
	return repoName + "\x00" + path
}

func writeBoundedExcerpt(out *strings.Builder, excerpt string, maxRunes int) {
	excerpt = strings.TrimSpace(excerpt)
	if excerpt == "" {
		return
	}
	fmt.Fprintf(out, "  %s\n", truncateBundleText(excerpt, maxRunes))
}

func truncateBundleText(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes]) + "…"
}
