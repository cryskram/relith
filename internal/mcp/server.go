package mcp

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"log/slog"

	"github.com/cryskram/relith/internal/cli"
	"github.com/cryskram/relith/internal/config"
	"github.com/cryskram/relith/internal/contextstore"
	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/reasoning"
	"github.com/cryskram/relith/internal/search"
)

type ToolHandler func(ctx context.Context, params map[string]any) CallToolResult

type ResourceHandler func(ctx context.Context, uri string) []ResourceContents

type Server struct {
	logger       *slog.Logger
	db           *sql.DB
	queries      *db.Queries
	searcher     *search.Searcher
	reasoner     *reasoning.Engine
	contextStore *contextstore.Store
	clientName   string
	reader       io.Reader
	writer       io.Writer
	tools        map[string]ToolHandler
	resources    map[string]ResourceHandler
	initialized  bool
}

func NewServer(database *sql.DB, log *slog.Logger, cfg config.Config) *Server {
	log.Info("mcp server config",
		"search_max_results", cfg.Search.MaxResults,
		"search_path_boosting", cfg.Search.PathBoosting,
		"indexer_concurrency", cfg.Indexer.Concurrency,
	)

	s := &Server{
		logger:       log,
		db:           database,
		queries:      db.New(database),
		searcher:     search.New(database, log, cfg.Search),
		contextStore: contextstore.New(database),
		reader:       os.Stdin,
		writer:       os.Stdout,
		tools:        make(map[string]ToolHandler),
		resources:    make(map[string]ResourceHandler),
	}
	s.reasoner = reasoning.New(database, log, s.searcher)

	s.registerTools()
	s.registerResources()
	return s
}

func (s *Server) registerTools() {
	s.tools["search_code"] = s.handleSearchCode
	s.tools["get_file_content"] = s.handleGetFileContent
	s.tools["list_repositories"] = s.handleListRepos
	s.tools["get_repo_summary"] = s.handleGetRepoSummary
	s.tools["save_context"] = s.handleSaveContext
	s.tools["search_context"] = s.handleSearchContext
	s.tools["archive_context"] = s.handleArchiveContext
	s.tools["find_symbol"] = s.handleFindSymbol
	s.tools["find_references"] = s.handleFindReferences
	s.tools["trace_context"] = s.handleTraceContext
	s.tools["get_context_bundle"] = s.handleGetContextBundle
	s.tools["get_file_outline"] = s.handleGetFileOutline
	s.tools["get_symbol_definition"] = s.handleGetSymbolDefinition
	s.tools["find_callees"] = s.handleFindCallees
	s.tools["find_callers"] = s.handleFindCallers
	s.tools["get_related_files"] = s.handleGetRelatedFiles
	s.tools["list_hub_files"] = s.handleListHubFiles
	s.tools["query_graph"] = s.handleQueryGraph
	s.tools["get_architecture"] = s.handleGetArchitecture
	s.tools["trace_dependency"] = s.handleTraceDependency
	s.tools["get_file_tree"] = s.handleGetFileTree
	s.tools["get_recent_commits"] = s.handleGetRecentCommits
	s.tools["get_file_history"] = s.handleGetFileHistory
	s.tools["get_blame"] = s.handleGetBlame
	s.tools["get_diff"] = s.handleGetDiff
}

func (s *Server) registerResources() {
	s.resources["repo://"] = s.handleResourceRepo
}

func (s *Server) Run(ctx context.Context) error {
	s.logger.Info("MCP server starting (stdio)")
	scanner := bufio.NewScanner(s.reader)
	scanner.Buffer(make([]byte, 0, 1024*1024), 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}

		var req JSONRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			s.logger.Error("parse error", "err", err, "raw", line)
			continue
		}

		s.dispatch(ctx, req)
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("stdin: %w", err)
	}
	return nil
}

func (s *Server) dispatch(ctx context.Context, req JSONRPCRequest) {
	switch req.Method {
	case "initialize":
		s.handleInitialize(ctx, req)
	case "notifications/initialized":
		s.initialized = true
	case "notifications/cancelled":
	case "tools/list":
		s.handleToolsList(ctx, req)
	case "tools/call":
		s.handleToolsCall(ctx, req)
	case "resources/list":
		s.handleResourcesList(ctx, req)
	case "resources/read":
		s.handleResourcesRead(ctx, req)
	case "ping":
		s.writeJSON(req.ID, JSONRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
	default:
		if req.ID != nil {
			s.writeJSON(req.ID, JSONRPCResponse{
				JSONRPC: "2.0", ID: req.ID,
				Error: &JSONRPCError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
			})
		}
	}
}

func (s *Server) handleInitialize(ctx context.Context, req JSONRPCRequest) {
	var initReq InitializeRequest
	if err := json.Unmarshal(req.Params, &initReq); err != nil {
		s.writeJSON(req.ID, JSONRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &JSONRPCError{Code: -32602, Message: "invalid initialize params"},
		})
		return
	}

	s.clientName = initReq.ClientInfo.Name
	s.logger.Info("client initialized", "client", initReq.ClientInfo.Name, "version", initReq.ClientInfo.Version)

	s.writeJSON(req.ID, JSONRPCResponse{
		JSONRPC: "2.0", ID: req.ID,
		Result: InitializeResult{
			ProtocolVersion: ProtocolVersion,
			Capabilities: ServerCapabilities{
				Tools:     &ToolCapabilities{ListChanged: false},
				Resources: &ResourceCapabilities{Subscribe: false, ListChanged: false},
			},
			ServerInfo: Implementation{
				Name:    "relith",
				Version: cli.Version,
			},
		},
	})
}

func (s *Server) handleToolsList(ctx context.Context, req JSONRPCRequest) {
	tools := []Tool{
		{
			Name:        "search_code",
			Description: "Full-text search across indexed repositories. Returns matching code snippets with file paths, canonical repo names, and relevance scores. repo_name accepts an exact name or an unambiguous case-insensitive match; use list_repositories to discover names. Plain-language terms are prefix-expanded and ANDed by default, so use a few discriminative keywords; write FTS5 boolean operators in uppercase (AND, OR, NOT, NEAR), or prefix a raw FTS5 expression with fts:.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"query": {"type": "string", "description": "Search with a few keywords (terms are prefix-expanded and ANDed by default); use uppercase FTS5 boolean operators or prefix raw FTS5 syntax with fts:"},
					"repo_name": {"type": "string", "description": "Optional: filter by exact repository name or unambiguous case-insensitive match"},
					"language": {"type": "string", "description": "Optional: filter by programming language (e.g. Go, Python, JavaScript)"},
					"max_results": {"type": "integer", "description": "Maximum results to return (default 20)", "default": 20}
				},
				"required": ["query"]
			}`),
		},
		{
			Name:        "get_file_content",
			Description: "Retrieve the full content of a file from an indexed repository by repo name and file path.",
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
			Description: "Persist a curated, repo-scoped decision, convention, gotcha, or fact so other Relith clients can retrieve it. Include provenance when known; never save secrets or unverified assumptions.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository this note belongs to"},
					"kind": {"type": "string", "enum": ["decision", "convention", "gotcha", "fact"]},
					"title": {"type": "string", "description": "Short, searchable title (maximum 200 characters)"},
					"content": {"type": "string", "description": "The durable note (maximum 8192 bytes)"},
					"path": {"type": "string", "description": "Optional repository-relative file or directory path"},
					"source": {"type": "string", "description": "Optional evidence such as a file:line range, commit, or user confirmation"}
				},
				"required": ["repo_name", "kind", "title", "content"]
			}`),
			Annotations: &ToolAnnotations{
				ReadOnlyHint: boolHint(false), DestructiveHint: boolHint(false),
				IdempotentHint: boolHint(false), OpenWorldHint: boolHint(false),
			},
		},
		{
			Name:        "search_context",
			Description: "Search active, explicitly saved context notes for one repository. Results include author, source, path, and timestamps; search is lexical, not semantic.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository to search"},
					"query": {"type": "string", "description": "A few keywords (terms are ANDed by default), uppercase FTS5 boolean operators, or raw FTS5 syntax prefixed with fts:"},
					"max_results": {"type": "integer", "default": 5, "description": "Maximum notes to return (maximum 20)"}
				},
				"required": ["repo_name", "query"]
			}`),
			Annotations: &ToolAnnotations{
				ReadOnlyHint: boolHint(true), DestructiveHint: boolHint(false),
				IdempotentHint: boolHint(true), OpenWorldHint: boolHint(false),
			},
		},
		{
			Name:        "archive_context",
			Description: "Soft-archive a saved context note by ID within a repository. Archived notes are retained but omitted from search.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository containing the note"},
					"id": {"type": "integer", "description": "Context entry ID returned by save_context or search_context"}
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
					"name": {"type": "string", "description": "Symbol name prefix to search for (case-sensitive)"},
					"kind": {"type": "string", "description": "Optional: filter by symbol kind (function, class, struct, method, interface, trait, enum, type, impl)"},
					"repo_name": {"type": "string", "description": "Optional: filter by repository name"}
				},
				"required": ["name"]
			}`),
		},
		{
			Name:        "find_references",
			Description: "Find all references to a function or symbol name across all indexed repositories. Shows every call site with file, line, and surrounding context. (heuristic, name co-occurrence)",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"name": {"type": "string", "description": "Symbol name prefix to search for references (case-sensitive)"},
					"repo_name": {"type": "string", "description": "Optional: filter by repository name"}
				},
				"required": ["name"]
			}`),
		},
		{
			Name:        "trace_context",
			Description: "Trace what leads to a behavior by combining full-text search, AST symbol matches, references, and graph-linked files into one reasoning bundle. repo_name accepts an exact or unambiguous case-insensitive match; use a few search keywords (terms are ANDed by default) and uppercase FTS5 boolean operators. Returns at most max_results related files and twice that many graph edges.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"query": {"type": "string", "description": "Behavior, symbol, or concise keyword phrase; plain terms are ANDed, and FTS5 boolean operators must be uppercase"},
					"repo_name": {"type": "string", "description": "Optional repository filter"},
					"max_results": {"type": "integer", "description": "Maximum files to return (default 8)", "default": 8}
				},
				"required": ["query"]
			}`),
		},
		{
			Name:        "get_context_bundle",
			Description: "Return one compact, bounded context pack for a repository query: FTS-ranked excerpts merged with symbols, references, and a small graph neighborhood. Supply up to 3 short focus_queries for distinct facets in the same call; terms within each query are ANDed. Prefer this over repeated search_code/get_file_content calls. Each result separates the canonical repo_name from the repo-relative path; pass them separately to get_file_content when full source is essential.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"query": {"type": "string", "description": "Behavior or a few discriminative search terms"},
					"repo_name": {"type": "string", "description": "Optional exact or unambiguous case-insensitive repository name"},
					"focus_queries": {"type": "array", "items": {"type": "string"}, "maxItems": 3, "description": "Optional short subqueries for distinct facets; terms within each are ANDed"},
					"max_files": {"type": "integer", "description": "Maximum files/excerpts to include (default 3, maximum 5)", "default": 3}
				},
				"required": ["query"]
			}`),
			Annotations: &ToolAnnotations{
				ReadOnlyHint: boolHint(true), DestructiveHint: boolHint(false),
				IdempotentHint: boolHint(true), OpenWorldHint: boolHint(false),
			},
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
			Description: "Find exact call sites for a symbol name across repositories or within one repository. (heuristic, name co-occurrence)",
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
			Description: "Get a high-level architecture overview: language breakdown, packages/directories, entry points (most outgoing edges), and hotspots (most total connections).",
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
					"max_results": {"type": "integer", "description": "Maximum results per level (default 20)", "default": 20}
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
			Description: "Get the git diff between two refs (commits, branches, or tags) in a repository. Returns a stat summary plus the full patch.",
			InputSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"repo_name": {"type": "string", "description": "Repository name"},
					"base": {"type": "string", "description": "Base ref (default HEAD~1)"},
					"head": {"type": "string", "description": "Head ref (default HEAD)"},
					"max_stat": {"type": "integer", "description": "Max width for the stat summary (default 120)", "default": 120}
				},
				"required": ["repo_name"]
			}`),
		},
	}

	s.writeJSON(req.ID, JSONRPCResponse{
		JSONRPC: "2.0", ID: req.ID,
		Result: ListToolsResult{Tools: tools},
	})
}

func (s *Server) handleToolsCall(ctx context.Context, req JSONRPCRequest) {
	var callReq struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &callReq); err != nil {
		s.writeJSON(req.ID, JSONRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &JSONRPCError{Code: -32602, Message: "invalid tool call params"},
		})
		return
	}

	handler, ok := s.tools[callReq.Name]
	if !ok {
		s.writeJSON(req.ID, JSONRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &JSONRPCError{Code: -32601, Message: fmt.Sprintf("unknown tool: %s", callReq.Name)},
		})
		return
	}

	result := handler(ctx, callReq.Arguments)
	s.writeJSON(req.ID, JSONRPCResponse{
		JSONRPC: "2.0", ID: req.ID,
		Result: result,
	})
}

func (s *Server) handleResourcesList(ctx context.Context, req JSONRPCRequest) {
	repos, err := s.queries.ListRepos(ctx)
	if err != nil {
		s.writeJSON(req.ID, JSONRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &JSONRPCError{Code: -32603, Message: fmt.Sprintf("list repos: %v", err)},
		})
		return
	}

	resources := make([]Resource, 0, len(repos)+1)
	resources = append(resources, Resource{
		URI:         "relith://repos",
		Name:        "All Repositories",
		Description: "List of all indexed repositories",
		MimeType:    "application/json",
	})
	for _, r := range repos {
		resources = append(resources, Resource{
			URI:         fmt.Sprintf("relith://repos/%d", r.ID),
			Name:        r.Name,
			Description: fmt.Sprintf("Repository: %s (%s)", r.Name, r.Path),
			MimeType:    "application/json",
		})
	}

	s.writeJSON(req.ID, JSONRPCResponse{
		JSONRPC: "2.0", ID: req.ID,
		Result: ListResourcesResult{Resources: resources},
	})
}

func (s *Server) handleResourcesRead(ctx context.Context, req JSONRPCRequest) {
	var readReq ReadResourceRequest
	if err := json.Unmarshal(req.Params, &readReq); err != nil {
		s.writeJSON(req.ID, JSONRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &JSONRPCError{Code: -32602, Message: "invalid resource read params"},
		})
		return
	}

	for prefix, handler := range s.resources {
		if len(readReq.URI) >= len(prefix) && readReq.URI[:len(prefix)] == prefix {
			contents := handler(ctx, readReq.URI)
			s.writeJSON(req.ID, JSONRPCResponse{
				JSONRPC: "2.0", ID: req.ID,
				Result: ReadResourceResult{Contents: contents},
			})
			return
		}
	}

	s.writeJSON(req.ID, JSONRPCResponse{
		JSONRPC: "2.0", ID: req.ID,
		Error: &JSONRPCError{Code: -32601, Message: fmt.Sprintf("unknown resource: %s", readReq.URI)},
	})
}

func (s *Server) writeJSON(id json.RawMessage, resp JSONRPCResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		s.logger.Error("failed to marshal response", "err", err)
		return
	}
	data = append(data, '\n')
	if _, err := s.writer.Write(data); err != nil {
		s.logger.Error("failed to write response", "err", err)
	}
}

const noReposHelp = "No repositories tracked. Add one with:\n  relith repo add <path>\n  relith index"

func (s *Server) hasRepos(ctx context.Context) (bool, error) {
	repos, err := s.queries.ListRepos(ctx)
	if err != nil {
		return false, err
	}
	return len(repos) > 0, nil
}

func (s *Server) textContent(text string) CallToolResult {
	return CallToolResult{
		Content: []ToolContent{{Type: "text", Text: text}},
		IsError: false,
	}
}

func (s *Server) errorContent(text string) CallToolResult {
	return CallToolResult{
		Content: []ToolContent{{Type: "text", Text: text}},
		IsError: true,
	}
}

func strParam(params map[string]any, key string) string {
	v, _ := params[key].(string)
	return v
}

func intParam(params map[string]any, key string, defaultVal int) int {
	v, ok := params[key].(float64)
	if !ok {
		return defaultVal
	}
	return int(v)
}
