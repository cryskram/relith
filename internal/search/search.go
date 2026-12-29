package search

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cryskram/relith/internal/config"
)

type Result struct {
	DocumentID int64   `json:"doc_id"`
	Path       string  `json:"path"`
	Language   string  `json:"language"`
	RepoName   string  `json:"repo_name"`
	ChunkIndex int64   `json:"chunk_index"`
	Line       int     `json:"line"` // file line Content starts at
	Content    string  `json:"content"`
	Score      float64 `json:"score"`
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
func (s *Searcher) SearchWithFilters(ctx context.Context, query string, limit int, filters Filters) ([]Result, error) {
	matchQuery := buildMatchQuery(query)
	if matchQuery == "" {
		return nil, nil
	}
	results, err := s.run(ctx, matchQuery, query, limit, filters)
	if err != nil && !isRawQuery(query) {
		if plain := plainMatchQuery(query); plain != matchQuery {
			return s.run(ctx, plain, query, limit, filters)
		}
	}
	return results, err
}

func (s *Searcher) run(ctx context.Context, matchQuery, query string, limit int, filters Filters) ([]Result, error) {
	if limit <= 0 {
		limit = s.cfg.MaxResults
	}
	if limit < 1 {
		limit = 10
	}

	whereClause := "WHERE chunks_fts MATCH ?"
	args := []any{matchQuery}
	if filters.RepoName != "" {
		whereClause += " AND r.name = ?"
		args = append(args, filters.RepoName)
	}
	if filters.Language != "" {
		whereClause += " AND LOWER(d.language) = LOWER(?)"
		args = append(args, filters.Language)
	}
	if filters.PathPrefix != "" {
		whereClause += ` AND d.path LIKE ? ESCAPE '\'`
		args = append(args, likeEscape(filters.PathPrefix)+"%")
	}

	orderClause := "rank"
	if s.cfg.PathBoosting {
		orderClause = `rank + CASE WHEN d.path LIKE ? ESCAPE '\' THEN -10.0 ELSE 0.0 END`
		args = append(args, "%"+likeEscape(query)+"%")
	}
	args = append(args, limit)

	s.logger.Debug("search", "match_query", matchQuery, "limit", limit, "filters", filters)
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.id, c.chunk_index, c.start_line, c.content, d.path, COALESCE(d.language, ''), r.name, rank
		FROM chunks_fts f
		JOIN chunks c ON c.id = f.rowid
		JOIN documents d ON d.id = c.doc_id
		JOIN repositories r ON r.id = d.repo_id
		`+whereClause+" ORDER BY "+orderClause+" LIMIT ?", args...)
	if err != nil {
		return nil, fmt.Errorf("search query: %w", err)
	}
	defer rows.Close()

	terms := excerptTerms(query)
	results := []Result{}
	for rows.Next() {
		var r Result
		if err := rows.Scan(&r.DocumentID, &r.ChunkIndex, &r.Line, &r.Content, &r.Path, &r.Language, &r.RepoName, &r.Score); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		var skipped int
		r.Content, skipped = excerpt(r.Content, terms, maxExcerptRunes)
		r.Line += skipped
		r.Score = -r.Score
		results = append(results, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search query: %w", err)
	}
	return results, nil
}

const (
	maxExcerptRunes     = 500
	excerptContextLines = 2
)

func excerptTerms(query string) []string {
	return strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
}

// excerpt cuts content to maxLen runes, starting just above the first line that
// contains a search term. It also returns how many lines were cut off the top.
func excerpt(content string, terms []string, maxLen int) (text string, skipped int) {
	if utf8.RuneCountInString(content) <= maxLen {
		return content, 0
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lower := strings.ToLower(line)
		if slices.ContainsFunc(terms, func(term string) bool { return strings.Contains(lower, term) }) {
			skipped = max(i-excerptContextLines, 0)
			break
		}
	}
	return truncateContent(strings.Join(lines[skipped:], "\n"), maxLen), skipped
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
