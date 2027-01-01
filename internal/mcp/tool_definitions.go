package mcp

import "encoding/json"

// readOnly lets clients approve a tool without asking.
var readOnly = &ToolAnnotations{ReadOnlyHint: boolHint(true), OpenWorldHint: boolHint(false)}

// changesNotes marks tools that change or hide what others have saved.
var changesNotes = &ToolAnnotations{ReadOnlyHint: boolHint(false), DestructiveHint: boolHint(true), OpenWorldHint: boolHint(false)}

func toolDefinitions() []Tool {
	return []Tool{
		{
			Name:        "search_code",
			Description: "Find code and saved notes by words. Start here for \"where is X\" and \"how does X work\". Returns the best matching files, each with an excerpt and its line number, and notes that match. Files with every word in one place come first, then files with some of the words, marked partial. Forgives typing errors and finds words inside names, but does not know synonyms, so use words the code would use. For a known function or type name use find_symbol.",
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
			Description: "Look up a function, method, class, type or constant by name, in all repositories at once: its source, every call with the function it is in, what calls those functions, what it calls itself, its subtypes, other mentions, and code in other repositories that calls its HTTP endpoint. Use it to see what a change may break. If no symbol has this name, shows or lists similar ones. Matches names, not types: calls of another symbol with the same name are listed too.",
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
			Description: "See what a file contains and is connected to without reading it: its symbols with line numbers, the files it uses, the files that use it, with the functions called, files that often changed in the same commits, other repositories that call its HTTP endpoints or that it calls, and notes about it. Use to decide what to read, or what a change may affect.",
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
			Description: "Get to know what is indexed. Without arguments: all repositories. With repo_name: its languages, main directories, most connected files, entry points and the repositories it is connected to. With path as well: the contents of that directory.",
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
			Name:        "get_history",
			Description: "Find out when, why and by whom something changed, from git. Returns commits, newest first: for the repository, for one file (path) with the messages of the latest, or those that last changed certain lines (path with start_line and end_line).",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"path": {"type": "string", "description": "File path relative to the repository root"},
					"start_line": {"type": "integer", "description": "First line"},
					"end_line": {"type": "integer", "description": "Last line (default: start_line)"},
					"max_results": {"type": "integer", "description": "Commits to return", "default": 20}
				},
				"required": ["repo_name"]
			}`),
			Annotations: readOnly,
		},
		{
			Name:        "get_diff",
			Description: "Show what changed between two commits, branches or tags: a summary per file, then the patch. Files that do not fit are named; pass path to see one file or directory.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"base": {"type": "string", "description": "Older ref (default HEAD~1)"},
					"head": {"type": "string", "description": "Newer ref (default HEAD)"},
					"path": {"type": "string", "description": "Limit to a file or directory"}
				},
				"required": ["repo_name"]
			}`),
			Annotations: readOnly,
		},
		{
			Name:        "save_context",
			Description: "Save a note about a repository for other agents and later sessions: a decision, convention, gotcha or fact that the code does not show. Give path to have it appear with that file. With the id of an existing note, updates it instead: fields you leave out keep their value, and the note counts as checked against the file as it is now. Never save secrets or guesses.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"id": {"type": "integer", "description": "Note to update; leave out for a new one"},
					"kind": {"type": "string", "enum": ["decision", "convention", "gotcha", "fact"], "description": "Required for a new note"},
					"title": {"type": "string", "description": "Short title, at most 200 characters; required for a new note"},
					"content": {"type": "string", "description": "The note, at most 8192 bytes; required for a new note"},
					"path": {"type": "string", "description": "File or directory it is about"},
					"source": {"type": "string", "description": "Evidence: file:line, commit, or who confirmed it"}
				},
				"required": ["repo_name"]
			}`),
			Annotations: changesNotes,
		},
		{
			Name:        "archive_context",
			Description: "Retire a note that is wrong or out of date, so that it no longer appears in answers. To correct a note, use save_context with its id.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"id": {"type": "integer", "description": "Note id, shown with the note"}
				},
				"required": ["repo_name", "id"]
			}`),
			Annotations: changesNotes,
		},
	}
}
