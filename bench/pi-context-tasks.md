# Pi Context Comparison Tasks

Run each prompt verbatim in both conditions. Do not edit the repository between paired runs. These questions have code-backed answers so the comparison can grade correctness, not just verbosity.

## Task 1 — Watcher update path

> Trace what happens when a source file changes after the Relith daemon is running. Explain the route from filesystem event to database update, how unchanged files are handled, and how same-size edits within one second are detected. Cite the relevant files/functions. Use only this working tree; do not access the internet or edit files.

Reference checklist:
- `internal/watcher/watcher.go`: event handling, debounce, then `IndexFile`/`DeleteFile`.
- `internal/indexer/indexer.go`: `IndexFile` uses `prepareChangedFileWork` to read/hash the event path even when metadata is unchanged, refreshes document/chunk/symbol/reference rows, then refreshes file graph edges.
- Watcher events force a content read/hash even if size and mtime are unchanged; full re-index uses a size + nanosecond-mtime fast path, then hashes content when metadata differs. Same-size edits within one second are caught when filesystem mtime precision changes; an exact size+mtime match on a full re-index is still a fast-path limitation.
- A `.gitignore` change reloads root/nested rules and triggers a full re-index; watcher filtering and initial walking use the same matcher.
- Do not claim all graph edges are compiler-resolved.

## Task 2 — Shared notes and provenance

> Explain how one MCP client saves a project note and another MCP client retrieves it. Include repository scope, allowed note kinds, recorded provenance, search behavior, and what archiving does. Cite the relevant files. Use only this working tree; do not access the internet or edit files.

Reference checklist:
- `internal/mcp/server.go` obtains the MCP client name during `initialize` and registers the context tools.
- `internal/mcp/tools.go` resolves `repo_name` and dispatches save/search/archive.
- `internal/contextstore/store.go` validates and persists scoped entries, returns author/path/source/timestamps, uses lexical FTS5 search, and excludes archived entries.
- `sql/migrations/00007_context_entries.sql` defines the entry and FTS tables/triggers.
- Notes are explicit, repo-scoped data, not inferred conversation history or semantic memory.

## Task 3 — Repository deletion and FTS cleanup

> Trace repository deletion through both the REST API and CLI. Explain how indexed chunks and saved context notes are removed without leaving stale full-text entries. Cite the relevant files/functions. Use only this working tree; do not access the internet or edit files.

Reference checklist:
- `internal/api/handlers.go` delegates deletion to `indexer.DeleteRepoWithData`.
- `internal/cli/repo_remove.go` uses the same cleanup path.
- `internal/indexer/cleanup.go` explicitly deletes chunk and context rows before parent records/repository, in one transaction.
- `chunks_fts` is external-content FTS5 and uses its `'delete'` trigger command; `context_entries_fts` is self-contained and uses a normal row delete. The current SQLite driver also fires triggers on cascades, verified by `TestForeignKeyCascadeKeepsBothFTSIndexesClean`; distinguish that engine behavior from the explicit production cleanup path.

## Scoring (per task)

Give each criterion 0, 1, or 2 points:

1. **Correctness:** 0 = materially wrong; 1 = mostly right with an important omission; 2 = accurate, including limits.
2. **Grounding:** 0 = no usable code references; 1 = relevant paths but weak function/line specificity; 2 = verifiable file/function or line citations.
3. **Completeness:** 0 = misses the question; 1 = answers most parts; 2 = covers each requested part concisely.

Maximum: 18 points across three tasks. Record the score before looking at the condition label, if practical. The scorer should also note fabricated details and whether the answer required follow-up prompts.
