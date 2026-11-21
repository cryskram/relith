# Pi: with/without Relith evaluation

This is the v0.8 evaluation for the product claim: **does a shared Relith index and shared project notes improve Pi's code-understanding workflow, and at what token/cost trade-off?** It is an experiment, not a promise that every query will use fewer tokens.

## Integration

Build the MCP binary and register it in this repository's Pi project configuration, not the global user configuration:

```bash
make build-all
pi mcp add --local relith \
  --cwd "$PWD" \
  --exposure deferred \
  --description "Local code search and shared, provenance-tagged project context" \
  -- "$PWD/bin/relithmcp"
pi mcp list
```

For Pi, keep the server deferred but expose a small, useful core directly. Add this to the `relith` object in `.pi/mcp.json` (leave `archive_context` deferred):

```json
"toolExposure": {
  "search_code": "direct",
  "trace_context": "direct",
  "get_context_bundle": "direct",
  "get_file_content": "direct",
  "find_symbol": "direct",
  "search_context": "direct",
  "save_context": "direct"
}
```

Project MCP configuration is trust-gated. Approve this repository in Pi before expecting the local server to load. `deferred` exposure lets Pi discover only the tools it needs instead of putting every Relith schema in every model request. Verify the connection with `pi mcp list` and `/mcp`; the MCP process uses Relith's configured local SQLite data directory.

Before the benchmark, ensure the Relith index is current:

```bash
./bin/relith repo add "$PWD"   # only if this path is not already registered
./bin/relith index "$PWD"
```

## Paired run protocol

Use one pinned Pi model and thinking level for all runs. Use the exact same prompt for a given task in both conditions, a fresh `--no-session` process per run, the same working tree/index, and no edits during the comparison.

- **Control:** disable only the `relith` project MCP entry in `/mcp` (or set that entry's `enabled` to `false`) and run the task using Pi's normal tools.
- **Treatment:** enable `relith` and rerun the identical prompt. Let Pi choose whether and how to use it; do not force extra context into the prompt.
- Keep any other Pi settings and MCP servers identical in both conditions. If another server can answer the same code questions, disable it in both arms or document it as a confounder. For repository-only tasks, exclude web tools from both arms so internet retrieval does not contaminate the comparison.
- **A disabled MCP server is not a filesystem sandbox.** If a control prompt must not use Relith, an unrestricted `bash` tool can still start `relithmcp` directly or inspect indexed sibling repos. For cross-project comparisons, give both arms a rooted, read-only workspace interface and allowlist only its tools in control; treatment gets the same tools plus direct Relith retrieval. `bench/readonly-workspace-mcp.py` exposes tracked source files under one repo root and rejects traversal. The control `--tools` list must also omit every `mcp__relith__*` name; a later replay showed that leaving those names in the allowlist can expose them despite `enabled: false`. Audit tool calls before scoring.
- Run same-repo prompts in [`../bench/pi-context-tasks.md`](../bench/pi-context-tasks.md) and cross-project prompts in [`../bench/pi-cross-project-tasks.md`](../bench/pi-cross-project-tasks.md). Start with one paired run per task; repeat pairs if the first result is noisy and the additional model calls are acceptable.

Pi's JSON event mode provides provider-reported usage without requiring us to scrape private session history. Example for one task (repeat with a different task prompt):

```bash
mkdir -p /tmp/relith-pi-eval
pi --mode json --no-session --approve \
  --exclude-tools web_search,fetch_content,source_check \
  --model "$PI_EVAL_MODEL" --thinking "$PI_EVAL_THINKING" \
  "Trace what happens when a source file changes after the Relith daemon is running. Explain the route from filesystem event to database update, how unchanged files are handled, and how same-size edits within one second are detected. Cite the relevant files/functions. Use only this working tree; do not access the internet or edit files." \
  > /tmp/relith-pi-eval/control-1.jsonl 2> /tmp/relith-pi-eval/control-1.stderr
```

Run the same command with Relith enabled and change the output filename to `relith-1.jsonl`. Repeat for the other tasks. The JSONL contains prompts, answers, tool calls/results, and may contain source code; keep it local and delete it after scoring. Do not commit benchmark transcripts.

## Metrics

Summarize a control/treatment pair without printing transcript contents:

```bash
python3 bench/pi-usage-report.py \
  --control /tmp/relith-pi-eval/control-1.jsonl \
  --relith /tmp/relith-pi-eval/relith-1.jsonl
```

Pass control and treatment logs in matching task/order. The report includes means across supplied runs plus per-pair and mean paired deltas for:

- Provider-reported input, output, cache-read, cache-write, total tokens, and cost.
- Assistant turns and tool-call counts/names (arguments and tool results are not emitted).
- Absolute and percentage deltas, **with Relith minus control**, both for aggregate means and for each paired task.

For nested usage such as compaction summaries, the report includes provider usage exposed in Pi's `compaction_end` event. `totalTokens` and cache fields are provider-reported; compare both token counts and cost, and do not add `reasoning` again if a provider includes it in `output`.

Score answer correctness, grounding, and completeness using the rubric in the task file. Also record follow-up prompts and whether the agent cited evidence. The useful headline is **tokens/cost per adequately correct answer**, not raw tokens alone: fewer tokens with worse answers is just a smaller mistake.

## Interpretation and limits

- A small task set is directional, not a benchmark generalization. Report the model, thinking level, run count, date, and whether prompts were cached.
- With Relith, Pi may make more or fewer tool calls, and the deferred server/tool descriptions may add prompt overhead. That overhead is part of the real workflow and should be measured, not subtracted away.
- This v0.8 test evaluates lexical search, heuristics, source navigation, and explicit notes. It does **not** evaluate v0.9 semantic retrieval.
- Compare answers against the task reference checklists, preferably without seeing the condition first. Record misses and false claims as well as token deltas.

## Direct-exposure diagnostic — 2026-10-10

Three matched tasks (six fresh `--no-session` requests) used `opencode-go/deepseek-v4.1-flash`, thinking `high`, and the same prompts/working tree. The only intended condition change was the project-local Relith server: disabled in control, enabled with `search_code`, `trace_context`, `get_file_content`, `find_symbol`, `search_context`, and `save_context` directly exposed in treatment. The CLI denylist excluded web/search-fetch and editing tools in both arms and named the dummy/VeriDB MCP tools as well. Pi logged generic `codemode` wrapper calls in control tasks 1 and 3; the JSONL report does not disaggregate nested calls, so tool-path comparisons should be interpreted conservatively.

| Provider-reported mean per task | Control | Relith enabled | Delta |
|---|---:|---:|---:|
| Input tokens | 26,072 | 29,401 | +12.8% |
| Cache-read tokens | 196,309 | 297,813 | +51.7% |
| Output tokens | 6,015 | 8,323 | +38.4% |
| Total tokens (includes cache reads) | 228,397 | 335,538 | +46.9% |
| Provider-reported cost | $0.008109 | $0.010298 | +27.0% |

Mean paired percentage deltas were +42.0% for total tokens and +24.1% for cost. Per-task total-token/cost deltas were: watcher **+62.1% / +32.0%**, shared notes **−2.3% / −6.2%**, and FTS cleanup **+66.2% / +46.6%**.

**Usage and quality result:** no Relith tool call was observed in any treatment request; treatment used only Pi's `bash` and `read` tools. The answers were manually scored with the task rubric while condition labels were hidden: both conditions scored **18/18** total, with each task at 6/6 and no follow-up. Thus this run measured *direct tool availability without adoption*, not the benefit or cost of retrieved Relith context. The token/cost increase cannot be attributed to an executed Relith search; the sample is small and answer lengths/tool paths varied. Do not treat it as a product efficacy result. The next experiment needs to address invocation behavior before interpreting retrieval quality or cost.

## Cross-project restricted-tool pair — 2026-10-11

This one-pair diagnostic tested retrieval of VeriDB code from a fresh Pi session running in Querion. Relith indexed three local repos: Relith (125 files), Querion (56 files, 264 chunks), and VeriDB (53 files, 523 chunks). Both requests used `opencode-go/deepseek-v4.1-flash`, thinking `high`, the identical prompt, and the same attached Querion files (`src/lib/sync.ts`, `src/lib/redact.ts`, `src/app/api/sync/route.ts`). Both runs had the same `--tools` allowlist containing only `mcp__relith__search_code` and `mcp__relith__get_file_content`; the Relith server was disabled in control and enabled in treatment. No Bash, native file-reading, codemode, web, or edit tools were available. The temporary project config was restored after the pair; global Pi config was not changed.

| One-run usage | Control | Relith enabled |
|---|---:|---:|
| Input tokens | 6,689 | 35,840 |
| Cache-read tokens | 0 | 127,104 |
| Output tokens | 477 | 6,354 |
| Total tokens (includes cache reads) | 7,166 | 169,298 |
| Provider-reported cost | $0.001290 | $0.009570 |
| Relith calls | 0 | 11 `search_code`, 7 `get_file_content` |

**Answer result:** the control returned serialized-looking tool-call markup as text and did not answer the comparison (0/6 on correctness, grounding, completeness). Treatment traced both implementations and scored 6/6 against those criteria. It located VeriDB's `runQuery` redaction, `RedactColumns` policy, and audit behavior, with citations to `internal/mcp/query_tools.go`, `internal/config/policy.go`, `internal/redact/redact.go`, and `internal/audit/audit.go`; Querion's attached source supported the other half. No follow-up was needed.

This is a valid **tool-isolated retrieval diagnostic**, not a natural-workflow token-efficiency comparison: control had no local filesystem tools, while treatment spent 18 calls retrieving the missing cross-repo source. The treatment's first search used the display name `VeriDB` rather than the indexed repo name `veridb`, then broadened to `*` before later using the exact name; the tool call count includes that avoidable discovery overhead. `totalTokens` includes repeated cache-read context, so interpret it alongside cost and answer quality. The previous unrestricted control was invalid because Pi launched `relithmcp` through Bash; that bypass is documented above and those transcripts were discarded.

## Retrieval-efficiency smoke — 2026-10-11

Three follow-up changes target the observed friction: repo-name lookup now accepts a unique case-insensitive match (and rejects ambiguous matches), lowercase words such as `and` are treated as plain-language terms while explicit FTS5 boolean operators must be uppercase, and `trace_context` sorts graph edges deterministically and returns at most `2 × max_results` (max 40).

A local MCP smoke check for `repo_name="VeriDB"` succeeded and returned canonical `veridb` results. With the same `trace_context` query and `max_results=2`, the response fell from **17,402 characters / 71 graph edges** to **4,699 characters / 4 edges**. An exploratory fresh Pi treatment using the hybrid `trace_context` tool made 2 trace calls and 6 file reads (8 total), cost **$0.00755**, and returned a complete answer. The earlier search-heavy treatment used 11 searches plus 7 file reads (18 calls) and cost $0.00957. That suggests the guided trace path may cut cost by about 21%, but it is a **single, differently-routed treatment comparison**, not a paired benchmark or proof of general token savings.

## Three-task rooted-workspace evaluation — 2026-10-12

Three fresh matched task pairs ran in Querion with `opencode-go/deepseek-v4.1-flash`, thinking `high`. Both arms used the read-only `querionfs` MCP rooted to Querion's tracked source; the treatment additionally had Relith search/trace/read tools. No Bash, native file access, codemode, web, or database tools were in the allowlist. Control answers were limited to Querion; treatment could retrieve Relith/VeriDB source. Relith indexed `relith` (125 files), `querion` (56 files/264 chunks), and `veridb` (53 files/523 chunks).

| Provider-reported mean per task | Control | Relith enabled | Change |
|---|---:|---:|---:|
| Input tokens | 22,629 | 51,636 | +128% |
| Cache-read tokens | 65,621 | 343,339 | +423% |
| Output tokens | 4,549 | 8,894 | +95.5% |
| Total tokens (includes cache reads) | 92,800 | 403,869 | +335% |
| Provider-reported cost | $0.006321 | $0.014112 | +123% |

Mean paired percentage deltas were +312.8% for total tokens and +119.7% for cost. Manual rubric scores were **15/18 control vs. 17/18 treatment**: controls answered the Querion half accurately and abstained on Relith; treatment mostly completed both sides. The small quality gain did not offset the cost increase. Treatment averaged 11.3 `search_code`, 4.7 `get_file_content`, and 1.3 `trace_context` calls per task. Task 3 drove the cost: it made **29 `search_code` calls**, including three FTS syntax errors on punctuation-heavy code queries, and cost $0.0262 versus $0.0065 control.

The FTS errors exposed another query-builder weakness: punctuation inside ordinary code-search prose (parentheses, pointer `*`, and hyphenated words) caused the full string to be passed to FTS5 as raw syntax. The parser now treats such prose as literal terms, reserves uppercase boolean operators for explicit FTS syntax, and supports an explicit `fts:` raw-query prefix. Unit/integration tests and local MCP smoke checks passed after the fix. This fix came after the three-task run, so its tool-call/cost figures do not include the corrected parser.

### Targeted post-FTS replay

One fresh Task 3 pair was rerun with the corrected parser and stricter tool exposure: control's allowlist omitted Relith names entirely, while treatment had only `trace_context` and `get_file_content` plus the same Querion workspace tools. Control cost **$0.00593** and scored 5/6; treatment cost **$0.01143**, made 6 trace calls + 6 file reads, and also scored 5/6. This validates the restricted control and FTS parsing, but it still does not demonstrate token savings or an answer-quality win. Treatment lost one rubric point for implying Querion's shared bearer token identifies a session owner; the schema has no per-client author field. It was run using Pi's raw binary with built-in MCP only after the Nix `pi` wrapper failed to load its configured MCP-panel extension (`Cannot find module './panel.ts'`); no model request was made in the failed startup attempts, and no global config was changed.
