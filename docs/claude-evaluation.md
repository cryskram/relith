# Claude Code: with and without Relith

Does an agent that has Relith spend fewer tokens and still answer correctly?
Measured on 2026-12-30 with twelve sessions of Claude Code 2.1.358.

**In this test it did not help, because it was never used.** In six sessions
with Relith connected, the agent made no Relith call. It answered every
question with `Grep` and `Read`, as well as the agent without Relith did. The
sessions with Relith used more tokens than their partners, but only a small,
fixed part of that can be traced to Relith. The test therefore says nothing about the value of Relith's answers, only that offering
them was not enough.

## Setup

| | |
|---|---|
| Repository | [restic](https://github.com/restic/restic) at `eba42dac704a`: 1,382 indexed files, 572 of them Go |
| Model | `claude-sonnet-5-6`, effort `medium`, at most 60 turns |
| Tools in every arm | `Read`, `Grep`, `Glob` |
| Tasks | [`claude-tasks.json`](../bench/claude-tasks.json), committed before the first session |
| Relith | `9786f46`; indexing took one to three seconds and is not counted |

Three arms:

- **baseline**: no MCP server.
- **relith**: Relith's MCP server, set up as `claude mcp add` would. Claude Code
  then lists only the names of the 25 tools; the agent has to load a
  description through `ToolSearch` before it can call one.
- **eager**: the same with `ENABLE_TOOL_SEARCH=false`, so that all descriptions
  are in the prompt from the start.

The plan was two rounds of baseline and relith. It included a rule, decided
before round 1 but committed only afterwards: if no session of round 1 used
Relith, round 2 would use eager instead, as a second round without calls would
teach nothing. That happened. Each Relith configuration therefore has one
session per task, not the two that were planned.

No arm had a shell. With one, the baseline could have started `relithmcp` or
read a database, which spoiled an [earlier attempt](pi-evaluation.md). It also
means the test does not cover agents that search with `rg` in a shell.

## Sessions

Input is split into uncached, written to the cache and read from it. Turns are
as reported by Claude Code.

| Session | Uncached | Cache write | Cache read | Output | Cost | Turns | Seconds | Tool calls | Relith calls | Score |
|---|--:|--:|--:|--:|--:|--:|--:|---|--:|--:|
| callers 1 baseline | 8 | 11,530 | 28,403 | 2,485 | $0.0738 | 7 | 23.1 | Grep 4, Read 2 | – | 13/13 |
| callers 1 relith | 8 | 21,303 | 37,101 | 3,418 | $0.1231 | 10 | 26.8 | Read 5, Grep 4 | 0 | 13/13 |
| callers 2 baseline | 10 | 17,721 | 52,604 | 2,987 | $0.1060 | 11 | 27.2 | Grep 6, Read 4 | – | 13/13 |
| callers 2 eager | 8 | 26,537 | 48,435 | 2,716 | $0.1382 | 7 | 23.7 | Grep 4, Read 2 | 0 | 13/13 |
| impact 1 baseline | 12 | 65,751 | 146,792 | 8,739 | $0.3651 | 22 | 68.5 | Read 12, Grep 9 | – | 9/9 |
| impact 1 relith | 12 | 76,375 | 190,932 | 8,950 | $0.4141 | 24 | 60.8 | Read 12, Grep 11 | 0 | 9/9 |
| impact 2 baseline | 10 | 67,971 | 98,195 | 8,439 | $0.3661 | 18 | 69.2 | Read 10, Grep 7 | – | 9/9 |
| impact 2 eager | 14 | 77,226 | 244,765 | 9,416 | $0.4276 | 25 | 71.2 | Read 15, Grep 9 | 0 | 9/9 |
| flow 1 baseline | 10 | 32,705 | 56,052 | 7,865 | $0.2151 | 15 | 53.0 | Read 7, Grep 6, Glob 1 | – | 9/9 |
| flow 1 relith | 10 | 43,702 | 95,544 | 9,106 | $0.2754 | 16 | 72.2 | Read 9, Grep 6 | 0 | 9/9 |
| flow 2 baseline | 10 | 35,758 | 78,483 | 8,397 | $0.2349 | 15 | 58.9 | Read 7, Grep 7 | – | 9/9 |
| flow 2 eager | 12 | 39,331 | 160,216 | 8,424 | $0.2576 | 14 | 61.2 | Read 8, Grep 5 | 0 | 9/9 |

Twelve sessions, $3.00 in total. All finished; no call failed, was denied or was
repeated with the same arguments.

The transcripts confirm the arms. Relith was connected with 25 tools in all six
sessions that should have it and absent from the other six. No path outside the
clone was read, `ToolSearch` was never called, and no answer mentions Relith.

## What the numbers show

**A fixed price for having Relith connected.** The first request of a session
does not depend on what the agent does, so this can be read off exactly:

| | First request | Added by Relith |
|---|--:|--:|
| baseline | 5,509 to 5,522 tokens | |
| relith | 6,535 to 6,548 | 1,026 |
| eager | 11,036 to 11,049 | 5,527 |

This is sent with every request, mostly at the price of a cache read. Written to
the cache once, it costs about $0.004 (relith) or $0.022 (eager) at the rates
that reproduce the reported costs.

**Sessions with Relith used more tokens than their partners**, counting all
four kinds, in six pairs out of six. So could one baseline session compared with
the other:

| Total tokens | relith, round 1 | eager, round 2 | Baseline round 2 against round 1 |
|---|--:|--:|--:|
| callers | +46% | +6% | +73% |
| impact | +25% | +90% | −21% |
| flow | +54% | +70% | +27% |

**The bills were higher too, but the cache distorts them.** Round 1 had warmed
the cache for the baselines of round 2, while two eager sessions started cold.
The last two columns charge the first request of both partners alike:

| Cost against the baseline | First request cached, baseline / Relith | As billed | Both warm | Both cold |
|---|--:|--:|--:|--:|
| callers 1 relith | 3,216 / 3,835 | +67% | +74% | +60% |
| impact 1 relith | 3,216 / 5,263 | +13% | +15% | +15% |
| flow 1 relith | 3,216 / 5,263 | +28% | +31% | +30% |
| callers 2 eager | 5,512 / 0 | +30% | −10% | +8% |
| impact 2 eager | 5,507 / 0 | +17% | +5% | +10% |
| flow 2 eager | 5,520 / 10,171 | +10% | +8% | +16% |

With a warm cache one pair changes sides. Two baseline sessions of the same task
differ by up to 44% as billed.

## What they do not show

- **That Relith makes an agent read more.** In the relith arm the fixed price
  explains about a tenth of the difference in cost. The rest comes from extra
  reading and longer answers in sessions that never touched Relith. For callers
  the difference in tokens is within that between two baseline sessions, though
  in round 1 the difference in cost is not. For impact and flow both are mostly
  larger, but one pair per task and setting is too little to tell a cause from
  chance.
- **That Relith gives worse or better answers.** All answers got full marks, so
  the tasks were too easy to tell the arms apart.
- **How it does elsewhere.** restic is well known and its names are clear: in
  the callers task, which does not name the function, the first search of every
  session was already for `LoadRaw`. A private, larger or less tidy code base is
  where an index has more to offer, and was not tested. Nor were several
  repositories at once, shared notes, other models, or agents told to use Relith.
- **Exact times.** Up to four sessions ran side by side, except the first
  (callers 1 relith), which ran alone. Cache warmth differed between sessions
  and affects cost.

Scoring: patterns first, then every answer was read against the facts with the
arm hidden. The reader was the agent that wrote the tasks, not an independent
person. With full marks everywhere, there was no close call to decide.

## What made Relith less useful

### Seen in the sessions

1. **All tools were ignored**, even with every description in the prompt. For
   these questions `Grep` is the obvious first move, and nothing told the agent
   when Relith is the better one. The server sends no `instructions` in its
   answer to `initialize` ([`server.go`](../internal/mcp/server.go)); MCP has
   that field for exactly this purpose, and Claude Code shows it to the model.
2. **25 tools are a lot to choose from.** Several overlap: `find_callers` and
   `find_references`; `trace_context` and `get_context_bundle`;
   `get_related_files`, `query_graph` and `trace_dependency`.

There were no wrong, overlong or repeated Relith answers in the sessions,
because there were no Relith answers.

### Seen by asking Relith directly

To learn whether the agent missed something, the same questions were put to
`relithmcp` by hand, without a model. This is not part of the comparison.

3. **`find_callers` misses functions passed as values, and does not say so.**
   For `LoadBlobsFromPack` it returns the definition and an interface method,
   but not `internal/restorer/restorer.go:381`, where the restorer receives the
   function. An agent relying on it would conclude that `restic restore` is not
   affected, which is the most important fact of the impact task. `Grep` finds
   the line. The cause is that only names followed by `(` are recorded
   ([`refs.go`](../internal/indexer/refs.go)).
4. **`find_callers` lists lines that are not calls.** Of 18 results for
   `LoadRaw`, 7 are the calls that were asked for. The others are 7 calls in
   tests, the definition, an interface method, an error message and a comment.
5. **It drops repeated calls without saying so.** Identical lines in one file
   are reported once. For `CopyBlobs` it lists three of the four calls in
   `repack_test.go`; the one at line 361 is missing.
6. **It does not name the calling function**, only file and line. The question
   "who calls this" still needs one more look at each file, so it saves nothing
   over `Grep`.
7. **`find_callees` answers for the whole file.** For `tryRefreshStaleLock` it
   lists `Log (13), Now (4), ...` and neither `Freeze` nor `refreshStaleLock`,
   the two calls that matter in that function.
8. **`trace_context` is long**: about 12,000 characters of JSON for "stale lock
   refresh", with document ids and scores an agent has no use for.
   `get_context_bundle` needs 3,200 for the same query with two more
   `focus_queries`, "freeze backend" and "lock existence check", but spends one of its
   three places on a changelog entry and does not reach
   `internal/backend/sema/backend.go`, where the freeze is implemented.
9. **A question in plain words finds nothing.** All terms must match, so
   "content does not match id read again cache" returns "No results found."
   without a hint to use fewer words. "cache Forget retry damaged" finds the
   right place at once, but only someone who knows the code would ask that.

Some things worked well: `get_symbol_definition` returned `LoadRaw` with its
comment in 1,100 characters, and `find_callers` for `CopyBlobs` and
`runPruneWithRepo` contained every caller outside tests.

The cheapest thing to try next is a short `instructions` text, followed by
fixing 3 to 7, and then a harder repository. Until an agent chooses Relith by
itself, comparing token counts again would measure the same thing.

## A third arm: codebase-memory-mcp

[codebase-memory-mcp](https://github.com/DeusData/codebase-memory-mcp) (MIT, C,
v0.13.0 of 2026-12-09) makes a similar claim. It was **not installed or run**;
this is from its README, configuration guide and install script.

**Installing.** `curl ... install.sh | bash`, or npm, PyPI, Homebrew, Nix and
others, or an archive from the releases page. The script downloads a binary,
checks it against the published SHA-256 sums and puts it in `~/.local/bin`. The
project also publishes signatures and build provenance.

**What it touches.** By default the installer also configures every agent it
finds. For Claude Code that is an entry in `~/.claude.json`, a skill, three
agents, and hooks that run at session start, before `Grep`, `Glob` and `Bash`,
and after `Read`. `--skip-config` leaves all that out. At run time it reads the
repositories it indexes, keeps its data in `~/.cache/codebase-memory-mcp`, and
starts one background process per account with a file watcher. A web interface
on a local port is optional. The README says that it makes no network requests
of its own; that was not verified.

**In this benchmark.** `command()` in the script needs one more server entry:

- unpack a release archive with a verified checksum into the work directory; do
  not run its installer, which would change the user's configuration
- set `CBM_CACHE_DIR` and `CBM_ALLOWED_ROOT` to directories in the work directory
- index once with `codebase-memory-mcp cli index_repository --repo-path ...`,
  then stop the background process
- set `CBM_IN_PROCESS=1` for the sessions. They then only read the index and
  need no background process. Otherwise all sessions share one, which allows a
  single cache directory per account and so rules out separate copies. An
  existing installation of the user would also get in the way.

It has 17 tools and would probably be ignored as Relith was if only the server
is added. Its hooks add graph results to ordinary searches, so its authors seem
to have met the same problem. A fair comparison needs two arms: server only,
against Relith as it is, and the full setup with hooks, in a container or
another account. As it is third-party code, running it needs the user's consent.

## Running it again

```bash
make build-all
python3 bench/claude-agent-eval.py selftest
python3 bench/claude-agent-eval.py --work /tmp/relith-eval prepare
python3 bench/claude-agent-eval.py --work /tmp/relith-eval preflight   # free
python3 bench/claude-agent-eval.py --work /tmp/relith-eval run         # 12 sessions
python3 bench/claude-agent-eval.py --work /tmp/relith-eval answers     # for scoring
python3 bench/claude-agent-eval.py --work /tmp/relith-eval report
```

`preflight` sends each arm's first request to a local stub and prints the tools
in it. `run` counts sessions in `sessions.txt` and refuses a thirteenth.

Sessions use the existing login but none of the user's settings, MCP servers,
plugins, hooks, instructions or memory, and are not saved. Each gets its own
copy of the index, so that a note saved in one cannot help the next. When
calling `relithmcp` by hand, set `RELITH_CORE_DATA_DIR` every time: without it,
the program opens and migrates the real index.

Transcripts contain source code and stay in the work directory. Do not commit
them.
