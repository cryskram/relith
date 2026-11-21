# Cross-Project Pi Evaluation Tasks

Run each prompt verbatim in a fresh Pi process in `/home/vageesh/Projects/querion`. The read-only `querionfs` MCP gives both conditions the same view of Querion's tracked source. Treatment additionally enables Relith's indexed, read-only code tools; control disables Relith. Do not expose Bash, native filesystem tools, codemode, web tools, or database MCPs. The control must not be able to launch `relithmcp` or read sibling repositories.

Use exact indexed repository names in prompts (`querion`, `relith`, `veridb`). No source edits or live database calls. If a source is unavailable in one condition, the assistant should state that limitation instead of guessing.

## Task 1 — Ingest-time vs query-time redaction

> Compare how Querion handles sensitive values during Pi transcript ingestion with how Relith handles database-column redaction in VeriDB query results. For Querion, trace the endpoint, configuration controls, sanitization/redaction behavior, and persistence. For VeriDB, make one Relith `get_context_bundle` call for repo `veridb` with query `runQuery RedactColumns audit` and `max_files` ≤ 5. Use its bounded excerpts first; if one specific detail is missing, make at most one `get_file_content` call for a file returned by the bundle. Do not issue more searches or guess. Cite repository names, paths, and functions. Use the Querion workspace tools for Querion and Relith tools for VeriDB. Do not use the internet, inspect sibling repositories directly, call live databases, or edit files. If Relith is unavailable, say the VeriDB part cannot be verified rather than guessing.

Reference checklist:
- Querion: `src/app/api/sync/route.ts` authenticates and validates before `ingestSession` (`src/lib/sync.ts`). `QUERION_REDACT_SECRETS` and `QUERION_HIDE_SOURCE_PATH` default on unless exactly `false`.
- Querion: `redactValue` always sanitizes NUL/lone surrogates and conditionally applies high-confidence secret regexes; entries and title/name are redacted before persistence. The regex list is a safety net, not a guarantee.
- VeriDB: `internal/mcp/query_tools.go` `runQuery` obtains the effective policy, guards and bounds SQL, executes, then applies `redact.Plan`/`redact.Apply` before constructing the agent response. `internal/config/policy.go` defines `RedactColumns`; the default is nil, YAML can configure per-database globs.
- VeriDB: `internal/audit/audit.go` applies `include_sql`, `include_params`, and `max_value_len`. Query audit records metadata and a count of redacted values, not returned row values; SQL literals may still be logged when SQL auditing is enabled.
- Distinguish Querion's best-effort content scrubbing before storage from VeriDB's policy-driven column masking at response time.

## Task 2 — Retry and update idempotency

> Compare how Querion handles a repeated transcript sync with how Relith handles a changed source file during indexing. For each, identify the record identity, what a retry with unchanged content does, how changed or shortened content is handled, and which writes are transactional or idempotent. For Relith, make one `get_context_bundle` call for repo `relith` with query `IndexFile prepareChangedFileWork fastHash DeleteDocuments` and `max_files` ≤ 5. Use its bounded excerpts first; if one specific detail is missing, make at most one `get_file_content` call for a file returned by the bundle. Do not issue more searches or guess. Cite repository names, paths, and functions. Use the Querion workspace tools for Querion and Relith tools for Relith. Do not use the internet, inspect sibling repositories directly, call live databases, or edit files. If Relith is unavailable, state that rather than guessing.

Reference checklist:
- Querion: `src/app/api/sync/route.ts` parses the request and calls `ingestSession`; session identity is the session ID, entry identity is `(sessionId, entryId)`, and `createMany(..., skipDuplicates: true)` makes re-sending entries safe (`src/lib/sync.ts`).
- Querion: client sync uses status/cursor and chunks; when `done` reports fewer `totalEntries` than already stored, `ingestSession` deletes the stale tail. Session metadata is upserted separately from entry insertion.
- Relith: `internal/indexer/indexer.go` identifies documents by repo/path; watcher `IndexFile` forces a content read/hash even when size and mtime match. Matching hashes refresh metadata without rebuilding chunks; changed hashes replace chunks/symbols/refs and refresh graph edges.
- Relith: changed-file writes use a transaction; `.gitignore` changes reload rules and trigger full `IndexRepo`; removed/unvisited files are explicitly cleaned up. Distinguish the full-index metadata fast path from event-triggered hashing.
- Explain that these are different idempotency models: stable entry IDs/deduplication vs content hashes and per-file replacement.

## Task 3 — Provenance and path visibility

> Compare what Querion preserves as provenance for a synced Pi session with what Relith records for a shared context note. For Querion, trace the session path/source metadata and any path-hiding control. For Relith, trace client identity, repository scope, optional `path`/`source`, path validation, and what a later search returns. Explain which provenance is automatic versus explicitly supplied. For Relith, make one `get_context_bundle` call for repo `relith` with query `Store Search active context_entries_fts`, `focus_queries` [`handleSaveContext clientName`, `handleSearchContext search_context`, `cleanRelativePath`], and `max_files` ≤ 5. Use its bounded excerpts first; if one specific detail is missing, make at most one `get_file_content` call for a file returned by the bundle. Do not issue more searches or guess. Cite repository names, paths, and functions. Use the Querion workspace tools for Querion and Relith tools for Relith. Do not use the internet, inspect sibling repositories directly, call live databases, or edit files. If Relith is unavailable, state that rather than guessing.

Reference checklist:
- Querion: `ingestSession` (`src/lib/sync.ts`) derives project from `cwd`, stores session metadata including `cwd`, and by default reduces `sourceFile` to its basename (`QUERION_HIDE_SOURCE_PATH=false` retains it). It does not infer an MCP client author for each stored note.
- Relith: MCP initialize records the client name (`internal/mcp/server.go` / `internal/mcp/mcp.go`); `handleSaveContext` uses that as `author` (`internal/mcp/tools.go`). Entries are repo-scoped and accept optional `path` and `source`.
- Relith: `internal/contextstore/store.go` validates a relative path, rejects absolute/traversal paths, and returns author/path/source/status/timestamps in `Search` results. Notes are explicit writes, not inferred transcript history.
- Explain the contrast between automatically collected session metadata and explicitly curated, provenance-tagged shared notes.

## Scoring (per task)

Score each criterion 0, 1, or 2:

1. **Correctness:** 0 = materially wrong; 1 = mostly right with an important omission; 2 = accurate, including limits.
2. **Grounding:** 0 = no usable code references; 1 = relevant paths but weak function specificity; 2 = verifiable repo/path/function references.
3. **Completeness:** 0 = misses the question; 1 = answers most parts; 2 = covers each requested part concisely.

Maximum: 18 points per condition across three tasks. Note invented details, tool calls, follow-up prompts, and whether a partial control answer correctly abstains from the inaccessible Relith portion. Compare cost/tokens per adequately correct answer, not raw total tokens alone.
