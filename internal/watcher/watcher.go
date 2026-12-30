package watcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"log/slog"

	"github.com/cryskram/relith/internal/config"
	"github.com/cryskram/relith/internal/indexer"
)

// everything stands for a change of any file.
const everything = "."

type Watcher struct {
	fsWatcher *fsnotify.Watcher
	debouncer *Debouncer
	indexer   *indexer.Indexer
	repoPath  string
	repoID    int64
	logger    *slog.Logger
	cfg       config.WatcherConfig
	ignoreMu  sync.RWMutex
	ignore    *indexer.RepoIgnoreMatcher

	cancel context.CancelFunc
	done   chan struct{}
}

func New(repoPath string, repoID int64, idx *indexer.Indexer, logger *slog.Logger, cfg config.WatcherConfig) *Watcher {
	return &Watcher{
		repoPath: repoPath,
		repoID:   repoID,
		indexer:  idx,
		logger:   logger.With("component", "watcher", "repo", repoPath),
		cfg:      cfg,
		done:     make(chan struct{}),
	}
}

func (w *Watcher) Start(ctx context.Context) error {
	matcher, err := indexer.NewRepoIgnoreMatcher(w.repoPath)
	if err != nil {
		return fmt.Errorf("ignore rules: %w", err)
	}
	w.ignore = matcher

	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("fsnotify: %w", err)
	}
	w.fsWatcher = fw

	if err := w.addTree(w.repoPath, nil); err != nil {
		fw.Close()
		return fmt.Errorf("add tree: %w", err)
	}

	debounceInterval := w.cfg.Debounce
	if debounceInterval <= 0 {
		debounceInterval = time.Second
	}

	w.debouncer = NewDebouncer(debounceInterval, w.handleChanges)

	ctx, cancel := context.WithCancel(ctx)
	w.cancel = cancel

	go w.loop(ctx)

	w.logger.Info("watcher started", "debounce", debounceInterval)
	return nil
}

func (w *Watcher) Stop() {
	if w.cancel != nil {
		w.cancel()
	}
	if w.debouncer != nil {
		w.debouncer.Stop()
	}
	if w.fsWatcher != nil {
		w.fsWatcher.Close()
	}
	<-w.done
	w.logger.Info("watcher stopped")
}

func (w *Watcher) loop(ctx context.Context) {
	defer close(w.done)

	for {
		select {
		case event, ok := <-w.fsWatcher.Events:
			if !ok {
				return
			}
			w.handleEvent(event)

		case err, ok := <-w.fsWatcher.Errors:
			if !ok {
				return
			}
			w.logger.Error("watcher error", "err", err)
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				w.debouncer.Add(everything)
			}

		case <-ctx.Done():
			return
		}
	}
}

func (w *Watcher) handleEvent(event fsnotify.Event) {
	if event.Has(fsnotify.Chmod) {
		return
	}

	rel, err := filepath.Rel(w.repoPath, event.Name)
	if err != nil {
		return
	}
	if w.shouldSkip(rel) {
		return
	}

	if event.Has(fsnotify.Rename) {
		w.forgetTree(event.Name)
	}
	if event.Has(fsnotify.Create) {
		info, err := os.Stat(event.Name)
		if err == nil && info.IsDir() {
			// Files may have landed in the directory before it was watched.
			if err := w.addTree(event.Name, w.debouncer.Add); err != nil {
				w.logger.Warn("add tree", "err", err, "dir", event.Name)
			}
			return
		}
	}

	w.debouncer.Add(rel)
}

func (w *Watcher) handleChanges(paths []string) {
	ctx := context.Background()
	for _, relPath := range paths {
		if relPath == everything || filepath.Base(relPath) == ".gitignore" {
			w.reindex(ctx)
			return
		}
	}

	w.logger.Debug("files changed", "count", len(paths))
	if err := w.indexer.IndexFiles(ctx, w.repoID, w.repoPath, paths); err != nil {
		w.logger.Error("index changes", "err", err)
	}
}

// forgetTree stops watching what was below a directory that has been renamed.
// The system keeps watching it but reports its old path, and adding it again
// under the new one has no effect while that lasts.
func (w *Watcher) forgetTree(dir string) {
	for _, path := range w.fsWatcher.WatchList() {
		if path == dir || strings.HasPrefix(path, dir+string(filepath.Separator)) {
			_ = w.fsWatcher.Remove(path) // gone if the directory was deleted
		}
	}
}

// addTree watches root and every directory below it that is not ignored,
// reporting the files it passes to onFile if that is set.
func (w *Watcher) addTree(root string, onFile func(relPath string)) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(w.repoPath, path)
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			if onFile != nil && !w.shouldSkip(rel) {
				onFile(rel)
			}
			return nil
		}
		if rel != "." {
			if w.shouldSkip(rel) {
				return filepath.SkipDir
			}
			if matcher := w.ignoreMatcher(); matcher != nil {
				if err := matcher.EnterDirectory(filepath.ToSlash(rel)); err != nil {
					return fmt.Errorf("load ignore rules for %s: %w", rel, err)
				}
			}
		}
		if err := w.fsWatcher.Add(path); err != nil {
			w.logger.Warn("watch add dir failed", "err", err, "path", path)
		}
		return nil
	})
}

func (w *Watcher) shouldSkip(relPath string) bool {
	fullPath := filepath.Join(w.repoPath, relPath)
	info, err := os.Stat(fullPath)
	if err != nil {
		return false
	}
	base := filepath.Base(relPath)
	if base == ".gitignore" {
		return false
	}
	if base == ".git" || (!info.IsDir() && indexer.SkipHidden(base)) {
		return true
	}
	matcher := w.ignoreMatcher()
	if matcher == nil {
		return false
	}
	ignored, err := matcher.IsIgnored(filepath.ToSlash(relPath), info.IsDir())
	if err != nil {
		w.logger.Warn("match ignore rules", "err", err, "path", relPath)
		return true
	}
	return ignored
}

func (w *Watcher) ignoreMatcher() *indexer.RepoIgnoreMatcher {
	w.ignoreMu.RLock()
	defer w.ignoreMu.RUnlock()
	return w.ignore
}

// reindex looks at the whole repository, after ignore rules changed or events
// were lost.
func (w *Watcher) reindex(ctx context.Context) {
	matcher, err := indexer.NewRepoIgnoreMatcher(w.repoPath)
	if err != nil {
		w.logger.Error("reload ignore rules", "err", err)
		return
	}
	w.ignoreMu.Lock()
	w.ignore = matcher
	w.ignoreMu.Unlock()
	if err := w.addTree(w.repoPath, nil); err != nil {
		w.logger.Warn("refresh watched directories", "err", err)
	}
	if _, err := w.indexer.IndexRepo(ctx, w.repoPath, w.repoID); err != nil {
		w.logger.Error("reindex repository", "err", err)
	}
}
