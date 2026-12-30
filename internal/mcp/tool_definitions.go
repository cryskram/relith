package mcp

import "encoding/json"

// readOnly lets clients approve a tool without asking.
var readOnly = &ToolAnnotations{ReadOnlyHint: boolHint(true), OpenWorldHint: boolHint(false)}

func toolDefinitions() []Tool {
	return []Tool{
		{
			Name:        "search_code",
			Description: "Find code and saved notes by words. Start here for \"where is X\" and \"how does X work\". Returns the best matching files, each with an excerpt and its line number, and notes that match. Files with every word in one place come first, then files with some of the words, marked partial. Matches words and word beginnings, not meaning, so use words the code would use. For a known function or type name use find_symbol.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"query": {"type": "string", "description": "Keywords or a question. Uppercase AND, OR, NOT, NEAR and \"quoted phrases\" work; fts: passes raw FTS5"},
					"repo_name": {"type": "string", "description": "Limit to one repository"},
					"language": {"type": "string", "description": "Limit to a language, e.g. Go"},
					"path": {"type": "string", "description": "Limit to paths starting with this, e.g. internal/api/"},
					"max_results": {"type": "integer", "description": "Files to return", "default": 5}
				},
				"required": ["query"]
			}`),
			Annotations: readOnly,
		},
		{
			Name:        "get_file_content",
			Description: "Read a file from an indexed repository. Pass start_line and end_line to read only the part you need, for example around a line reported by search_code or find_symbol. Returns at most 2000 lines per call.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path relative to repository root"},
					"start_line": {"type": "integer", "description": "First line to return (default 1)", "default": 1},
					"end_line": {"type": "integer", "description": "Last line to return (default: end of file)"}
				},
				"required": ["repo_name", "path"]
			}`),
		},
		{
			Name:        "list_repositories",
			Description: "List all tracked repositories with their status, file count, and last indexed time.",
			InputSchema: json.RawMessage(`{"type": "object", "properties": {}}`),
		},
		{
			Name:        "get_repo_summary",
			Description: "Get a summary of a repository including language breakdown, file count, chunk count, and indexing status.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"}
				},
				"required": ["repo_name"]
			}`),
		},
		{
			Name:        "save_context",
			Description: "Persist a curated, repo-scoped decision, convention, gotcha, or fact so other Relith clients can retrieve it. Include provenance when known; never save secrets or unverified assumptions. With the id of an existing note, updates it instead: fields you leave out keep their value, and the note counts as checked against the current file, which clears its stale mark.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository this note belongs to"},
					"id": {"type": "integer", "description": "Note to update; leave out to save a new one"},
					"kind": {"type": "string", "enum": ["decision", "convention", "gotcha", "fact"], "description": "Required for a new note"},
					"title": {"type": "string", "description": "Short, searchable title (maximum 200 characters); required for a new note"},
					"content": {"type": "string", "description": "The durable note (maximum 8192 bytes); required for a new note"},
					"path": {"type": "string", "description": "Optional repository-relative file or directory path"},
					"source": {"type": "string", "description": "Optional evidence such as a file:line range, commit, or user confirmation"}
				},
				"required": ["repo_name"]
			}`),
			Annotations: &ToolAnnotations{
				ReadOnlyHint: boolHint(false), DestructiveHint: boolHint(true),
				IdempotentHint: boolHint(false), OpenWorldHint: boolHint(false),
			},
		},
		{
			Name:        "archive_context",
			Description: "Soft-archive a saved context note by ID within a repository. Archived notes are retained but omitted from search.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository containing the note"},
					"id": {"type": "integer", "description": "Context entry ID shown with the note"}
				},
				"required": ["repo_name", "id"]
			}`),
			Annotations: &ToolAnnotations{
				ReadOnlyHint: boolHint(false), DestructiveHint: boolHint(true),
				IdempotentHint: boolHint(false), OpenWorldHint: boolHint(false),
			},
		},
		{
			Name:        "find_symbol",
			Description: "Search for symbols (functions, classes, structs, methods, interfaces) across indexed repositories by name prefix.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"name": {"type": "string", "description": "Symbol name or prefix (case-insensitive); exact matches come first"},
					"kind": {"type": "string", "description": "Optional: filter by symbol kind (function, class, struct, method, interface, trait, enum, type, impl)"},
					"repo_name": {"type": "string", "description": "Optional: filter by repository name"},
					"max_results": {"type": "integer", "description": "Maximum symbols to return (default 50)", "default": 50}
				},
				"required": ["name"]
			}`),
		},
		{
			Name:        "find_references",
			Description: "Find all references to a function or symbol name across all indexed repositories. Shows call sites with file, line, and the calling code. Matches by name, not by type.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"name": {"type": "string", "description": "Symbol name or prefix (case-insensitive); exact matches come first"},
					"repo_name": {"type": "string", "description": "Optional: filter by repository name"},
					"max_results": {"type": "integer", "description": "Maximum references to return (default 50)", "default": 50}
				},
				"required": ["name"]
			}`),
		},
		{
			Name:        "get_file_outline",
			Description: "Get a compact outline of a file: metadata, symbols, chunks, and nearby references.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path relative to repository root"}
				},
				"required": ["repo_name", "path"]
			}`),
		},
		{
			Name:        "get_symbol_definition",
			Description: "Find the exact definition of a symbol and return its repo, file, kind, and snippet.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"name": {"type": "string", "description": "Exact symbol name"},
					"repo_name": {"type": "string", "description": "Optional repository filter"},
					"kind": {"type": "string", "description": "Optional symbol kind filter"},
					"max_results": {"type": "integer", "description": "Maximum definitions to return (default 10)", "default": 10}
				},
				"required": ["name"]
			}`),
		},
		{
			Name:        "find_callees",
			Description: "Find likely callees used inside the definition file for a symbol, useful for following execution flow.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"name": {"type": "string", "description": "Exact symbol name"},
					"repo_name": {"type": "string", "description": "Optional repository filter"},
					"max_results": {"type": "integer", "description": "Maximum callees to return (default 15)", "default": 15}
				},
				"required": ["name"]
			}`),
		},
		{
			Name:        "find_callers",
			Description: "Find exact call sites for a symbol name across repositories or within one repository. Matches by name, not by type.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"name": {"type": "string", "description": "Exact symbol name"},
					"repo_name": {"type": "string", "description": "Optional repository filter"},
					"max_results": {"type": "integer", "description": "Maximum callers to return (default 20)", "default": 20}
				},
				"required": ["name"]
			}`),
		},
		{
			Name:        "get_related_files",
			Description: "Show the graph-neighbor files for a given repo/path, useful for following a feature across the codebase.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path relative to repository root"},
					"max_results": {"type": "integer", "description": "Maximum related files to return (default 12)", "default": 12}
				},
				"required": ["repo_name", "path"]
			}`),
		},
		{
			Name:        "list_hub_files",
			Description: "List the most connected files in a repository. Great for finding architecture hubs and hot spots.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Optional repository filter"},
					"max_results": {"type": "integer", "description": "Maximum files to return (default 15)", "default": 15}
				}
			}`),
		},
		{
			Name:        "query_graph",
			Description: "Query the knowledge graph: neighbors of a file, hotspots, or dependency paths between files. Modes: 'neighbors' (files connected to a file), 'hotspots' (most connected files), 'path' (dependency chain between two files).",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"mode": {"type": "string", "enum": ["neighbors", "hotspots", "path"], "description": "Query mode"},
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path for neighbors/path mode"},
					"target_path": {"type": "string", "description": "Target file path for path mode"},
					"max_results": {"type": "integer", "description": "Maximum results (default 20)", "default": 20}
				},
				"required": ["mode", "repo_name"]
			}`),
		},
		{
			Name:        "get_architecture",
			Description: "Get a high-level architecture overview: language breakdown, packages/directories, most connected files, and entry points (files that import others but are imported by none).",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"max_results": {"type": "integer", "description": "Maximum results per section (default 10)", "default": 10}
				},
				"required": ["repo_name"]
			}`),
		},
		{
			Name:        "trace_dependency",
			Description: "Trace import/reference dependencies for a file: shows what it imports (outbound) and what imports it (inbound). Optionally follow recursively.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path to trace"},
					"direction": {"type": "string", "enum": ["outbound", "inbound", "both"], "description": "Direction to trace (default: both)", "default": "both"},
					"depth": {"type": "integer", "description": "Recursion depth (0 = no recursion, default 1)", "default": 1},
					"max_results": {"type": "integer", "description": "Maximum results per file (default 20)", "default": 20}
				},
				"required": ["repo_name", "path"]
			}`),
		},
		{
			Name:        "get_file_tree",
			Description: "Browse the directory tree of a repository. Shows immediate children (directories and files) at the given path.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "Optional directory path (defaults to root)"}
				},
				"required": ["repo_name"]
			}`),
		},
		{
			Name:        "get_recent_commits",
			Description: "Get recent git commits from a repository. Returns hash, date, author, email, and subject for each commit.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"max": {"type": "integer", "description": "Maximum commits to return (default 20)", "default": 20}
				},
				"required": ["repo_name"]
			}`),
		},
		{
			Name:        "get_file_history",
			Description: "Get git commit history for a specific file, following renames. Returns hash, date, author, and subject for each commit touching the file.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path relative to repository root"},
					"max": {"type": "integer", "description": "Maximum commits to return (default 20)", "default": 20}
				},
				"required": ["repo_name", "path"]
			}`),
		},
		{
			Name:        "get_blame",
			Description: "Get git blame (per-line authorship) for a file or a line range. Shows which commit and author last touched each line.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path relative to repository root"},
					"start_line": {"type": "integer", "description": "Optional start line for a range"},
					"end_line": {"type": "integer", "description": "Optional end line for a range"}
				},
				"required": ["repo_name", "path"]
			}`),
		},
		{
			Name:        "get_diff",
			Description: "Get the git diff between two refs (commits, branches, or tags) in a repository. Returns a stat summary plus the patch, cut at 50000 characters; pass path to see one file or directory.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"base": {"type": "string", "description": "Base ref (default HEAD~1)"},
					"head": {"type": "string", "description": "Head ref (default HEAD)"},
					"path": {"type": "string", "description": "Optional: limit the diff to a file or directory"},
					"max_stat": {"type": "integer", "description": "Max width for the stat summary (default 120)", "default": 120}
				},
				"required": ["repo_name"]
			}`),
		},
	}
}
