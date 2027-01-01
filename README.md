<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="images/logo.png">
    <img src="images/logo.png" alt="Relith" width="300">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/cryskram/relith/releases"><img src="https://img.shields.io/github/v/release/cryskram/relith?style=for-the-badge&logo=github&color=e94560" alt="Release"></a>
  <a href="https://github.com/cryskram/relith/stargazers"><img src="https://img.shields.io/github/stars/cryskram/relith?style=for-the-badge&logo=github&color=3178C6" alt="Stars"></a>
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=for-the-badge&logo=go" alt="Go"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue?style=for-the-badge" alt="License"></a>
  <a href="#"><img src="https://img.shields.io/badge/platform-linux%20%7C%20windows%20%7C%20macOS-969696?style=for-the-badge" alt="Platform"></a>
</p>

<br>

Relith is a **local-first context engine** for AI-assisted coding. It indexes your codebases and exposes them through a unified MCP interface - one index, any AI.

Instead of every AI tool building its own isolated context, Relith is a **shared local context layer**: supported agents can query the same code index and curated project notes for code search, symbol lookup, references, dependency relationships, and Git history. On one machine, clients must use the same Relith data directory; this is not yet a distributed team service.

## Why Relith?

- **One index, every AI.** Every AI tool asks the same questions of your codebase. Relith builds the context once and serves every MCP client from the same index - no per-tool re-indexing, no duplicated state.
- **Local-first by default.** The index and saved notes live in a local SQLite database; no cloud account or vector service is required. Relith returns retrieved snippets to the MCP client, so whether code is sent to a hosted model depends on that client and its model provider.
- **Beyond grep.** Search only finds strings. Relith also answers *where is this used*, *what calls this*, *how do these files relate*, and *when, why, and who changed this line* - via symbols, references, a dependency graph, and git-aware tools.
- **Zero glue code.** Speak the Model Context Protocol over stdio and your tools show up in any MCP-compatible agent automatically.

### How it compares

| | ripgrep | ast-grep | Sourcegraph | Relith |
|---|---|---|---|---|
| **Search** | Regex over files | Structural (AST) patterns | Regex + keyword + semantic (hosted) | Full-text over a shared index |
| **Multi-repo** | Per invocation | Per directory | Yes (hosted) | Yes - one index |
| **Symbols & references** | No | Partial (structural) | Yes (SCIP) | Heuristic extraction; precision varies by language |
| **Callers/callees & graph** | No | No | Yes (code navigation) | Yes, also between repositories over HTTP |
| **Git-aware context** | No | No | Yes (hosted) | Yes (commits, history, blame, diffs) |
| **MCP-native** | No | No | Yes (Enterprise instance) | Yes, local stdio |
| **Data locality** | Local | Local | SaaS or self-host | Local |
| **Setup** | One binary | One binary | Instance + account | Tarball + one-liner install |

## Features

- **MCP-native** - nine tools for AI assistants: code search, symbols with their callers, file links, Git history, and shared project notes
- **Never old code** - before every answer, changed files are read again, so an agent sees the edit it has just made, with or without the daemon
- **Links between repositories** - an HTTP endpoint is linked to the code in other repositories that calls it, and a package to the repositories that depend on it
- **Small answers** - results carry line numbers and `get_file_content` reads line ranges, so agents fetch the part they need instead of whole files
- **Git-aware context** - ask *when / why / who*: recent commits, per-file history (follows renames), the commits behind any range of lines, and full patches between any two refs
- **One question, one answer** - a function comes with its source, what it calls, every caller by name, what those are called by in turn, and the places that pass it as a value; a type with everything that extends it
- **Forgives typing errors** - a word with missing, doubled or swapped letters still finds the code, and the answer says what was searched instead. `order total` finds `calculateOrderTotal`, and `OrderTotalCalculate` shows it too
- **Knowledge graph** - import edges for Go/JS/TS/Python/Rust/Java/Kotlin/C#/PHP, and calls between files. For Go, Java, JavaScript and TypeScript a call only counts if the file can reach its target; [compared with their compilers](docs/benchmarks.md#accuracy-of-links) 8 to 17 % of these links are wrong
- **Shared project notes** - save repo-scoped decisions, conventions, gotchas, and facts with author/source/path provenance; relevant notes appear in other answers unasked and say when their file has changed since. In Claude Code, hooks show them and ask for new ones
- **Symbol & reference extraction** - language-specific chunkers and heuristics across supported languages; exact semantic resolution varies by language
- **Dashboard** - every file of every repository as a tile on one wall, coloured by when it last changed or by language. Point at a tile to see its code and what it is linked to, zoom in until you can read it, search every line, drag through time to see it all grow, and watch files glow as you or an agent edit them. A second view draws an arc for each pair of repositories that use each other. No scripts or fonts from other sites
- **Multi-repo** - index unlimited repos, search across all at once
- **File watcher** - the daemon re-indexes files about a second after they change, whoever changes them, and catches up on changes made while it was not running
- **Terminal UI** - Bubble Tea progress bars, spinners, and a server dashboard
- **REST API** - HTTP server for scripts, CI pipelines, and programmatic access
- **Local-first, zero runtime** - static Go binaries in one download, no npm/pip/uv, Docker optional; retrieved context may be sent onward by your configured AI client

### Performance

Go standard library, 9,498 files, 212,906 chunks:

| Run | Time |
|-----|------|
| First index, including the graph | 49 s |
| Nothing changed | 0.15 s |

Measured on one developer machine. [docs/benchmarks.md](docs/benchmarks.md) describes how to run a larger benchmark on the Linux kernel.

## Quick Start

```bash
git clone https://github.com/cryskram/relith.git && cd relith
make build-all

# ...or install the latest release:
curl -fsSL https://raw.githubusercontent.com/cryskram/relith/main/install.sh | sh
# On Windows, run the same command from Git Bash / MSYS2.

# ...and to uninstall (add --purge to also delete the index database and config):
curl -fsSL https://raw.githubusercontent.com/cryskram/relith/main/uninstall.sh | sh

./bin/relith repo add /path/to/your/project
./bin/relith index
./bin/relith search "your query"

# Wire your AI agents (Claude Code, Codex, Cursor, Gemini, ...)
./bin/relith install

# Daemon: REST API + dashboard + file watcher
./bin/relith serve

# Or keep it running in the background, from every login on (Linux with systemd)
./bin/relith service install
```

> **macOS**: If Gatekeeper blocks the downloaded binary, run `xattr -d com.apple.quarantine /path/to/binary`.

## CLI

Interactive commands (`index`, `remove`, `serve`) render a Bubble Tea TUI automatically; otherwise they print plain text.

| Command | Description |
|---------|-------------|
| `relith repo add <path>` | Register a repository for indexing |
| `relith repo list` | List all indexed repositories |
| `relith repo remove <id-or-name>` | Remove a repository and all its data |
| `relith index [path]` | Index a repo (or all of them); unchanged files are skipped |
| `relith search <query>` | Full-text search across all indexed code |
| `relith status` | Show indexing status with file/chunk counts |
| `relith serve` | Start the daemon (REST API + dashboard + file watcher) |
| `relith service install` | Keep the daemon running in the background, from every login on (`status`, `uninstall`; Linux with systemd) |
| `relith install` | Configure the AI agents found on this machine |
| `relith uninstall` | Remove Relith from their configuration |
| `relith db vacuum` | Reclaim unused database space |
| `relith version` | Print the version |
| `relith search <query> --limit=N` | Limit search results |

## MCP Server

Relith speaks the [Model Context Protocol](https://modelcontextprotocol.io) over stdio. Point any MCP-compatible assistant at `relithmcp`, and the tools show up automatically - no glue code.

```bash
relith install                 # auto-detect installed agents
relith install --agent=cursor  # or target a specific one
relith install --agent=code    # Claude Code
```

Agents it knows: `opencode`, `code` (Claude Code), `codex`, `cursor`, `gemini`, `windsurf`, `copilot`, `kiro` and `pi`.

### Tools

Nine tools, one for each thing an assistant can start from:

| Tool | Question it answers |
|------|---------------------|
| `search_code` | Where is X? How does X work? What did earlier agents note about it? |
| `find_symbol` | What is this function or type, what does it call, and what may a change to it reach, also in other repositories? |
| `get_file_content` | What do these lines say? |
| `get_file_outline` | What is in this file, what does it use, what uses it, and what usually changes with it? |
| `get_overview` | Which repositories are there, how is one laid out, and which others is it connected to? |
| `get_history` | When, why and by whom was this repository, file or line changed? |
| `get_diff` | What did a commit or branch change? |
| `save_context` | Remember this for the next agent, or correct a note |
| `archive_context` | This note no longer holds |

`get_history` and `get_diff` use your system `git`, so they always match the repo's real state.

Versions up to v0.7 had more tools. Calling one that is gone returns an error that names its replacement. Permission rules and settings that list tools by name need the new names.

### Manual setup

| Agent | Where |
|-------|-------|
| **Cursor** | Settings → MCP Servers → Add: command `/path/to/relithmcp` |
| **Claude Code** | `claude mcp add --scope user relith -- /path/to/relithmcp` |
| **OpenCode** | `~/.config/opencode/opencode.json` → `{"mcp": {"servers": {"relith": {"type": "local", "command": ["/path/to/relithmcp"]}}}}` |
| **Pi** | `pi mcp add --local relith --exposure deferred -- "$PWD/bin/relithmcp"` (approve project trust, then verify with `pi mcp list`) |

## Shared project context

Relith can persist curated, repo-scoped notes that every MCP client using the same local data directory can retrieve. `search_code`, `find_symbol`, `get_file_content` and `get_file_outline` add up to three relevant notes to their answers, so agents see them without asking. `search_code` also finds notes by their words and shows those that contain all of them in full.

```text
save_context(repo_name, kind, title, content, path?, source?)
save_context(repo_name, id, ...)        # update a note
search_code(query, repo_name?)          # find notes and code
archive_context(repo_name, id)
```

A note on an indexed file says when that file has changed since. Updating a note with its `id` changes only the fields you pass and ties it to the file as it is now; the `id` alone confirms that it still holds.

In Claude Code, `relith install` also adds three hooks to its `settings.json`:

- when a session starts, it sees the latest notes on the repository
- when it reads or edits a file, it sees the notes on that file, each once per session
- when a session that edited files ends, it is asked once whether it learned something worth a note

They only act in indexed repositories, and run locally. `relith uninstall` removes them. Other agents get the notes with the answers of the tools.

Entries record the MCP client name as author and preserve optional source/path references. Agents save notes themselves, so read them now and then; archived entries stay in the database but are excluded from search. Do not store credentials, secrets, or unverified assumptions. Notes are found by their words, not by meaning.

## REST API

Via the daemon:

```bash
curl -s 127.0.0.1:9876/v1/health
curl -s "127.0.0.1:9876/v1/search?q=sqlite"
curl -s "127.0.0.1:9876/v1/search?q=sqlite&repo=my-repo&language=Go&path=internal/"
curl -s 127.0.0.1:9876/v1/overview       # repositories and their languages
```

The dashboard is at <http://127.0.0.1:9876/>. The API has no authentication, so keep it on the loopback address unless you trust the network.

## Configuration

`~/.config/relith/relith.yaml` (`%AppData%\relith\relith.yaml` on Windows, `~/Library/Application Support/relith/relith.yaml` on macOS). Any key overrides with a `RELITH_` env var (`RELITH_INDEXER_CONCURRENCY=8`).

```yaml
core:
  data_dir: ~/.local/share/relith
daemon: { tcp_host: 127.0.0.1, tcp_port: 9876 }
indexer: { concurrency: 4, max_file_size: 10485760 }
watcher: { enabled: true, debounce: 1s }
search: { max_results: 100, path_boosting: true }
```

## How it works

Three binaries share one SQLite (FTS5 + WAL) database:

| Binary | Role |
|--------|------|
| `relith` | CLI + TUI |
| `relithd` | REST API + dashboard + file watcher |
| `relithmcp` | MCP server over stdio |

`Walk → chunk → extract symbols & refs → build dependency graph → serve` via MCP, HTTP, or TUI.

See [ARCHITECTURE.md](ARCHITECTURE.md) for the full picture. For a paired Pi token/quality comparison with and without Relith, see [docs/pi-evaluation.md](docs/pi-evaluation.md).

## License

MIT - see [LICENSE](LICENSE).

## Upgrading

Run `relith index` once after upgrading to v0.8. Every file is read again so that line numbers, symbols and links are rebuilt; saved notes are kept. Then run `relith install` again to add the hooks. [CHANGELOG.md](CHANGELOG.md) lists what changed.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the dev setup and contribution workflow. Security issues: see [SECURITY.md](SECURITY.md).
