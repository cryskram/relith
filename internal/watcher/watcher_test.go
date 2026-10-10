package watcher

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/cryskram/relith/internal/config"
	"github.com/cryskram/relith/internal/indexer"
	"github.com/cryskram/relith/internal/testutil"
)

func TestDebouncer_FiresAfterInterval(t *testing.T) {
	var mu sync.Mutex
	var got []string
	done := make(chan struct{})

	d := NewDebouncer(50*time.Millisecond, func(paths []string) {
		mu.Lock()
		got = append(got, paths...)
		mu.Unlock()
		close(done)
	})
	defer d.Stop()

	d.Add("file1.go")
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for debouncer to fire")
	}

	mu.Lock()
	if len(got) != 1 || got[0] != "file1.go" {
		t.Errorf("expected [file1.go], got %v", got)
	}
	mu.Unlock()
}

func TestDebouncer_CoalescesMultiple(t *testing.T) {
	var mu sync.Mutex
	var got []string
	done := make(chan struct{})

	d := NewDebouncer(50*time.Millisecond, func(paths []string) {
		mu.Lock()
		got = append(got, paths...)
		mu.Unlock()
		close(done)
	})
	defer d.Stop()

	d.Add("file1.go")
	time.Sleep(5 * time.Millisecond)
	d.Add("file2.go")
	time.Sleep(5 * time.Millisecond)
	d.Add("file1.go") // duplicate

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for debouncer to fire")
	}

	mu.Lock()
	if len(got) != 2 {
		t.Errorf("expected 2 unique paths, got %d: %v", len(got), got)
	}
	mu.Unlock()
}

func TestDebouncer_StopCancels(t *testing.T) {
	fired := make(chan struct{}, 1)

	d := NewDebouncer(100*time.Millisecond, func(paths []string) {
		fired <- struct{}{}
	})

	d.Add("file.go")
	d.Stop()

	select {
	case <-fired:
		t.Error("debouncer fired after stop")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestDebouncer_EmptyFire(t *testing.T) {
	// fire() with empty set should not panic
	d := NewDebouncer(50*time.Millisecond, func(paths []string) {})
	d.fire()
}

func TestIgnoreRuleChangeReindexesRepo(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("src/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "src", "main.go")
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("package main\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	fixture := testutil.NewDB(t)
	repo := fixture.CreateRepo(root, "ignore-reload")
	idx := indexer.New(fixture.SQL, testutil.DiscardLogger(), config.IndexerConfig{Concurrency: 1, MaxFileSize: 1 << 20})
	if _, err := idx.IndexRepo(context.Background(), root, repo.ID); err != nil {
		t.Fatalf("initial index: %v", err)
	}
	var count int
	if err := fixture.SQL.QueryRowContext(context.Background(), `SELECT count(*) FROM documents WHERE repo_id = ?`, repo.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("initially ignored directory has %d indexed files, want 0", count)
	}

	fsWatcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer fsWatcher.Close()
	matcher, err := indexer.NewRepoIgnoreMatcher(root)
	if err != nil {
		t.Fatal(err)
	}
	w := New(root, repo.ID, idx, testutil.DiscardLogger(), config.WatcherConfig{})
	w.fsWatcher = fsWatcher
	w.ignore = matcher
	if err := w.addTree(root); err != nil {
		t.Fatalf("watch initial tree: %v", err)
	}

	if err := os.WriteFile(filepath.Join(root, ".gitignore"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	w.handleChanges([]string{".gitignore"})
	if err := fixture.SQL.QueryRowContext(context.Background(), `SELECT count(*) FROM documents WHERE repo_id = ? AND path = ?`, repo.ID, "src/main.go").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("file was not indexed after ignore rule removal: document count = %d", count)
	}
}

func TestShouldSkip(t *testing.T) {
	root := t.TempDir()
	contents := map[string]string{
		".git/config":               "git internals",
		".gitignore":                "ignored.go\n",
		"main.go":                   "package main",
		"ignored.go":                "package ignored",
		"src/.gitignore":            "*.ignored\n",
		"src/.hidden":               "hidden",
		"src/temporary.ignored":     "ignored by nested rule",
		"src/util.go":               "package src",
		".github/workflows/ci.yml":  "name: ci",
		"node_modules/pkg/index.js": "module.exports = {}",
		"vendor/pkg/main.go":        "package pkg",
		"empty.go":                  "",
	}
	for relPath, content := range contents {
		fullPath := filepath.Join(root, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	matcher, err := indexer.NewRepoIgnoreMatcher(root)
	if err != nil {
		t.Fatal(err)
	}
	w := New(root, 1, nil, testutil.DiscardLogger(), config.WatcherConfig{})
	w.ignore = matcher

	tests := []struct {
		path string
		skip bool
	}{
		{"main.go", false},
		{".git/config", true},
		{"src/.hidden", true},
		{"node_modules/pkg/index.js", true},
		{"vendor/pkg/main.go", true},
		{"src/util.go", false},
		{"ignored.go", true},
		{"src/temporary.ignored", true},
		{".github/workflows/ci.yml", false},
		{"empty.go", false},
		{".gitignore", false},
	}
	for _, tc := range tests {
		if got := w.shouldSkip(tc.path); got != tc.skip {
			t.Errorf("shouldSkip(%q) = %v, want %v", tc.path, got, tc.skip)
		}
	}
}
