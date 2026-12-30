// Package contextstore persists explicit, repo-scoped knowledge shared by
// Relith's MCP clients. Entries are separate from indexed source files.
package contextstore

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cryskram/relith/internal/git"
	"github.com/cryskram/relith/internal/search"
)

const (
	DefaultSearchLimit = 5
	MaxRelevant        = 3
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
	Commit    string    `json:"commit,omitempty"` // checked out when the note was saved
	Stale     string    `json:"stale,omitempty"`  // why the note may no longer hold
	Partial   bool      `json:"-"`                // only some of the words searched for were found
	Matched   bool      `json:"-"`                // found by its words, not only by its path
}

// SaveRequest describes a new note or, with an ID, changes to an existing one:
// fields left empty then keep their value.
type SaveRequest struct {
	ID      int64
	RepoID  int64
	Kind    string
	Title   string
	Content string
	Path    string
	Source  string
	Author  string
}

type Store struct {
	db *sql.DB
}

func New(database *sql.DB) *Store {
	return &Store{db: database}
}

// Save stores a note and ties it to its file as it is now. Updating a note thus
// also confirms it.
func (s *Store) Save(ctx context.Context, req SaveRequest) (Entry, error) {
	var previous Entry
	if req.ID != 0 {
		var err error
		if previous, err = s.get(ctx, req.RepoID, req.ID); err != nil {
			return Entry{}, err
		}
		req.Kind = cmp.Or(req.Kind, previous.Kind)
		req.Title = cmp.Or(req.Title, previous.Title)
		req.Content = cmp.Or(req.Content, previous.Content)
		req.Path = cmp.Or(req.Path, previous.Path)
		req.Source = cmp.Or(req.Source, previous.Source)
	}
	if err := normalizeAndValidate(&req); err != nil {
		return Entry{}, err
	}

	fileHash, commit, err := s.anchor(ctx, req.RepoID, req.Path)
	if err != nil {
		return Entry{}, err
	}
	if req.ID != 0 {
		return s.update(ctx, req, previous, fileHash, commit)
	}
	var id int64
	if err := s.db.QueryRowContext(ctx, `
		INSERT INTO context_entries (repo_id, kind, title, content, path, source, author, file_hash, commit_hash)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id`,
		req.RepoID, req.Kind, req.Title, req.Content, req.Path, req.Source, req.Author, fileHash, commit,
	).Scan(&id); err != nil {
		return Entry{}, fmt.Errorf("save context entry: %w", err)
	}
	return s.get(ctx, req.RepoID, id)
}

func (s *Store) update(ctx context.Context, req SaveRequest, previous Entry, fileHash, commit string) (Entry, error) {
	// Rewording a note about a deleted file must not make it look current.
	keepAnchor := fileHash == "" && req.Path == previous.Path
	if _, err := s.db.ExecContext(ctx, `
		UPDATE context_entries
		SET kind = ?, title = ?, content = ?, path = ?, source = ?, author = ?,
			file_hash = CASE WHEN ? THEN file_hash ELSE ? END,
			commit_hash = CASE WHEN ? THEN commit_hash ELSE ? END,
			updated_at = CURRENT_TIMESTAMP
		WHERE repo_id = ? AND id = ? AND status = 'active'`,
		req.Kind, req.Title, req.Content, req.Path, req.Source, req.Author,
		keepAnchor, fileHash, keepAnchor, commit, req.RepoID, req.ID,
	); err != nil {
		return Entry{}, fmt.Errorf("update context entry: %w", err)
	}
	return s.get(ctx, req.RepoID, req.ID)
}

// anchor describes the indexed file at relPath as it is now: its hash, and the
// current commit if there is one. Both are empty for anything else. The hash
// comes from the file itself, because the index may lag behind it.
func (s *Store) anchor(ctx context.Context, repoID int64, relPath string) (fileHash, commit string, err error) {
	var repoPath string
	err = s.db.QueryRowContext(ctx, `
		SELECT r.path FROM documents d JOIN repositories r ON r.id = d.repo_id
		WHERE d.repo_id = ? AND d.path = ?`, repoID, filepath.FromSlash(relPath)).Scan(&repoPath)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("find file of context entry: %w", err)
	}
	fileHash, err = hashFile(filepath.Join(repoPath, filepath.FromSlash(relPath)))
	if err != nil {
		return "", "", nil // a note is worth keeping without its anchor
	}
	if git.IsRepo(repoPath) {
		commit, _ = git.Head(ctx, repoPath) // fails before the first commit
	}
	return fileHash, commit, nil
}

func hashFile(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// staleness explains why a note may no longer hold, or returns "".
func staleness(repoPath, relPath, fileHash, commit string) string {
	if fileHash == "" {
		return ""
	}
	current, err := hashFile(filepath.Join(repoPath, filepath.FromSlash(relPath)))
	var reason string
	switch {
	case errors.Is(err, os.ErrNotExist):
		reason = "file is gone since this note was saved"
	case err == nil && current != fileHash:
		reason = "file changed since this note was saved"
	default:
		return ""
	}
	if commit != "" {
		reason += " at commit " + commit[:min(len(commit), 7)]
	}
	return reason
}

// entryColumns are what query expects.
const entryColumns = `e.id, r.name, e.kind, e.title, e.content, e.path, e.source,
	e.author, e.status, e.created_at, e.updated_at, e.commit_hash, e.file_hash, r.path`

func (s *Store) query(ctx context.Context, query string, args ...any) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]Entry, 0)
	for rows.Next() {
		var entry Entry
		var fileHash, repoPath string
		if err := rows.Scan(
			&entry.ID, &entry.RepoName, &entry.Kind, &entry.Title, &entry.Content,
			&entry.Path, &entry.Source, &entry.Author, &entry.Status,
			&entry.CreatedAt, &entry.UpdatedAt, &entry.Commit, &fileHash, &repoPath,
		); err != nil {
			return nil, err
		}
		entry.Stale = staleness(repoPath, entry.Path, fileHash, entry.Commit)
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// get returns an active entry.
func (s *Store) get(ctx context.Context, repoID, id int64) (Entry, error) {
	entries, err := s.query(ctx, `
		SELECT `+entryColumns+`
		FROM context_entries e
		JOIN repositories r ON r.id = e.repo_id
		WHERE e.repo_id = ? AND e.id = ? AND e.status = 'active'`, repoID, id)
	if err != nil {
		return Entry{}, fmt.Errorf("read context entry: %w", err)
	}
	if len(entries) == 0 {
		return Entry{}, ErrNotFound
	}
	return entries[0], nil
}

// Search finds active notes by their words, in one repository or, if repoID is
// 0, in all. It follows the same rules as code search: notes containing every
// word come first, then notes containing some of them, marked as partial.
func (s *Store) Search(ctx context.Context, repoID int64, query string, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	entries := []Entry{}
	err := search.EachPass(query, func(p search.Pass) (bool, error) {
		found, err := s.query(ctx, `
			SELECT `+entryColumns+`
			FROM context_entries_fts
			JOIN context_entries e ON e.id = context_entries_fts.rowid
			JOIN repositories r ON r.id = e.repo_id
			WHERE context_entries_fts MATCH ?
				AND (? = 0 OR e.repo_id = ?)
				AND e.status = 'active'
			ORDER BY bm25(context_entries_fts), e.updated_at DESC, e.id DESC
			LIMIT ?`, p.Match, repoID, repoID, limit)
		if err != nil {
			return false, err
		}
		for _, e := range found {
			e.Matched, e.Partial = true, p.Partial
			entries = add(entries, e, limit)
		}
		return len(entries) == limit, nil
	})
	if err != nil {
		return nil, fmt.Errorf("search context entries: %w", err)
	}
	return entries, nil
}

// add appends a note unless it is there already or limit is reached.
func add(entries []Entry, e Entry, limit int) []Entry {
	if len(entries) >= limit || slices.ContainsFunc(entries, func(other Entry) bool { return other.ID == e.ID }) {
		return entries
	}
	return append(entries, e)
}

// Relevant returns the few active notes that matter most to an answer about
// query showing the given documents: notes on one of these files, then notes
// that match query, in one repository or, if repoID is 0, in all, then notes on
// the closest folders. With asked set, query is what somebody searches for, and
// notes containing every word of it come first. It also returns how many notes
// on the files are left out.
func (s *Store) Relevant(ctx context.Context, repoID int64, query string, docIDs []int64, asked bool) (entries []Entry, left int, err error) {
	matching, err := s.Search(ctx, repoID, query, MaxRelevant)
	if err != nil {
		return nil, 0, err
	}
	onFiles, err := s.attached(ctx, docIDs, "f.path = e.path")
	if err != nil {
		return nil, 0, err
	}
	onFolders, err := s.attached(ctx, docIDs, "SUBSTR(f.path, 1, LENGTH(e.path) + 1) = e.path || '/'")
	if err != nil {
		return nil, 0, err
	}
	partial := slices.IndexFunc(matching, func(e Entry) bool { return e.Partial })
	if !asked {
		partial = 0
	} else if partial < 0 {
		partial = len(matching)
	}
	for _, e := range slices.Concat(matching[:partial], onFiles, matching[partial:], onFolders) {
		entries = add(entries, e, MaxRelevant)
	}
	for _, e := range onFiles {
		if !slices.ContainsFunc(entries, func(shown Entry) bool { return shown.ID == e.ID }) {
			left++
		}
	}
	return entries, left, nil
}

// Recent returns the active notes of a repository changed last, and how many
// there are in all.
func (s *Store) Recent(ctx context.Context, repoID int64, limit int) (entries []Entry, total int, err error) {
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM context_entries WHERE repo_id = ? AND status = 'active'`, repoID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count context entries: %w", err)
	}
	entries, err = s.query(ctx, `
		SELECT `+entryColumns+`
		FROM context_entries e
		JOIN repositories r ON r.id = e.repo_id
		WHERE e.repo_id = ? AND e.status = 'active'
		ORDER BY e.updated_at DESC, e.id DESC LIMIT ?`, repoID, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list context entries: %w", err)
	}
	return entries, total, nil
}

// OnFile returns the active notes on exactly this file, the latest first.
func (s *Store) OnFile(ctx context.Context, repoID int64, relPath string) ([]Entry, error) {
	entries, err := s.query(ctx, `
		SELECT `+entryColumns+`
		FROM context_entries e
		JOIN repositories r ON r.id = e.repo_id
		WHERE e.repo_id = ? AND e.path = ? AND e.status = 'active'
		ORDER BY e.updated_at DESC, e.id DESC`, repoID, filepath.ToSlash(relPath))
	if err != nil {
		return nil, fmt.Errorf("list context entries of file: %w", err)
	}
	return entries, nil
}

// attached returns notes whose path relates to one of the documents, files f in
// the condition, as described.
func (s *Store) attached(ctx context.Context, docIDs []int64, condition string) ([]Entry, error) {
	ids, err := json.Marshal(docIDs)
	if err != nil {
		return nil, err
	}
	entries, err := s.query(ctx, `
		WITH files AS (
			SELECT repo_id, REPLACE(path, '\', '/') AS path
			FROM documents WHERE id IN (SELECT value FROM json_each(?))
		)
		SELECT `+entryColumns+`
		FROM context_entries e
		JOIN repositories r ON r.id = e.repo_id
		WHERE e.status = 'active' AND e.path != ''
			AND EXISTS (SELECT 1 FROM files f WHERE f.repo_id = e.repo_id AND `+condition+`)
		ORDER BY LENGTH(e.path) DESC, e.updated_at DESC, e.id DESC`, string(ids))
	if err != nil {
		return nil, fmt.Errorf("find context entries by path: %w", err)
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
	// These are shown on one line. A line break would let a note forge others.
	for _, field := range []struct{ name, value string }{{"title", req.Title}, {"path", req.Path}, {"source", req.Source}} {
		if strings.ContainsFunc(field.value, isControl) {
			return fmt.Errorf("%w: %s must not contain line breaks or control characters", ErrInvalidEntry, field.name)
		}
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

// isControl also covers the Unicode line and paragraph separators.
func isControl(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp)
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
