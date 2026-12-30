package indexer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/cryskram/relith/internal/db"
)

// Refresher brings the index in line with the disk right before it is used, so
// that answers do not depend on a watcher running.
type Refresher struct {
	idx *Indexer

	mu sync.Mutex // one refresh at a time
	// skipped remembers the files of each repository that are not indexed because
	// of what is in them, which would look new every time.
	skipped map[int64]map[string]FileInfo
}

func NewRefresher(idx *Indexer) *Refresher {
	return &Refresher{idx: idx, skipped: map[int64]map[string]FileInfo{}}
}

// Outdated names a repository whose index may not match the disk, and why.
type Outdated struct {
	Repo   string
	Reason string
}

// abandonedAfter is how long an indexing run may show no sign of life before it
// is taken for one that was killed.
const abandonedAfter = 5 * time.Minute

// Refresh indexes what changed in the repositories and returns those it could
// not bring up to date.
func (r *Refresher) Refresh(ctx context.Context, repos []db.Repository) []Outdated {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Walking is mostly waiting for the disk; the database takes turns anyway.
	outdated := make([]Outdated, len(repos))
	limit := make(chan struct{}, runtime.GOMAXPROCS(0))
	skipped := make([]map[string]FileInfo, len(repos))
	var wg sync.WaitGroup
	for i, repo := range repos {
		limit <- struct{}{}
		wg.Go(func() {
			defer func() { <-limit }()
			var err error
			skipped[i], err = r.refresh(ctx, repo, r.skipped[repo.ID])
			if err != nil {
				r.idx.logger.Warn("refresh index", "repo", repo.Name, "err", err)
				outdated[i] = Outdated{Repo: repo.Name, Reason: err.Error()}
			}
		})
	}
	wg.Wait()
	for i, repo := range repos {
		r.skipped[repo.ID] = skipped[i]
	}
	return slices.DeleteFunc(outdated, func(o Outdated) bool { return o.Repo == "" })
}

func (r *Refresher) refresh(ctx context.Context, repo db.Repository, skipped map[string]FileInfo) (map[string]FileInfo, error) {
	if repo.Status == "indexing" && time.Since(repo.UpdatedAt) < abandonedAfter {
		return skipped, errors.New("it is being indexed right now")
	}
	files, err := WalkRepo(repo.Path, r.idx.cfg.MaxFileSize)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = fmt.Errorf("its folder %s does not exist", repo.Path)
		}
		return skipped, err
	}
	docs, err := r.idx.queries().ListDocuments(ctx, repo.ID)
	if err != nil {
		return skipped, fmt.Errorf("list documents: %w", err)
	}
	if len(files) == 0 && len(docs) > 0 {
		return skipped, fmt.Errorf("no files found in %s (is it mounted?)", repo.Path)
	}

	changed, added := changedFiles(files, docs, skipped)
	switch {
	case repo.Status != "ready" || len(changed) > maxGraphUpdates:
		_, err = r.idx.IndexRepo(ctx, repo.Path, repo.ID)
	case len(changed) > 0:
		err = r.idx.IndexFiles(ctx, repo.ID, repo.Path, changed)
	}
	if len(added) == 0 {
		return skipped, err
	}
	// Files that were new and still are not in the index stay out until they change.
	docs, listErr := r.idx.queries().ListDocuments(ctx, repo.ID)
	if listErr != nil {
		return skipped, errors.Join(err, listErr)
	}
	for _, doc := range docs {
		delete(added, doc.Path)
	}
	for path, file := range skipped {
		if _, again := added[path]; !again {
			added[path] = file
		}
	}
	return added, err
}

// changedFiles compares a walk with the index. It returns the paths to index
// again, and among those the files the index does not know.
func changedFiles(files []FileInfo, docs []db.Document, skipped map[string]FileInfo) (changed []string, added map[string]FileInfo) {
	added = map[string]FileInfo{}
	gone := make(map[string]db.Document, len(docs))
	for _, doc := range docs {
		gone[doc.Path] = doc
	}
	for _, file := range files {
		doc, known := gone[file.RelPath]
		delete(gone, file.RelPath)
		if known && doc.Size == file.Size && doc.ModTime.Equal(time.Unix(0, file.ModTime)) {
			continue
		}
		if !known {
			if skipped[file.RelPath] == file {
				continue
			}
			added[file.RelPath] = file
		}
		changed = append(changed, file.RelPath)
	}
	for path := range gone {
		changed = append(changed, path)
	}
	return changed, added
}

// RepoAt returns the repository that contains the absolute path dir, the
// innermost if several do.
func RepoAt(repos []db.Repository, dir string) (db.Repository, bool) {
	var best db.Repository
	for _, repo := range repos {
		rel, err := filepath.Rel(repo.Path, dir)
		if err == nil && filepath.IsLocal(rel) && len(repo.Path) > len(best.Path) {
			best = repo
		}
	}
	return best, best.ID != 0
}
