package indexer

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cryskram/relith/internal/chunker"
	"github.com/cryskram/relith/internal/config"
	"github.com/cryskram/relith/internal/db"
)

type IndexResult struct {
	FilesIndexed int
	FilesSkipped int
	FilesError   int
	FilesRemoved int
	TotalChunks  int
	Elapsed      time.Duration
}

type ProgressEvent struct {
	Phase        string
	FilesFound   int
	FilesIndexed int
	FilesSkipped int
	FilesError   int
	TotalChunks  int
	Elapsed      time.Duration
	Error        error
}

type ProgressFunc func(ProgressEvent)

type Indexer struct {
	db         *sql.DB
	logger     *slog.Logger
	cfg        config.IndexerConfig
	onProgress ProgressFunc
}

func New(database *sql.DB, logger *slog.Logger, cfg config.IndexerConfig) *Indexer {
	return &Indexer{
		db:     database,
		logger: logger,
		cfg:    cfg,
	}
}

func (idx *Indexer) OnProgress(fn ProgressFunc) {
	idx.onProgress = fn
}

func (idx *Indexer) reportProgress(phase string, filesFound int, start time.Time, result IndexResult, err error) {
	if idx.onProgress == nil {
		return
	}
	idx.onProgress(ProgressEvent{
		Phase:        phase,
		FilesFound:   filesFound,
		FilesIndexed: result.FilesIndexed,
		FilesSkipped: result.FilesSkipped,
		FilesError:   result.FilesError,
		TotalChunks:  result.TotalChunks,
		Elapsed:      time.Since(start),
		Error:        err,
	})
}

func (idx *Indexer) queries() *db.Queries {
	return db.New(idx.db)
}

// IndexRepo brings the index in line with the files on disk: changed files are
// re-read, files that no longer exist are dropped, and the graph is rebuilt if
// anything changed.
func (idx *Indexer) IndexRepo(ctx context.Context, repoPath string, repoID int64) (IndexResult, error) {
	q := idx.queries()
	repo, err := q.GetRepo(ctx, repoID)
	if err != nil {
		return IndexResult{}, fmt.Errorf("get repo: %w", err)
	}
	if err := q.SetRepoStatus(ctx, db.SetRepoStatusParams{ID: repoID, Status: "indexing"}); err != nil {
		return IndexResult{}, fmt.Errorf("set status indexing: %w", err)
	}

	result, err := idx.indexRepo(ctx, repoPath, repo)
	if err != nil {
		status := "failed"
		if ctx.Err() != nil {
			status = "pending"
		}
		// The caller's context may be the reason we failed.
		if err := q.SetRepoStatus(context.WithoutCancel(ctx), db.SetRepoStatusParams{ID: repoID, Status: status}); err != nil {
			idx.logger.Error("record index failure", "err", err, "repo_id", repoID)
		}
	}
	return result, err
}

func (idx *Indexer) indexRepo(ctx context.Context, repoPath string, repo db.Repository) (IndexResult, error) {
	start := time.Now()
	idx.logger.Info("indexing repo", "path", repoPath, "repo_id", repo.ID)
	var result IndexResult

	files, err := WalkRepo(repoPath, idx.cfg.MaxFileSize)
	if err != nil {
		return result, fmt.Errorf("walk repo: %w", err)
	}
	idx.logger.Info("walk complete", "files_found", len(files))
	idx.reportProgress("walk", len(files), start, result, nil)

	q := idx.queries()
	existingDocs, err := q.ListDocuments(ctx, repo.ID)
	if err != nil {
		return result, fmt.Errorf("list existing docs: %w", err)
	}
	if len(files) == 0 && len(existingDocs) > 0 {
		return result, fmt.Errorf("no files found in %s; keeping the existing index (is the directory mounted?)", repoPath)
	}

	// Whatever is left in stale after the walk has no indexable file on disk.
	existingByPath := make(map[string]db.Document, len(existingDocs))
	stale := make(map[string]int64, len(existingDocs))
	for _, doc := range existingDocs {
		existingByPath[doc.Path] = doc
		stale[doc.Path] = doc.ID
	}

	// Writes run in their own goroutine so the next batch can be read and
	// chunked while the previous one is stored.
	writeCh := make(chan []preparedFile, 1)
	writeDone := make(chan error, 1)
	go func() {
		var writeErr error
		for batch := range writeCh {
			if writeErr == nil {
				writeErr = idx.writeBatch(ctx, repo.ID, batch)
			}
		}
		writeDone <- writeErr
	}()

	for batch := range slices.Chunk(files, indexBatchSize) {
		if ctx.Err() != nil {
			break
		}
		var toWrite []preparedFile
		for _, res := range idx.prepareBatch(batch, existingByPath) {
			if res.err != nil {
				idx.logger.Error("prepare file", "err", res.err, "file", res.path)
				result.FilesError++
				delete(stale, res.path)
				continue
			}
			if res.action != actionRemove {
				delete(stale, res.path)
			}
			switch res.action {
			case actionWrite:
				result.FilesIndexed++
				result.TotalChunks += len(res.chunks)
				toWrite = append(toWrite, res.preparedFile)
			case actionTouch:
				result.FilesSkipped++
				toWrite = append(toWrite, res.preparedFile)
			default:
				result.FilesSkipped++
			}
		}
		if len(toWrite) > 0 {
			writeCh <- toWrite
		}
		idx.reportProgress("index", len(files), start, result, nil)
	}
	close(writeCh)
	if err := <-writeDone; err != nil {
		return result, fmt.Errorf("write batch: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}

	if err := DeleteDocuments(ctx, idx.db, repo.ID, slices.Collect(maps.Values(stale))); err != nil {
		return result, fmt.Errorf("delete stale documents: %w", err)
	}
	result.FilesRemoved = len(stale)

	if result.FilesIndexed > 0 || len(stale) > 0 || repo.Status != "ready" {
		idx.reportProgress("graph", len(files), start, result, nil)
		if err := idx.BuildGraphForRepo(ctx, repo.ID, repoPath); err != nil {
			return result, fmt.Errorf("build graph: %w", err)
		}
	}
	if err := q.MarkRepoIndexed(ctx, repo.ID); err != nil {
		return result, fmt.Errorf("set status ready: %w", err)
	}

	result.Elapsed = time.Since(start)
	idx.logger.Info("indexing complete",
		"indexed", result.FilesIndexed,
		"skipped", result.FilesSkipped,
		"errors", result.FilesError,
		"chunks", result.TotalChunks,
		"stale_removed", len(stale),
		"elapsed", result.Elapsed,
	)
	idx.reportProgress("complete", len(files), start, result, nil)
	return result, nil
}

// IndexFiles updates the index after filesystem events for the given paths.
// Paths that are gone, or no longer indexable (emptied, too large, replaced by
// a symlink), are removed, directories with everything below them. A path that
// fails does not keep the others from being updated.
func (idx *Indexer) IndexFiles(ctx context.Context, repoID int64, repoPath string, relPaths []string) error {
	var errs []error
	var written []int64
	moved := false // files appeared or disappeared
	for _, relPath := range relPaths {
		docID, change, err := idx.syncFile(ctx, repoID, relPath, filepath.Join(repoPath, relPath))
		if err != nil {
			errs = append(errs, fmt.Errorf("index %s: %w", relPath, err))
			continue
		}
		moved = moved || change == fileCreated || change == fileRemoved
		if change == fileCreated || change == fileUpdated {
			written = append(written, docID)
		}
	}
	if moved || len(written) > 0 {
		if err := idx.updateGraph(ctx, repoID, repoPath, written, moved); err != nil {
			errs = append(errs, fmt.Errorf("update graph: %w", err))
		}
	}
	return errors.Join(errs...)
}

type fileChange int

const (
	fileUnchanged fileChange = iota
	fileCreated
	fileUpdated
	fileRemoved
)

func (idx *Indexer) syncFile(ctx context.Context, repoID int64, relPath, fullPath string) (docID int64, change fileChange, err error) {
	remove := func() (int64, fileChange, error) {
		removed, err := idx.deletePath(ctx, repoID, relPath)
		if err != nil || removed == 0 {
			return 0, fileUnchanged, err
		}
		return 0, fileRemoved, nil
	}

	info, err := os.Lstat(fullPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return remove()
	case err != nil:
		return 0, fileUnchanged, err
	case info.IsDir():
		return 0, fileUnchanged, nil
	case !indexable(relPath, info, idx.cfg.MaxFileSize):
		return remove()
	}

	existing, err := idx.queries().GetDocumentByPath(ctx, db.GetDocumentByPathParams{RepoID: repoID, Path: relPath})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fileUnchanged, fmt.Errorf("get document: %w", err)
	}
	// An event means the contents must be checked even if size and mtime match:
	// coarse filesystem timestamps can preserve both across edits.
	file, err := idx.prepareFile(newFileInfo(relPath, fullPath, info), existing, false)
	if err != nil {
		return 0, fileUnchanged, err
	}
	if file.action == actionRemove {
		return remove()
	}

	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fileUnchanged, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	docID, created, err := writeFile(ctx, tx, repoID, file)
	if err != nil {
		return 0, fileUnchanged, err
	}
	if file.action == actionWrite {
		change = fileUpdated
		params := db.UpdateRepoFileCountParams{ID: repoID}
		if created {
			change = fileCreated
			params.Delta = 1
		}
		if err := idx.queries().WithTx(tx).UpdateRepoFileCount(ctx, params); err != nil {
			return 0, fileUnchanged, fmt.Errorf("update repo file count: %w", err)
		}
	}
	return docID, change, tx.Commit()
}

// deletePath removes a file, or every file below a directory, from the index.
func (idx *Indexer) deletePath(ctx context.Context, repoID int64, relPath string) (removed int, err error) {
	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	qtx := idx.queries().WithTx(tx)
	docs, err := qtx.ListDocumentsUnder(ctx, db.ListDocumentsUnderParams{
		RepoID: repoID,
		Path:   relPath,
		Prefix: relPath + string(filepath.Separator),
	})
	if err != nil {
		return 0, fmt.Errorf("find documents: %w", err)
	}
	if len(docs) == 0 {
		return 0, nil
	}
	if err := deleteDocuments(ctx, tx, repoID, docs); err != nil {
		return 0, err
	}
	if err := qtx.UpdateRepoFileCount(ctx, db.UpdateRepoFileCountParams{ID: repoID, Delta: -int64(len(docs))}); err != nil {
		return 0, fmt.Errorf("update repo file count: %w", err)
	}
	return len(docs), tx.Commit()
}

func fastHash(content []byte) string {
	h := fnv.New64a()
	h.Write(content)
	return fmt.Sprintf("%016x", h.Sum(nil))
}

const indexBatchSize = 500

type fileAction int

const (
	actionNone   fileAction = iota // size and mtime unchanged
	actionTouch                    // contents unchanged, metadata is not
	actionWrite                    // new or changed contents
	actionRemove                   // not text we can index
)

type preparedFile struct {
	action  fileAction
	path    string
	hash    string
	chunks  []chunker.Chunk
	refs    []Ref
	lang    string
	size    int64
	modTime time.Time
}

type prepareResult struct {
	preparedFile
	err error
}

func (idx *Indexer) prepareBatch(files []FileInfo, existing map[string]db.Document) []prepareResult {
	results := make([]prepareResult, len(files))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range max(idx.cfg.Concurrency, 1) {
		wg.Go(func() {
			for i := next.Add(1) - 1; i < int64(len(files)); i = next.Add(1) - 1 {
				file, err := idx.prepareFile(files[i], existing[files[i].RelPath], true)
				file.path = files[i].RelPath
				results[i] = prepareResult{file, err}
			}
		})
	}
	wg.Wait()
	return results
}

// prepareFile reads and chunks a file without touching the database. existing
// is the zero Document for files not indexed yet.
func (idx *Indexer) prepareFile(fi FileInfo, existing db.Document, trustMetadata bool) (preparedFile, error) {
	file := preparedFile{path: fi.RelPath, size: fi.Size, modTime: time.Unix(0, fi.ModTime)}
	known := existing.ID != 0
	if trustMetadata && known && existing.Size == fi.Size && existing.ModTime.Equal(file.modTime) {
		return file, nil
	}

	data, err := os.ReadFile(fi.FullPath)
	if err != nil {
		return file, fmt.Errorf("read %s: %w", fi.RelPath, err)
	}
	if len(data) == 0 || bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		file.action = actionRemove
		return file, nil
	}

	file.hash = fastHash(data)
	if known && existing.Hash == file.hash {
		file.action = actionTouch
		return file, nil
	}

	content := string(data)
	file.action = actionWrite
	file.lang = DetectLanguage(fi.RelPath)
	file.chunks = chunker.Split(file.lang, content)
	if codeLangs[file.lang] {
		file.refs = withoutDeclarations(ExtractReferences(content), file.chunks)
	}
	return file, nil
}

func (idx *Indexer) writeBatch(ctx context.Context, repoID int64, files []preparedFile) error {
	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, file := range files {
		if _, _, err := writeFile(ctx, tx, repoID, file); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// writeFile stores one prepared file. It looks the document up again because
// another process may have indexed it since it was read.
func writeFile(ctx context.Context, tx *sql.Tx, repoID int64, file preparedFile) (docID int64, created bool, err error) {
	q := db.New(tx)
	existing, err := q.GetDocumentByPath(ctx, db.GetDocumentByPathParams{RepoID: repoID, Path: file.path})
	created = errors.Is(err, sql.ErrNoRows)
	if err != nil && !created {
		return 0, false, fmt.Errorf("get document %s: %w", file.path, err)
	}

	if file.action != actionWrite {
		if created {
			return 0, false, nil
		}
		return existing.ID, false, q.UpdateDocument(ctx, db.UpdateDocumentParams{
			ID: existing.ID, Size: file.size, Hash: existing.Hash, ModTime: file.modTime,
			MimeType: existing.MimeType, Language: existing.Language,
		})
	}

	language := sql.NullString{String: file.lang, Valid: file.lang != ""}
	mimeType := sql.NullString{}
	if file.lang != "" {
		mimeType = sql.NullString{String: "text/" + file.lang, Valid: true}
	}
	if created {
		existing, err = q.CreateDocument(ctx, db.CreateDocumentParams{
			RepoID: repoID, Path: file.path, Size: file.size, Hash: file.hash, ModTime: file.modTime,
			MimeType: mimeType, Language: language,
		})
	} else {
		err = errors.Join(
			q.UpdateDocument(ctx, db.UpdateDocumentParams{
				ID: existing.ID, Size: file.size, Hash: file.hash, ModTime: file.modTime,
				MimeType: mimeType, Language: language,
			}),
			q.DeleteChunksByDoc(ctx, existing.ID),
			q.DeleteSymbolsByDoc(ctx, existing.ID),
			q.DeleteRefsByDoc(ctx, existing.ID),
		)
	}
	if err != nil {
		return 0, false, fmt.Errorf("write document %s: %w", file.path, err)
	}

	if err := insertContents(ctx, tx, existing.ID, file); err != nil {
		return 0, false, fmt.Errorf("write contents of %s: %w", file.path, err)
	}
	return existing.ID, created, nil
}

// insertContents stores chunks, symbols and refs. The chunker counts lines and
// columns from zero; the database, like editors, counts from one.
func insertContents(ctx context.Context, tx *sql.Tx, docID int64, file preparedFile) error {
	var symbols []chunker.Symbol
	for _, c := range file.chunks {
		symbols = append(symbols, c.Symbols...)
	}
	return errors.Join(
		batchExec(ctx, tx, "INSERT INTO chunks (doc_id, chunk_index, content, start_line) VALUES ", 4, len(file.chunks),
			func(i int) []any {
				c := file.chunks[i]
				return []any{docID, c.Index, c.Content, c.StartLine + 1}
			}),
		batchExec(ctx, tx, "INSERT INTO symbols (doc_id, name, kind, line, col) VALUES ", 5, len(symbols),
			func(i int) []any {
				s := symbols[i]
				return []any{docID, s.Name, s.Kind, s.Line + 1, s.Col + 1}
			}),
		batchExec(ctx, tx, "INSERT INTO refs (doc_id, name, line, col) VALUES ", 4, len(file.refs),
			func(i int) []any {
				r := file.refs[i]
				return []any{docID, r.Name, r.Line + 1, r.Col + 1}
			}),
	)
}

const maxSQLiteParams = 999

// batchExec appends n rows of placeholders to prefix, split over as many
// statements as the parameter limit requires.
func batchExec(ctx context.Context, tx *sql.Tx, prefix string, paramsPerRow, n int, row func(i int) []any) error {
	placeholders := "(?" + strings.Repeat(", ?", paramsPerRow-1) + ")"
	maxRows := maxSQLiteParams / paramsPerRow
	for start := 0; start < n; start += maxRows {
		rows := min(maxRows, n-start)
		args := make([]any, 0, rows*paramsPerRow)
		for i := range rows {
			args = append(args, row(start+i)...)
		}
		query := prefix + placeholders + strings.Repeat(", "+placeholders, rows-1)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}
