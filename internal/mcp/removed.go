package mcp

// removedTools says what to call instead of tools that older versions had.
// shortcut: kept for prompts and settings that still name them, remove one
// minor release after v0.8.
var removedTools = map[string]string{
	"get_context_bundle":    "get_context_bundle was replaced by search_code: put all words into query",
	"trace_context":         "trace_context was replaced by search_code: put all words into query",
	"search_context":        "search_context was replaced by search_code, which also finds notes",
	"get_symbol_definition": "get_symbol_definition was replaced by find_symbol, which shows the source and the calls",
	"find_references":       "find_references was replaced by find_symbol, which shows the source and the calls",
	"find_callers":          "find_callers was replaced by find_symbol, which shows the source and the calls",
	"find_callees":          "find_callees was removed: find_symbol shows the source of a function with the calls in it",
}
