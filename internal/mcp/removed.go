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
	"list_repositories":     "list_repositories was replaced by get_overview: call it without arguments",
	"get_repo_summary":      "get_repo_summary was replaced by get_overview: pass repo_name",
	"get_architecture":      "get_architecture was replaced by get_overview: pass repo_name",
	"list_hub_files":        "list_hub_files was replaced by get_overview: pass repo_name",
	"get_file_tree":         "get_file_tree was replaced by get_overview: pass repo_name and path",
	"get_related_files":     "get_related_files was replaced by get_file_outline, which lists the files on both sides",
	"trace_dependency":      "trace_dependency was replaced by get_file_outline, which lists direct links on both sides; call it again for the next step",
	"query_graph":           "query_graph was removed: get_file_outline lists the files linked to one file, get_overview the most connected files",
	"get_recent_commits":    "get_recent_commits was replaced by get_history: pass repo_name",
	"get_file_history":      "get_file_history was replaced by get_history: pass repo_name and path",
	"get_blame":             "get_blame was replaced by get_history: pass repo_name, path, start_line and end_line",
}
