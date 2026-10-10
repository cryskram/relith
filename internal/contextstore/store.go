// Package contextstore persists explicit, repo-scoped knowledge shared by
// Relith's MCP clients. Entries are separate from indexed source files.
package contextstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cryskram/relith/internal/search"
)

const (
	DefaultSearchLimit = 5
	MaxSearchLimit     = 20
	MaxTitleRunes      = 200
	MaxContentBytes    = 8 * 1024
	MaxPathBytes       = 1024
	MaxSourceBytes     = 2048
	MaxAuthorBytes     = 128
)

var (
	ErrInvalidEntry = errors.New("invalid context entry")
	ErrNotFound     = errors.New("context entry not found")
)

var kinds = map[string]struct{}{
	"decision":   {},
	"convention": {},
	"gotcha":     {},
	"fact":       {},
}

type Entry struct {
	ID        int64     `json:"id"`
	RepoName  string    `json:"repo_name"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Path      string    `json:"path,omitempty"`
	Source    string    `json:"source,omitempty"`
	Author    string    `json:"author"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Relevance float64   `json:"relevance,omitempty"`
}

type SaveRequest struct {
	RepoID   int64
	RepoName string
	Kind     string
	Title    string
	Content  string
	Path     string
	Source   string
	Author   string
}

type Store struct {
	db *sql.DB
}

func New(database *sql.DB) *Store {
	return &Store{db: database}
}

func (s *Store) Save(ctx context.Context, req SaveRequest) (Entry, error) {
	if err := normalizeAndValidate(&req); err != nil {
		return Entry{}, err
	}

	const query = `
		INSERT INTO context_entries (repo_id, kind, title, content, path, source, author)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		RETURNING id, kind, title, content, path, source, author, status,
			created_at, updated_at`
	var entry Entry
	entry.RepoName = req.RepoName
	if err := s.db.QueryRowContext(ctx, query,
		req.RepoID, req.Kind, req.Title, req.Content, req.Path, req.Source, req.Author,
	).Scan(
		&entry.ID, &entry.Kind, &entry.Title, &entry.Content, &entry.Path,
		&entry.Source, &entry.Author, &entry.Status, &entry.CreatedAt, &entry.UpdatedAt,
	); err != nil {
		return Entry{}, fmt.Errorf("save context entry: %w", err)
	}
	return entry, nil
}

func (s *Store) Search(ctx context.Context, repoID int64, query string, limit int) ([]Entry, error) {
	matchQuery := search.BuildMatchQuery(query)
	if matchQuery == "" {
		return []Entry{}, nil
	}
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxSearchLimit {
		limit = MaxSearchLimit
	}

	const sqlQuery = `
		SELECT e.id, r.name, e.kind, e.title, e.content, e.path, e.source,
			e.author, e.status, e.created_at, e.updated_at,
			-bm25(context_entries_fts) AS relevance
		FROM context_entries_fts
		JOIN context_entries e ON e.id = context_entries_fts.rowid
		JOIN repositories r ON r.id = e.repo_id
		WHERE context_entries_fts MATCH ?
			AND e.repo_id = ?
			AND e.status = 'active'
		ORDER BY bm25(context_entries_fts), e.updated_at DESC
		LIMIT ?`
	rows, err := s.db.QueryContext(ctx, sqlQuery, matchQuery, repoID, limit)
	if err != nil {
		return nil, fmt.Errorf("search context entries: %w", err)
	}
	defer rows.Close()

	entries := make([]Entry, 0)
	for rows.Next() {
		var entry Entry
		if err := rows.Scan(
			&entry.ID, &entry.RepoName, &entry.Kind, &entry.Title, &entry.Content,
			&entry.Path, &entry.Source, &entry.Author, &entry.Status,
			&entry.CreatedAt, &entry.UpdatedAt, &entry.Relevance,
		); err != nil {
			return nil, fmt.Errorf("scan context entry: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate context entries: %w", err)
	}
	return entries, nil
}

func (s *Store) Archive(ctx context.Context, repoID, entryID int64) error {
	if repoID <= 0 || entryID <= 0 {
		return fmt.Errorf("%w: repo and entry IDs must be positive", ErrInvalidEntry)
	}

	result, err := s.db.ExecContext(ctx, `
		UPDATE context_entries
		SET status = 'archived', updated_at = CURRENT_TIMESTAMP
		WHERE repo_id = ? AND id = ? AND status = 'active'`, repoID, entryID)
	if err != nil {
		return fmt.Errorf("archive context entry: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check archived context entry: %w", err)
	}
	if changed == 0 {
		return ErrNotFound
	}
	return nil
}

func normalizeAndValidate(req *SaveRequest) error {
	if req.RepoID <= 0 {
		return fmt.Errorf("%w: repo is required", ErrInvalidEntry)
	}
	req.Kind = strings.ToLower(strings.TrimSpace(req.Kind))
	if _, ok := kinds[req.Kind]; !ok {
		return fmt.Errorf("%w: kind must be decision, convention, gotcha, or fact", ErrInvalidEntry)
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" || utf8.RuneCountInString(req.Title) > MaxTitleRunes {
		return fmt.Errorf("%w: title must contain 1-%d characters", ErrInvalidEntry, MaxTitleRunes)
	}
	req.Content = strings.TrimSpace(req.Content)
	if req.Content == "" || len(req.Content) > MaxContentBytes {
		return fmt.Errorf("%w: content must contain 1-%d bytes", ErrInvalidEntry, MaxContentBytes)
	}
	if len(req.Source) > MaxSourceBytes {
		return fmt.Errorf("%w: source must be at most %d bytes", ErrInvalidEntry, MaxSourceBytes)
	}
	if len(req.Author) > MaxAuthorBytes {
		return fmt.Errorf("%w: author must be at most %d bytes", ErrInvalidEntry, MaxAuthorBytes)
	}
	if len(req.Path) > MaxPathBytes {
		return fmt.Errorf("%w: path must be at most %d bytes", ErrInvalidEntry, MaxPathBytes)
	}
	if req.Path != "" {
		cleaned, err := cleanRelativePath(req.Path)
		if err != nil {
			return err
		}
		req.Path = cleaned
	}
	req.Author = strings.TrimSpace(req.Author)
	if req.Author == "" {
		req.Author = "unknown"
	}
	return nil
}

func cleanRelativePath(input string) (string, error) {
	// MCP clients may run on a different OS, so normalize both common
	// separators and reject Windows drive/UNC paths on every platform.
	normalized := strings.ReplaceAll(input, `\`, "/")
	if strings.HasPrefix(normalized, "/") ||
		(len(normalized) >= 2 && normalized[1] == ':') {
		return "", fmt.Errorf("%w: path must be repository-relative", ErrInvalidEntry)
	}
	for _, segment := range strings.Split(normalized, "/") {
		if segment == ".." {
			return "", fmt.Errorf("%w: path must not escape the repository", ErrInvalidEntry)
		}
	}
	cleaned := path.Clean(normalized)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: path must name a repository-relative location", ErrInvalidEntry)
	}
	return cleaned, nil
}
