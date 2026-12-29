package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/cryskram/relith/internal/api"
	"github.com/cryskram/relith/internal/app"
	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/indexer"
	"github.com/cryskram/relith/internal/watcher"
)

type Daemon struct {
	app      *app.App
	apiSrv   *api.Server
	watchers map[int64]*watcher.Watcher // by repository id
}

func New(a *app.App) *Daemon {
	return &Daemon{app: a, watchers: map[int64]*watcher.Watcher{}}
}

func (d *Daemon) Run(ctx context.Context) error {
	if err := d.initDataDir(); err != nil {
		return err
	}

	if err := d.openDB(); err != nil {
		return err
	}
	defer d.closeDB()

	if ctx == nil {
		ctx = context.Background()
	}

	if err := db.Migrate(ctx, d.app.DB); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	d.apiSrv = api.New(d.app.DB, d.app.Logger, d.app.Config)
	if err := d.apiSrv.Start(); err != nil {
		return fmt.Errorf("api server: %w", err)
	}
	defer d.stopAPI()

	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()

	watching := make(chan struct{})
	go func() {
		defer close(watching)
		d.watchRepos(ctx)
	}()

	<-ctx.Done()
	<-watching

	if errors.Is(ctx.Err(), context.Canceled) {
		return nil
	}
	return ctx.Err()
}

// repoSyncInterval is how soon repositories added or removed by another
// process are noticed.
const repoSyncInterval = 10 * time.Second

func (d *Daemon) watchRepos(ctx context.Context) {
	if d.app.Config == nil || !d.app.Config.Watcher.Enabled {
		return
	}
	defer d.stopWatchers()
	ticker := time.NewTicker(repoSyncInterval)
	defer ticker.Stop()
	for {
		if err := d.syncRepos(ctx); err != nil && ctx.Err() == nil {
			d.app.Logger.Error("sync repositories", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// syncRepos watches every registered repository and indexes newly watched ones
// to catch up on changes made while nothing was watching.
func (d *Daemon) syncRepos(ctx context.Context) error {
	repos, err := db.New(d.app.DB).ListRepos(ctx)
	if err != nil {
		return fmt.Errorf("list repos: %w", err)
	}

	idx := indexer.New(d.app.DB, d.app.Logger, d.app.Config.Indexer)
	registered := map[int64]bool{}
	var added []db.Repository
	for _, repo := range repos {
		registered[repo.ID] = true
		if d.watchers[repo.ID] != nil {
			continue
		}
		if _, err := os.Stat(repo.Path); err != nil {
			continue // not mounted yet, or gone; look again next time
		}
		w := watcher.New(repo.Path, repo.ID, idx, d.app.Logger, d.app.Config.Watcher)
		if err := w.Start(ctx); err != nil {
			d.app.Logger.Error("start watcher", "err", err, "repo", repo.Path)
			continue
		}
		d.watchers[repo.ID] = w
		added = append(added, repo)
	}
	for id, w := range d.watchers {
		if !registered[id] {
			w.Stop()
			delete(d.watchers, id)
		}
	}
	for _, repo := range added {
		if _, err := idx.IndexRepo(ctx, repo.Path, repo.ID); err != nil && ctx.Err() == nil {
			d.app.Logger.Error("index repository", "err", err, "repo", repo.Path)
		}
	}
	return nil
}

func (d *Daemon) stopWatchers() {
	for id, w := range d.watchers {
		w.Stop()
		delete(d.watchers, id)
	}
}

func (d *Daemon) stopAPI() {
	if d.apiSrv != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := d.apiSrv.Stop(shutdownCtx); err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				d.app.Logger.Error("stop api server", "err", err)
			}
		}
	}
}

func (d *Daemon) initDataDir() error {
	dir := d.app.Config.Core.DataDir
	if dir == "" {
		return fmt.Errorf("data dir not configured")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create data dir %s: %w", dir, err)
	}
	return nil
}

func (d *Daemon) openDB() error {
	if d.app.DB != nil {
		return nil
	}
	path := filepath.Join(d.app.Config.Core.DataDir, "relith.db")
	database, err := db.Open(path)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	d.app.DB = database
	return nil
}

func (d *Daemon) closeDB() {
	if d.app.DB != nil {
		if err := d.app.DB.Close(); err != nil {
			d.app.Logger.Error("close database", "err", err)
		}
	}
}
