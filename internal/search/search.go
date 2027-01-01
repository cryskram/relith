package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/cryskram/relith/internal/config"
)

type Result struct {
	DocumentID int64   `json:"doc_id"`
	Path       string  `json:"path"`
	Language   string  `json:"language"`
	RepoID     int64   `json:"repo_id"`
	RepoName   string  `json:"repo_name"`
	ChunkIndex int64   `json:"chunk_index"`
	Line       int     `json:"line"` // file line Content starts at
	Content    string  `json:"content"`
	Score      float64 `json:"score"`
	Partial    bool    `json:"partial,omitempty"` // only some of the words were found
	// SearchedFor is the query with misspelled words corrected, if there were any.
	SearchedFor string `json:"searched_for,omitempty"`
}

// Filters scope a search to a subset of indexed documents. Empty fields are
// ignored, so a zero Filters value behaves exactly like an unscoped search.
type Filters struct {
	RepoName   string `json:"repo_name"`
	Language   string `json:"language"`
	PathPrefix string `json:"path_prefix"`
}

type Searcher struct {
	db     *sql.DB
	logger *slog.Logger
	cfg    config.SearchConfig

	mu    sync.Mutex
	known *dictionary
}

func New(database *sql.DB, logger *slog.Logger, cfg config.SearchConfig) *Searcher {
	return &Searcher{
		db:     database,
		logger: logger,
		cfg:    cfg,
	}
}

// Search runs an unscoped search over all indexed documents.
func (s *Searcher) Search(ctx context.Context, query string, limit int) ([]Result, error) {
	return s.SearchWithFilters(ctx, query, limit, Filters{})
}

// SearchWithFilters runs a full-text search, pushing optional repo/language/path
// predicates into the SQL so that LIMIT applies after filtering. Input that
// merely looks like FTS5 syntax falls back to a plain-text search.
//
// In a plain query, words that are nowhere in the index are corrected first. If
// too few chunks contain every word, chunks that lack only filler words follow,
// then those with words in the middle of a name, then chunks containing some of
// the words, marked as partial. If nothing is found because a word is misspelled
// somewhere else in the same way, the common spelling is searched.
func (s *Searcher) SearchWithFilters(ctx context.Context, query string, limit int, filters Filters) ([]Result, error) {
	if limit <= 0 {
		limit = s.cfg.MaxResults
	}
	if limit < 1 {
		limit = 10
	}
	type chunk struct{ document, index int64 }
	seen := make(map[chunk]bool, limit)
	results := []Result{}
	err := s.eachPass(ctx, query, func() bool { return len(results) > 0 }, func(p Pass) (bool, error) {
		found, err := s.run(ctx, p, limit, filters)
		if err != nil {
			return false, err
		}
		for _, r := range found {
			key := chunk{r.DocumentID, r.ChunkIndex}
			if len(results) < limit && !seen[key] {
				seen[key] = true
				results = append(results, r)
			}
		}
		return len(results) == limit, nil
	})
	return results, err
}

// eachPass is EachPass with what the words of the index add to it.
func (s *Searcher) eachPass(ctx context.Context, query string, found func() bool, try func(Pass) (enough bool, err error)) error {
	if !isPlainQuery(query) {
		return EachPass(query, try)
	}
	corrected, err := s.Correct(ctx, query, nil)
	if err != nil {
		return err
	}
	inside := func(words []string) (string, error) {
		d, err := s.dictionary(ctx)
		if err != nil {
			return "", err
		}
		return d.matchInside(words), nil
	}
	named := func(p Pass) (bool, error) {
		if corrected != query {
			p.Query = corrected
		}
		return try(p)
	}
	if err := eachPass(corrected, inside, named); err != nil || found() {
		return err
	}
	if corrected = s.Suggest(ctx, corrected, nil); corrected == "" {
		return nil
	}
	return eachPass(corrected, inside, named)
}

// condition is the WHERE clause that p and filters amount to.
func condition(p Pass, filters Filters) (string, []any) {
	where := "WHERE chunks_fts MATCH ?"
	args := []any{p.Match}
	if filters.RepoName != "" {
		where += " AND r.name = ?"
		args = append(args, filters.RepoName)
	}
	if filters.Language != "" {
		where += " AND LOWER(d.language) = LOWER(?)"
		args = append(args, filters.Language)
	}
	if filters.PathPrefix != "" {
		where += ` AND d.path LIKE ? ESCAPE '\'`
		args = append(args, likeEscape(filters.PathPrefix)+"%")
	}
	return where, args
}

// order is the SQL expression results are sorted by, best first.
func (s *Searcher) order(p Pass) (string, []any) {
	if !s.cfg.PathBoosting {
		return "rank", nil
	}
	return `rank + CASE WHEN d.path LIKE ? ESCAPE '\' THEN -10.0 ELSE 0.0 END`, []any{"%" + likeEscape(p.Words) + "%"}
}

const (
	joinChunks = `
		FROM chunks_fts f
		JOIN chunks c ON c.id = f.rowid
		JOIN documents d ON d.id = c.doc_id
		JOIN repositories r ON r.id = d.repo_id
		`
	resultColumns = `d.id, c.chunk_index, c.start_line, c.content, d.path, COALESCE(d.language, ''), r.id, r.name`
)

func (s *Searcher) run(ctx context.Context, p Pass, limit int, filters Filters) ([]Result, error) {
	where, args := condition(p, filters)
	order, orderArgs := s.order(p)
	results, _, err := s.read(ctx, p, `SELECT `+resultColumns+`, rank, 0`+joinChunks+where+
		" ORDER BY "+order+" LIMIT ?", append(append(args, orderArgs...), limit)...)
	return results, err
}

// read returns the results of an SQL query for resultColumns, the rank and the
// number of results without a limit.
func (s *Searcher) read(ctx context.Context, p Pass, query string, args ...any) (results []Result, total int, err error) {
	s.logger.Debug("search", "match_query", p.Match, "args", args)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("search query: %w", err)
	}
	defer rows.Close()

	terms := MainWords(p.Words)
	for rows.Next() {
		r := Result{Partial: p.Partial, SearchedFor: p.Query}
		if err := rows.Scan(&r.DocumentID, &r.ChunkIndex, &r.Line, &r.Content, &r.Path, &r.Language, &r.RepoID, &r.RepoName, &r.Score, &total); err != nil {
			return nil, 0, fmt.Errorf("scan: %w", err)
		}
		var skipped int
		r.Content, skipped = excerpt(r.Content, terms, maxExcerptRunes)
		r.Line += skipped
		r.Score = -r.Score
		results = append(results, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("search query: %w", err)
	}
	return results, total, nil
}

// FileResult is the best match in a file.
type FileResult struct {
	Result
	MoreLines []int // where the file matches as well, one line for each chunk
}

// SearchFiles is like SearchWithFilters, but returns each file once. The total
// counts the files found by the last pass that was needed, which include those
// of the passes before it.
func (s *Searcher) SearchFiles(ctx context.Context, query string, maxFiles int, filters Filters) (files []FileResult, total int, err error) {
	seen := map[int64]bool{}
	err = s.eachPass(ctx, query, func() bool { return len(files) > 0 }, func(p Pass) (bool, error) {
		where, args := condition(p, filters)
		order, orderArgs := s.order(p)
		// The other columns come from the row with the minimum. The window counts
		// all files, before the limit applies.
		found, n, err := s.read(ctx, p, `
			WITH best AS (
				SELECT c.id AS chunk_id, MIN(`+order+`) AS score`+joinChunks+where+`
				GROUP BY d.id
			)
			SELECT `+resultColumns+`, best.score, COUNT(*) OVER ()
			FROM best
			JOIN chunks c ON c.id = best.chunk_id
			JOIN documents d ON d.id = c.doc_id
			JOIN repositories r ON r.id = d.repo_id
			ORDER BY best.score, d.id LIMIT ?`, append(append(orderArgs, args...), maxFiles)...)
		if err != nil {
			return false, err
		}
		total = n
		added := map[int64]int{} // document to index in files
		for _, r := range found {
			if len(files) < maxFiles && !seen[r.DocumentID] {
				seen[r.DocumentID] = true
				added[r.DocumentID] = len(files)
				files = append(files, FileResult{Result: r})
			}
		}
		return len(files) == maxFiles, s.addMoreLines(ctx, p, files, added)
	})
	return files, total, err
}

func (s *Searcher) addMoreLines(ctx context.Context, p Pass, files []FileResult, added map[int64]int) error {
	if len(added) == 0 {
		return nil
	}
	ids, err := json.Marshal(slices.Collect(maps.Keys(added)))
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.doc_id, c.chunk_index, c.start_line, c.content
		FROM chunks_fts f JOIN chunks c ON c.id = f.rowid
		WHERE chunks_fts MATCH ? AND c.doc_id IN (SELECT value FROM json_each(?))
		ORDER BY c.doc_id, c.start_line`, p.Match, string(ids))
	if err != nil {
		return fmt.Errorf("search query: %w", err)
	}
	defer rows.Close()
	terms := MainWords(p.Words)
	for rows.Next() {
		var doc, chunk int64
		var line int
		var content string
		if err := rows.Scan(&doc, &chunk, &line, &content); err != nil {
			return fmt.Errorf("scan: %w", err)
		}
		if file := &files[added[doc]]; chunk != file.ChunkIndex {
			file.MoreLines = append(file.MoreLines, line+max(bestLine(strings.Split(content, "\n"), terms), 0))
		}
	}
	return rows.Err()
}

const (
	maxExcerptRunes     = 500
	excerptContextLines = 2
	// excerptLines is about how many lines of code an excerpt has room for.
	excerptLines = 12
)

func excerptTerms(query string) []string {
	return strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
}

// MainWords leaves out filler words, unless there are no others.
func MainWords(query string) []string {
	terms := excerptTerms(query)
	useful := slices.DeleteFunc(slices.Clone(terms), func(term string) bool { return fillerWords[term] })
	if len(useful) == 0 {
		return terms
	}
	return useful
}

// excerpt cuts content to maxLen runes, starting just above the lines that
// contain most of the search terms. It also returns how many lines were cut off
// the top.
func excerpt(content string, terms []string, maxLen int) (text string, skipped int) {
	if utf8.RuneCountInString(content) <= maxLen {
		return content, 0
	}
	lines := strings.Split(content, "\n")
	skipped = max(bestLine(lines, terms)-excerptContextLines, 0)
	return truncateContent(strings.Join(lines[skipped:], "\n"), maxLen), skipped
}

// bestLine returns the index of the first line with a search term from which on
// an excerpt contains the most different terms, or -1 if no line has one.
func bestLine(lines, terms []string) int {
	best, most := -1, 0
	last := map[string]int{} // the closest line at or below i with this term
	for i := len(lines) - 1; i >= 0; i-- {
		lower, here := strings.ToLower(lines[i]), false
		for _, term := range terms {
			if strings.Contains(lower, term) {
				last[term], here = i, true
			}
		}
		if !here {
			continue
		}
		count := 0
		for _, line := range last {
			if line < i+excerptLines {
				count++
			}
		}
		if count >= most {
			best, most = i, count
		}
	}
	return best
}

func truncateContent(content string, maxLen int) string {
	runes := []rune(content)
	if len(runes) <= maxLen {
		return content
	}
	return string(runes[:maxLen]) + "..."
}

func likeEscape(s string) string {
	return strings.NewReplacer(
		`%`, `\%`,
		`_`, `\_`,
		`\`, `\\`,
	).Replace(s)
}

// maxLineRunes is how much of a line LineText returns.
const maxLineRunes = 120

// LineText returns one line of an indexed file, cut around col if it is long.
// Lines and columns count from one. It returns "" if the line is not indexed.
func (s *Searcher) LineText(ctx context.Context, docID, line, col int64) string {
	var content string
	var start int64
	err := s.db.QueryRowContext(ctx, `
		SELECT content, start_line FROM chunks
		WHERE doc_id = ? AND start_line <= ? ORDER BY start_line DESC LIMIT 1`, docID, line).Scan(&content, &start)
	if err != nil {
		return ""
	}
	text, found := content, true
	for ; start < line && found; start++ {
		_, text, found = strings.Cut(text, "\n")
	}
	if !found {
		return ""
	}
	text, _, _ = strings.Cut(text, "\n")
	if from := int(col) - 1 - maxLineRunes/3; len(text) > maxLineRunes && from > 0 && from < len(text) {
		text = "..." + strings.ToValidUTF8(text[from:min(len(text), from+4*maxLineRunes)], "")
	}
	return truncateContent(strings.TrimSpace(text), maxLineRunes)
}
