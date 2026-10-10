package indexer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cryskram/relith/internal/config"
	"github.com/cryskram/relith/internal/contextstore"
	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/testutil"
)

func TestWalkRepoHonorsGitignoreAndKeepsUsefulDirectories(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))

	root := t.TempDir()
	files := map[string]string{
		".gitignore":                "*.relithignored\n!keep.relithignored\nbuild/\n",
		"main.go":                   "package main\n",
		"drop.relithignored":        "ignore me\n",
		"keep.relithignored":        "keep me\n",
		"build/generated.go":        "package build\n",
		"scripts/task.go":           "package scripts\n",
		"tools/generator.go":        "package tools\n",
		"generated/schema.go":       "package generated\n",
		"src/.gitignore":            "*.relithtmp\n!keep.relithtmp\n",
		"src/drop.relithtmp":        "ignore nested\n",
		"src/keep.relithtmp":        "keep nested\n",
		"node_modules/pkg/index.js": "module.exports = {}\n",
	}
	for rel, content := range files {
		fullPath := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	found := make(map[string]bool)
	walked, err := WalkRepo(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range walked {
		found[filepath.ToSlash(file.RelPath)] = true
	}

	for _, rel := range []string{"main.go", "keep.relithignored", "src/keep.relithtmp", "scripts/task.go", "tools/generator.go", "generated/schema.go"} {
		if !found[rel] {
			t.Errorf("expected %s to be indexed", rel)
		}
	}
	for _, rel := range []string{"drop.relithignored", "build/generated.go", "src/drop.relithtmp", "node_modules/pkg/index.js"} {
		if found[rel] {
			t.Errorf("expected %s to be ignored", rel)
		}
	}
}

func TestIndexRepoDetectsSameSizeChangeWithinOneSecond(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	before := "package main\nfunc alpha() {}\n"
	after := "package main\nfunc bravo() {}\n"
	if len(before) != len(after) {
		t.Fatal("test contents must have equal size")
	}
	baseTime := time.Date(2026, 1, 2, 3, 4, 5, 100_000_000, time.UTC)
	writeFileWithModTime(t, path, before, baseTime)

	fixture := testutil.NewDB(t)
	repo := fixture.CreateRepo(root, "freshness")
	idx := New(fixture.SQL, testutil.DiscardLogger(), config.IndexerConfig{Concurrency: 2, MaxFileSize: 1 << 20})
	if _, err := idx.IndexRepo(context.Background(), root, repo.ID); err != nil {
		t.Fatalf("initial index: %v", err)
	}

	writeFileWithModTime(t, path, after, baseTime.Add(200*time.Millisecond))
	if _, err := idx.IndexRepo(context.Background(), root, repo.ID); err != nil {
		t.Fatalf("reindex: %v", err)
	}

	doc, err := fixture.Queries().GetDocumentByPath(context.Background(), db.GetDocumentByPathParams{
		RepoID: repo.ID,
		Path:   "main.go",
	})
	if err != nil {
		t.Fatalf("get indexed document: %v", err)
	}
	chunks, err := fixture.Queries().ListChunks(context.Background(), doc.ID)
	if err != nil {
		t.Fatalf("list chunks: %v", err)
	}
	var content strings.Builder
	for _, chunk := range chunks {
		content.WriteString(chunk.Content)
	}
	if !strings.Contains(content.String(), "bravo") || strings.Contains(content.String(), "alpha") {
		t.Fatalf("index has stale content after same-size, same-second edit: %q", content.String())
	}
	if got := doc.ModTime.UnixNano(); got != baseTime.Add(200*time.Millisecond).UnixNano() {
		t.Errorf("stored mtime = %d, want %d", got, baseTime.Add(200*time.Millisecond).UnixNano())
	}
}

func TestIndexFileStoresCurrentSizeAndContent(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	writeFileWithModTime(t, path, "package main\nfunc a() {}\n", time.Now())

	fixture := testutil.NewDB(t)
	repo := fixture.CreateRepo(root, "watcher-update")
	idx := New(fixture.SQL, testutil.DiscardLogger(), config.IndexerConfig{Concurrency: 2, MaxFileSize: 1 << 20})
	if _, err := idx.IndexRepo(context.Background(), root, repo.ID); err != nil {
		t.Fatalf("initial index: %v", err)
	}

	updated := "package main\nfunc a() { println(\"updated\") }\n"
	writeFileWithModTime(t, path, updated, time.Now().Add(time.Second))
	if err := idx.IndexFile(context.Background(), repo.ID, "main.go", path); err != nil {
		t.Fatalf("index changed file: %v", err)
	}

	doc, err := fixture.Queries().GetDocumentByPath(context.Background(), db.GetDocumentByPathParams{
		RepoID: repo.ID,
		Path:   "main.go",
	})
	if err != nil {
		t.Fatalf("get indexed document: %v", err)
	}
	if doc.Size != int64(len(updated)) {
		t.Errorf("stored size = %d, want %d", doc.Size, len(updated))
	}
	chunks, err := fixture.Queries().ListChunks(context.Background(), doc.ID)
	if err != nil {
		t.Fatalf("list chunks: %v", err)
	}
	var content strings.Builder
	for _, chunk := range chunks {
		content.WriteString(chunk.Content)
	}
	if !strings.Contains(content.String(), "updated") {
		t.Errorf("index does not contain changed file content: %q", content.String())
	}
}

func TestIndexFileDetectsSameSizeChangeWithUnchangedMtime(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	before := "package main\nfunc alpha() {}\n"
	after := "package main\nfunc bravo() {}\n"
	if len(before) != len(after) {
		t.Fatal("test contents must have equal size")
	}
	mtime := time.Date(2026, 1, 2, 3, 4, 5, 100_000_000, time.UTC)
	writeFileWithModTime(t, path, before, mtime)

	fixture := testutil.NewDB(t)
	repo := fixture.CreateRepo(root, "watcher-same-mtime")
	idx := New(fixture.SQL, testutil.DiscardLogger(), config.IndexerConfig{Concurrency: 1, MaxFileSize: 1 << 20})
	if _, err := idx.IndexRepo(context.Background(), root, repo.ID); err != nil {
		t.Fatalf("initial index: %v", err)
	}

	writeFileWithModTime(t, path, after, mtime)
	if err := idx.IndexFile(context.Background(), repo.ID, "main.go", path); err != nil {
		t.Fatalf("index changed file: %v", err)
	}
	doc, err := fixture.Queries().GetDocumentByPath(context.Background(), db.GetDocumentByPathParams{
		RepoID: repo.ID,
		Path:   "main.go",
	})
	if err != nil {
		t.Fatalf("get indexed document: %v", err)
	}
	chunks, err := fixture.Queries().ListChunks(context.Background(), doc.ID)
	if err != nil {
		t.Fatalf("list chunks: %v", err)
	}
	var content strings.Builder
	for _, chunk := range chunks {
		content.WriteString(chunk.Content)
	}
	if !strings.Contains(content.String(), "bravo") || strings.Contains(content.String(), "alpha") {
		t.Fatalf("watcher index kept stale content for an unchanged mtime: %q", content.String())
	}
}

func TestIndexFileDeletesDocumentWhenFileBecomesEmpty(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	writeFileWithModTime(t, path, "package main\nfunc existing() {}\n", time.Now())

	fixture := testutil.NewDB(t)
	repo := fixture.CreateRepo(root, "watcher-empty-file")
	idx := New(fixture.SQL, testutil.DiscardLogger(), config.IndexerConfig{Concurrency: 1, MaxFileSize: 1 << 20})
	if _, err := idx.IndexRepo(context.Background(), root, repo.ID); err != nil {
		t.Fatalf("initial index: %v", err)
	}

	writeFileWithModTime(t, path, "", time.Now().Add(time.Second))
	if err := idx.IndexFile(context.Background(), repo.ID, "main.go", path); err != nil {
		t.Fatalf("index empty file: %v", err)
	}
	var remaining int
	if err := fixture.SQL.QueryRowContext(context.Background(), `SELECT count(*) FROM documents WHERE repo_id = ? AND path = ?`, repo.ID, "main.go").Scan(&remaining); err != nil {
		t.Fatalf("count indexed document: %v", err)
	}
	if remaining != 0 {
		t.Errorf("empty file remains indexed: %d documents", remaining)
	}
}

func TestDeleteFileRemovesFullTextRows(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	writeFileWithModTime(t, path, "package main\nfunc uniqueRelithMarker() {}\n", time.Now())

	fixture := testutil.NewDB(t)
	repo := fixture.CreateRepo(root, "delete-index")
	idx := New(fixture.SQL, testutil.DiscardLogger(), config.IndexerConfig{Concurrency: 1, MaxFileSize: 1 << 20})
	if _, err := idx.IndexRepo(context.Background(), root, repo.ID); err != nil {
		t.Fatalf("initial index: %v", err)
	}

	if err := idx.DeleteFile(context.Background(), repo.ID, "main.go"); err != nil {
		t.Fatalf("delete indexed file: %v", err)
	}
	var remaining int
	if err := fixture.SQL.QueryRowContext(context.Background(), `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'uniqueRelithMarker'`).Scan(&remaining); err != nil {
		t.Fatalf("query full-text rows: %v", err)
	}
	if remaining != 0 {
		t.Errorf("stale full-text matches after delete = %d, want 0", remaining)
	}
}

func TestForeignKeyCascadeKeepsBothFTSIndexesClean(t *testing.T) {
	fixture := testutil.NewDB(t)
	repo := fixture.CreateRepo("/tmp/cascade-fts", "cascade-fts")
	doc := fixture.CreateDocument(repo.ID, "main.go", "Go")
	fixture.CreateChunk(doc.ID, 0, "uniqueCascadeChunkMarker")
	if _, err := contextstore.New(fixture.SQL).Save(context.Background(), contextstore.SaveRequest{
		RepoID: repo.ID, RepoName: repo.Name, Kind: "fact", Title: "Cascade marker",
		Content: "uniqueCascadeContextMarker",
	}); err != nil {
		t.Fatalf("save context entry: %v", err)
	}

	for table, token := range map[string]string{
		"chunks_fts":          "uniqueCascadeChunkMarker",
		"context_entries_fts": "uniqueCascadeContextMarker",
	} {
		var count int
		query := `SELECT count(*) FROM ` + table + ` WHERE ` + table + ` MATCH ?`
		if err := fixture.SQL.QueryRowContext(context.Background(), query, token).Scan(&count); err != nil {
			t.Fatalf("count initial %s matches: %v", table, err)
		}
		if count != 1 {
			t.Fatalf("initial %s match count = %d, want 1", table, count)
		}
	}

	if _, err := fixture.SQL.ExecContext(context.Background(), `DELETE FROM repositories WHERE id = ?`, repo.ID); err != nil {
		t.Fatalf("delete repository by cascade: %v", err)
	}
	for table, token := range map[string]string{
		"chunks_fts":          "uniqueCascadeChunkMarker",
		"context_entries_fts": "uniqueCascadeContextMarker",
	} {
		var count int
		query := `SELECT count(*) FROM ` + table + ` WHERE ` + table + ` MATCH ?`
		if err := fixture.SQL.QueryRowContext(context.Background(), query, token).Scan(&count); err != nil {
			t.Fatalf("count post-cascade %s matches: %v", table, err)
		}
		if count != 0 {
			t.Errorf("stale %s matches after repository cascade = %d, want 0", table, count)
		}
	}
}

func writeFileWithModTime(t *testing.T, path, content string, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatal(err)
	}
}
