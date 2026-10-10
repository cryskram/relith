package mcp

import (
	"strings"
	"testing"

	"github.com/cryskram/relith/internal/testutil"
)

func TestContextEntriesAreSharedAcrossMCPClients(t *testing.T) {
	fixture := testutil.NewDB(t)
	fixture.CreateRepo("/tmp/shared-context", "shared-context")

	firstClient := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"pi-agent-a","version":"test"}}}
` +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"save_context","arguments":{"repo_name":"shared-context","kind":"decision","title":"Deploy retries","content":"Use bounded retries and pause before retrying transient deploy failures.","path":"internal/deploy/retry.go","source":"internal/deploy/retry.go:42"}}}` + "\n"
	firstResponses := runServer(t, fixture, firstClient)
	saveResult := byID(t, firstResponses, "2")
	if saveResult.Error != nil {
		t.Fatalf("save_context protocol error: %+v", saveResult.Error)
	}
	saved := saveResult.Result.(map[string]any)
	if isErr, _ := saved["isError"].(bool); isErr {
		t.Fatalf("save_context returned an error: %s", resultText(t, saved))
	}
	if !strings.Contains(resultText(t, saved), `"author": "pi-agent-a"`) {
		t.Fatalf("saved entry did not record MCP client provenance: %s", resultText(t, saved))
	}

	secondClient := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"pi-agent-b","version":"test"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_context","arguments":{"repo_name":"shared-context","query":"deploy pause"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"archive_context","arguments":{"repo_name":"shared-context","id":1}}}` + "\n" +
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_context","arguments":{"repo_name":"shared-context","query":"deploy pause"}}}` + "\n"
	secondResponses := runServer(t, fixture, secondClient)
	searchResult := byID(t, secondResponses, "2")
	if searchResult.Error != nil {
		t.Fatalf("search_context protocol error: %+v", searchResult.Error)
	}
	searchBody := resultText(t, searchResult.Result.(map[string]any))
	for _, expected := range []string{"Deploy retries", "pi-agent-a", "internal/deploy/retry.go:42"} {
		if !strings.Contains(searchBody, expected) {
			t.Errorf("search_context result missing %q: %s", expected, searchBody)
		}
	}

	archiveResult := byID(t, secondResponses, "3")
	if archiveResult.Error != nil {
		t.Fatalf("archive_context protocol error: %+v", archiveResult.Error)
	}
	if isErr, _ := archiveResult.Result.(map[string]any)["isError"].(bool); isErr {
		t.Fatalf("archive_context returned an error: %s", resultText(t, archiveResult.Result.(map[string]any)))
	}
	archivedSearch := resultText(t, byID(t, secondResponses, "4").Result.(map[string]any))
	if archivedSearch != "[]" {
		t.Errorf("archived entry is still visible to search: %s", archivedSearch)
	}

}
