package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cryskram/relith/internal/reasoning"
	"github.com/cryskram/relith/internal/search"
	"github.com/cryskram/relith/internal/testutil"
)

func TestGetContextBundleReturnsBoundedEvidence(t *testing.T) {
	fdb := testutil.NewDB(t)
	repo := fdb.CreateRepo("/tmp/context-bundle", "bundle-repo")
	for i := 0; i < 6; i++ {
		doc := fdb.CreateDocument(repo.ID, fmt.Sprintf("file-%d.go", i), "Go")
		fdb.CreateChunk(doc.ID, 0, fmt.Sprintf("package sample\nfunc sharedBundleMarker%d() {}", i))
	}

	requests := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_context_bundle","arguments":{"query":"sharedBundleMarker","repo_name":"BUNDLE-REPO","max_files":2}}}
`
	responses := runServer(t, fdb, requests)
	resp := byID(t, responses, "1")
	if resp.Error != nil {
		t.Fatalf("get_context_bundle error: %+v", resp.Error)
	}
	result, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("expected object result, got %T", resp.Result)
	}
	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("get_context_bundle returned isError: %+v", result)
	}

	text := resultText(t, result)
	if !strings.Contains(text, "Context bundle") || !strings.Contains(text, "Repo: bundle-repo") || !strings.Contains(text, "sharedBundleMarker") {
		t.Fatalf("bundle is missing repository/source evidence: %s", text)
	}
	if got := strings.Count(text, "Path: file-"); got > 2 {
		t.Errorf("bundle returned %d file excerpts with max_files=2", got)
	}
}

func TestFormatContextBundlePrefersAndDeduplicatesFtsHits(t *testing.T) {
	bundle := reasoning.TraceBundle{
		Query:    "auth policy",
		RepoName: "relith",
		SearchHits: []search.Result{{
			Path: "internal/auth.go", RepoName: "relith", Language: "Go", Score: 8,
			Content: "FTS evidence snippet with the auth policy definition and permission check.",
		}},
		RelatedFiles: []reasoning.FileHit{
			{Path: "internal/graph.go", RepoName: "relith", Language: "Go", Reason: "graph neighbor", Snippet: "Graph excerpt."},
			{Path: "internal/auth.go", RepoName: "relith", Language: "Go", Reason: "symbol match", Snippet: "Short duplicate."},
		},
	}

	text := formatContextBundle(bundle, 2)
	authAt := strings.Index(text, "Path: internal/auth.go")
	graphAt := strings.Index(text, "Path: internal/graph.go")
	if authAt < 0 || graphAt < 0 || authAt > graphAt {
		t.Fatalf("bundle should rank the direct FTS hit before graph neighbors: %s", text)
	}
	if got := strings.Count(text, "Path: internal/auth.go"); got != 1 {
		t.Fatalf("direct FTS file repeated %d times, want one entry", got)
	}
	if !strings.Contains(text, "FTS evidence snippet") {
		t.Fatalf("bundle lost the direct FTS excerpt: %s", text)
	}
}

func TestGetContextBundleMergesFocusQueriesInOneCall(t *testing.T) {
	fdb := testutil.NewDB(t)
	repo := fdb.CreateRepo("/tmp/context-bundle-focus", "bundle-focus")
	files := []struct{ path, content string }{
		{"save.go", "func handleSaveContext() { clientName Author }"},
		{"path.go", "func cleanRelativePath() { reject traversal }"},
		{"search.go", "func handleSearchContext() { Store Search active }"},
	}
	for _, file := range files {
		doc := fdb.CreateDocument(repo.ID, file.path, "Go")
		fdb.CreateChunk(doc.ID, 0, file.content)
	}

	args, err := json.Marshal(map[string]any{
		"query":     "unlikelyBundlePrimaryQueryMarker",
		"repo_name": repo.Name,
		"focus_queries": []string{
			"handleSaveContext clientName Author",
			"cleanRelativePath traversal",
			"handleSearchContext Store Search active",
		},
		"max_files": 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "get_context_bundle", "arguments": json.RawMessage(args)},
	})
	if err != nil {
		t.Fatal(err)
	}
	responses := runServer(t, fdb, string(request)+"\n")
	resp := byID(t, responses, "1")
	if resp.Error != nil {
		t.Fatalf("get_context_bundle error: %+v", resp.Error)
	}
	result, ok := resp.Result.(map[string]any)
	if !ok || result["isError"] == true {
		t.Fatalf("get_context_bundle returned error: %+v", resp.Result)
	}
	text := resultText(t, result)
	for _, path := range []string{"save.go", "path.go", "search.go"} {
		if !strings.Contains(text, path) {
			t.Errorf("bundle missing focus-query file %s: %s", path, text)
		}
	}
}

func TestGetContextBundleRejectsTooManyFocusQueries(t *testing.T) {
	fdb := testutil.NewDB(t)
	requests := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_context_bundle","arguments":{"query":"test","focus_queries":["a","b","c","d"]}}}` + "\n"
	responses := runServer(t, fdb, requests)
	result := byID(t, responses, "1").Result.(map[string]any)
	if isError, _ := result["isError"].(bool); !isError {
		t.Fatalf("expected too many focus queries to be rejected: %+v", result)
	}
}

func TestGetContextBundleRequiresQuery(t *testing.T) {
	fdb := testutil.NewDB(t)
	responses := runServer(t, fdb, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_context_bundle","arguments":{}}}`+"\n")
	resp := byID(t, responses, "1")
	if resp.Error != nil {
		t.Fatalf("unexpected protocol error: %+v", resp.Error)
	}
	result, ok := resp.Result.(map[string]any)
	if !ok || result["isError"] != true {
		t.Fatalf("missing query should return an MCP tool error, got %+v", resp.Result)
	}
}
