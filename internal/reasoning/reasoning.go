package reasoning

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/search"
)

var identRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

var stopWords = map[string]bool{
	"the": true, "and": true, "or": true, "for": true, "with": true,
	"this": true, "that": true, "from": true, "into": true, "when": true,
	"what": true, "where": true, "how": true, "why": true, "show": true,
	"me": true, "everything": true, "leads": true, "behavior": true,
	"behaviour": true, "to": true, "of": true, "in": true, "on": true,
	"a": true, "an": true, "is": true, "it": true, "we": true, "you": true,
	"can": true, "make": true, "please": true, "context": true,
}

type Engine struct {
	db      *sql.DB
	queries *db.Queries
	search  *search.Searcher
	log     *slog.Logger
}

type TraceRequest struct {
	Query      string `json:"query"`
	RepoName   string `json:"repo_name,omitempty"`
	MaxResults int    `json:"max_results,omitempty"`
}

type TraceBundle struct {
	Query        string          `json:"query"`
	RepoName     string          `json:"repo_name,omitempty"`
	FocusTerms   []string        `json:"focus_terms,omitempty"`
	SearchHits   []search.Result `json:"search_hits,omitempty"`
	Symbols      []SymbolHit     `json:"symbols,omitempty"`
	References   []RefHit        `json:"references,omitempty"`
	RelatedFiles []FileHit       `json:"related_files,omitempty"`
	RelatedEdges []EdgeHit       `json:"related_edges,omitempty"`
	Notes        []string        `json:"unverified_notes_from_other_agents,omitempty"` // filled in by the MCP server
}

type SymbolHit struct {
	ID       int64  `json:"id"`
	DocID    int64  `json:"doc_id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	RepoName string `json:"repo_name"`
	Line     int64  `json:"line"`
	Col      int64  `json:"col"`
	Reason   string `json:"reason"`
}

type RefHit struct {
	ID       int64  `json:"id"`
	DocID    int64  `json:"doc_id"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	RepoName string `json:"repo_name"`
	Line     int64  `json:"line"`
	Col      int64  `json:"col"`
	Context  string `json:"context"`
	Reason   string `json:"reason"`
}

type FileHit struct {
	DocID    int64   `json:"doc_id"`
	RepoName string  `json:"repo_name"`
	Path     string  `json:"path"`
	Language string  `json:"language,omitempty"`
	Score    float64 `json:"score"`
	Reason   string  `json:"reason"`
	Snippet  string  `json:"snippet,omitempty"`
}

type EdgeHit struct {
	SourceDocID int64  `json:"source_doc_id"`
	TargetDocID int64  `json:"target_doc_id"`
	SourcePath  string `json:"source_path"`
	TargetPath  string `json:"target_path"`
	Weight      int64  `json:"weight"`
}

type docCandidate struct {
	docID   int64
	score   float64
	reasons []string
}

// candidateSet accumulates evidence per document.
type candidateSet map[int64]*docCandidate

func (s candidateSet) add(docID int64, score float64, reason string) {
	cand := s[docID]
	if cand == nil {
		cand = &docCandidate{docID: docID}
		s[docID] = cand
	}
	cand.score += score
	if !slices.Contains(cand.reasons, reason) {
		cand.reasons = append(cand.reasons, reason)
	}
}

func (s candidateSet) top(n int) []*docCandidate {
	ranked := slices.SortedFunc(maps.Values(s), func(a, b *docCandidate) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.docID, b.docID))
	})
	return ranked[:min(n, len(ranked))]
}

const (
	searchWeight    = 6.0
	symbolWeight    = 4.5
	referenceWeight = 2.8
	edgeWeight      = 0.8

	// rowsPerTerm bounds how many symbols and references one term contributes.
	rowsPerTerm = 50
	// neighborsPerFile bounds how many graph edges one matching file contributes.
	neighborsPerFile = 20
)

func New(database *sql.DB, logger *slog.Logger, searcher *search.Searcher) *Engine {
	return &Engine{db: database, queries: db.New(database), search: searcher, log: logger}
}

func (e *Engine) Trace(ctx context.Context, req TraceRequest) (TraceBundle, error) {
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return TraceBundle{}, fmt.Errorf("query is required")
	}
	maxResults := req.MaxResults
	if maxResults <= 0 {
		maxResults = 8
	}
	if maxResults > 20 {
		maxResults = 20
	}

	focusTerms := extractTerms(q)
	if len(focusTerms) == 0 {
		focusTerms = []string{q}
	}
	bundle := TraceBundle{Query: q, RepoName: req.RepoName, FocusTerms: focusTerms}

	searchHits, err := e.collectSearchHits(ctx, q, focusTerms, maxResults, req.RepoName)
	if err != nil {
		return bundle, fmt.Errorf("search: %w", err)
	}
	bundle.SearchHits = searchHits

	candidates := candidateSet{}
	shown := map[int64]bool{}
	for _, h := range searchHits {
		candidates.add(h.DocumentID, searchWeight+h.Score/10.0, "fts match")
		shown[h.DocumentID] = true
	}

	for _, term := range focusTerms {
		symbols, err := e.queries.FindSymbols(ctx, db.FindSymbolsParams{Prefix: term, RepoName: req.RepoName, MaxResults: rowsPerTerm})
		if err != nil {
			return bundle, fmt.Errorf("find symbols: %w", err)
		}
		for _, row := range symbols {
			bundle.Symbols = append(bundle.Symbols, SymbolHit{
				ID: row.ID, DocID: row.DocID, Name: row.Name, Kind: row.Kind,
				Path: row.Path, RepoName: row.RepoName, Line: row.Line, Col: row.Col,
				Reason: fmt.Sprintf("symbol prefix %q", term),
			})
			candidates.add(row.DocID, symbolWeight, "symbol match")
		}

		refs, err := e.queries.FindRefs(ctx, db.FindRefsParams{Prefix: term, RepoName: req.RepoName, MaxResults: rowsPerTerm})
		if err != nil {
			return bundle, fmt.Errorf("find refs: %w", err)
		}
		for _, row := range refs {
			bundle.References = append(bundle.References, RefHit{
				ID: row.ID, DocID: row.DocID, Name: row.Name, Path: row.Path,
				RepoName: row.RepoName, Line: row.Line, Col: row.Col,
				Reason: fmt.Sprintf("reference prefix %q", term),
			})
			candidates.add(row.DocID, referenceWeight, "reference match")
		}
	}
	bundle.Symbols = dedupeSymbols(bundle.Symbols)
	bundle.Symbols = bundle.Symbols[:min(len(bundle.Symbols), maxResults)]
	bundle.References = dedupeRefs(bundle.References)
	bundle.References = bundle.References[:min(len(bundle.References), maxResults)]
	for i := range bundle.References {
		ref := &bundle.References[i]
		ref.Context = e.search.LineText(ctx, ref.DocID, ref.Line, ref.Col)
	}

	edges := map[[2]int64]EdgeHit{}
	for _, seed := range candidates.top(maxResults) {
		neighbors, err := e.queries.GetDocumentNeighbors(ctx, db.GetDocumentNeighborsParams{DocID: seed.docID, MaxResults: neighborsPerFile})
		if err != nil {
			return bundle, fmt.Errorf("find neighbors: %w", err)
		}
		for _, n := range neighbors {
			key := [2]int64{n.SourceID, n.TargetID}
			if _, ok := edges[key]; ok {
				continue
			}
			edges[key] = EdgeHit{
				SourceDocID: n.SourceID, TargetDocID: n.TargetID,
				SourcePath: n.SourcePath, TargetPath: n.TargetPath, Weight: n.Weight,
			}
			candidates.add(n.SourceID, float64(n.Weight)*edgeWeight, "graph neighbor")
			candidates.add(n.TargetID, float64(n.Weight)*edgeWeight, "graph neighbor")
		}
	}
	bundle.RelatedEdges = slices.SortedFunc(maps.Values(edges), func(a, b EdgeHit) int {
		return cmp.Or(
			cmp.Compare(b.Weight, a.Weight),
			cmp.Compare(a.SourceDocID, b.SourceDocID),
			cmp.Compare(a.TargetDocID, b.TargetDocID),
		)
	})
	bundle.RelatedEdges = bundle.RelatedEdges[:min(len(bundle.RelatedEdges), maxResults*2)]

	repos, err := e.queries.ListRepos(ctx)
	if err != nil {
		return bundle, fmt.Errorf("list repos: %w", err)
	}
	repoNames := make(map[int64]string, len(repos))
	for _, r := range repos {
		repoNames[r.ID] = r.Name
	}
	for _, cand := range candidates.top(maxResults) {
		doc, err := e.queries.GetDocument(ctx, cand.docID)
		if err != nil {
			return bundle, fmt.Errorf("get document: %w", err)
		}
		file := FileHit{
			DocID: doc.ID, RepoName: repoNames[doc.RepoID], Path: doc.Path, Language: doc.Language.String,
			Score: round2(cand.score), Reason: strings.Join(cand.reasons, ", "),
		}
		// Search hits already carry the matching code.
		if !shown[doc.ID] {
			chunks, err := e.queries.ListChunks(ctx, doc.ID)
			if err != nil {
				return bundle, fmt.Errorf("list chunks: %w", err)
			}
			file.Snippet = pickSnippet(chunks, focusTerms)
		}
		bundle.RelatedFiles = append(bundle.RelatedFiles, file)
	}
	return bundle, nil
}

func (e *Engine) collectSearchHits(ctx context.Context, query string, terms []string, limit int, repoName string) ([]search.Result, error) {
	// Files containing every word come before files containing some of them.
	byRelevance := func(a, b search.Result) int {
		if a.Partial != b.Partial {
			if b.Partial {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.DocumentID, b.DocumentID))
	}
	seen := map[int64]search.Result{}
	add := func(result search.Result) {
		if existing, ok := seen[result.DocumentID]; !ok || byRelevance(result, existing) < 0 {
			seen[result.DocumentID] = result
		}
	}

	queries := []struct {
		q     string
		boost float64
	}{
		{q: query, boost: 0},
	}
	for _, term := range terms {
		if term == query {
			continue
		}
		queries = append(queries, struct {
			q     string
			boost float64
		}{q: term, boost: 0.8})
	}

	for _, item := range queries {
		hits, err := e.search.SearchWithFilters(ctx, item.q, limit, search.Filters{RepoName: repoName})
		if err != nil {
			return nil, err
		}
		for _, hit := range hits {
			hit.Score += item.boost
			hit.Partial = hit.Partial || item.q != query
			add(hit)
		}
	}

	out := slices.SortedFunc(maps.Values(seen), byRelevance)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Text renders the bundle for a language model: compact, and without the HTML
// escaping that would garble code.
func (b TraceBundle) Text() string {
	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(b)
	return sb.String()
}

func extractTerms(q string) []string {
	matches := identRe.FindAllString(q, -1)
	seen := map[string]bool{}
	var terms []string
	for _, m := range matches {
		lower := strings.ToLower(m)
		if stopWords[lower] || seen[lower] {
			continue
		}
		seen[lower] = true
		terms = append(terms, m)
	}
	sort.Slice(terms, func(i, j int) bool {
		if len(terms[i]) == len(terms[j]) {
			return terms[i] < terms[j]
		}
		return len(terms[i]) > len(terms[j])
	})
	if len(terms) > 4 {
		terms = terms[:4]
	}
	return terms
}

func dedupeSymbols(in []SymbolHit) []SymbolHit {
	seen := map[string]bool{}
	out := make([]SymbolHit, 0, len(in))
	for _, v := range in {
		key := fmt.Sprintf("%d:%s:%d", v.DocID, v.Name, v.Line)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	return out
}

func dedupeRefs(in []RefHit) []RefHit {
	seen := map[string]bool{}
	out := make([]RefHit, 0, len(in))
	for _, v := range in {
		key := fmt.Sprintf("%d:%s:%d:%d", v.DocID, v.Name, v.Line, v.Col)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	return out
}

func pickSnippet(chunks []db.Chunk, terms []string) string {
	if len(chunks) == 0 {
		return ""
	}
	for _, term := range terms {
		for _, chunk := range chunks {
			if strings.Contains(strings.ToLower(chunk.Content), strings.ToLower(term)) {
				return truncate(chunk.Content, 800)
			}
		}
	}
	return truncate(chunks[0].Content, 800)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

func round2(v float64) float64 {
	if v < 0 {
		return -round2(-v)
	}
	return float64(int(v*100+0.5)) / 100
}
