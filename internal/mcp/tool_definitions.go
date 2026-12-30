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
			Name:        "find_symbol",
			Description: "Look up a function, method, class, type or constant by name, in all repositories at once: its source, every call with the function it is in, and other mentions, such as a function passed as a value. Use it to see who uses something before you change it. Also lists calls to names from libraries. If no symbol has this name, lists those that start with it. Matches names, not types: calls of another symbol with the same name are listed too.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"name": {"type": "string", "description": "Symbol name, or the start of one"},
					"repo_name": {"type": "string", "description": "Limit to one repository"},
					"kind": {"type": "string", "description": "Limit definitions to a kind: function, method, class, struct, interface, trait, enum, type, constant or variable"},
					"max_results": {"type": "integer", "description": "Calls to list", "default": 20}
				},
				"required": ["name"]
			}`),
			Annotations: readOnly,
		},
		{
			Name:        "get_file_content",
			Description: "Read a file of any indexed repository, or only the lines you need. Search results and symbols give line numbers to start from. Returns at most 2000 lines.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path relative to the repository root"},
					"start_line": {"type": "integer", "description": "First line"},
					"end_line": {"type": "integer", "description": "Last line"}
				},
				"required": ["repo_name", "path"]
			}`),
			Annotations: readOnly,
		},
		{
			Name:        "get_file_outline",
			Description: "See what a file contains and what it is connected to, without reading it: its symbols with line numbers, the files it uses, the files that use it, with the functions called, and notes about it. Use to decide which lines to read, or what a change to the file may affect.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path relative to the repository root"},
					"max_results": {"type": "integer", "description": "Linked files to list per direction", "default": 20}
				},
				"required": ["repo_name", "path"]
			}`),
			Annotations: readOnly,
		},
		{
			Name:        "get_overview",
			Description: "Get to know what is indexed. Without arguments: all repositories. With repo_name: its languages, main directories, most connected files and entry points. With path as well: the contents of that directory.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "Directory to list; . is the root"}
				}
			}`),
			Annotations: readOnly,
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
