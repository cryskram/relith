package contextstore

import (
	"context"
	"errors"
	"testing"

	"github.com/cryskram/relith/internal/testutil"
)

func TestSaveSearchArchiveAndRepositoryIsolation(t *testing.T) {
	fixture := testutil.NewDB(t)
	repoA := fixture.CreateRepo("/tmp/context-a", "context-a")
	repoB := fixture.CreateRepo("/tmp/context-b", "context-b")
	store := New(fixture.SQL)

	saved, err := store.Save(context.Background(), SaveRequest{
		RepoID:   repoA.ID,
		RepoName: repoA.Name,
		Kind:     "decision",
		Title:    "Retry behavior",
		Content:  "Use bounded retries for deploy operations; pause before retrying a transient failure.",
		Path:     "internal/deploy/retry.go",
		Source:   "internal/deploy/retry.go:42",
		Author:   "pi-agent-a",
	})
	if err != nil {
		t.Fatalf("save context: %v", err)
	}
	if saved.ID <= 0 || saved.Status != "active" || saved.Author != "pi-agent-a" {
		t.Fatalf("unexpected saved entry: %+v", saved)
	}

	if _, err := store.Save(context.Background(), SaveRequest{
		RepoID:   repoB.ID,
		RepoName: repoB.Name,
		Kind:     "gotcha",
		Title:    "Unrelated note",
		Content:  "Deploy retries must not share state between projects.",
		Author:   "pi-agent-b",
	}); err != nil {
		t.Fatalf("save second repository entry: %v", err)
	}

	results, err := store.Search(context.Background(), repoA.ID, "deploy pause", 0)
	if err != nil {
		t.Fatalf("search context: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("search returned %d entries, want 1: %+v", len(results), results)
	}
	if results[0].RepoName != repoA.Name || results[0].Path != "internal/deploy/retry.go" || results[0].Source != "internal/deploy/retry.go:42" {
		t.Errorf("search result lost scope or provenance: %+v", results[0])
	}

	if err := store.Archive(context.Background(), repoA.ID, saved.ID); err != nil {
		t.Fatalf("archive context: %v", err)
	}
	results, err = store.Search(context.Background(), repoA.ID, "deploy pause", 0)
	if err != nil {
		t.Fatalf("search archived context: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("archived entry remains searchable: %+v", results)
	}
	if err := store.Archive(context.Background(), repoA.ID, saved.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("archiving an inactive entry error = %v, want ErrNotFound", err)
	}
}

func TestSaveRejectsInvalidFieldsAndRepositoryTraversal(t *testing.T) {
	fixture := testutil.NewDB(t)
	repo := fixture.CreateRepo("/tmp/context-validation", "context-validation")
	store := New(fixture.SQL)

	cases := []SaveRequest{
		{RepoID: repo.ID, Kind: "unknown", Title: "Title", Content: "Content"},
		{RepoID: repo.ID, Kind: "fact", Title: "", Content: "Content"},
		{RepoID: repo.ID, Kind: "fact", Title: "Title", Content: "   "},
		{RepoID: repo.ID, Kind: "fact", Title: "Title", Content: "Content", Path: "../outside.go"},
		{RepoID: repo.ID, Kind: "fact", Title: "Title", Content: "Content", Path: `C:\\outside.go`},
	}
	for i, req := range cases {
		if _, err := store.Save(context.Background(), req); !errors.Is(err, ErrInvalidEntry) {
			t.Errorf("case %d error = %v, want ErrInvalidEntry", i, err)
		}
	}
}
