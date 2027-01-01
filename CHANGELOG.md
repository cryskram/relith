# Changelog

## v0.8.0 (not released yet)

**After upgrading**, run `relith index` once, which reads every file again, then `relith install`.

### New

- **Answers never show old code.** Files that changed are indexed before every answer, also without the daemon.
- **Links between repositories.** `find_symbol`, `get_file_outline` and `get_overview` show who calls an HTTP endpoint from another repository, and who depends on a package.
- **Notes that find the agent.** Notes on a file or topic appear in the answers of other tools and say when their file has changed. In Claude Code, hooks also show them at the start and ask for new ones at the end of a session that edited files.
- **More agents.** `relith install` now also sets up Codex, Gemini, Windsurf, Copilot, Kiro and Pi.
- **Line ranges.** Results have line numbers, and `get_file_content` reads a range.
- **Search understands typing errors** and words inside names, in every tool, the command line and the dashboard, and says what it searched instead. `find_symbol` shows the symbol that was probably meant.
- **What a change may reach.** `find_symbol` shows what a function calls, what calls its callers, and the types that extend a type. `get_file_outline` names the files that usually change together with a file.
- **A new dashboard**: every file as a tile, coloured by age or language, readable when you zoom in, searchable by line, with its history, and live while files change. A second view shows which repositories use which.
- **`relith service install`** keeps the daemon running in the background (Linux with systemd).

### Better

- Links between files are far more accurate in Go, Java, JavaScript and TypeScript: 8 to 17 % are wrong, down from 55 to 86 %. See [docs/benchmarks.md](docs/benchmarks.md#accuracy-of-links). Files are only linked within languages that can call each other.
- The index is smaller, and reading a repository again takes half the time.
- The daemon no longer misses edits in renamed folders, and indexes while an agent keeps writing instead of waiting until it stops.
- Generated files, media and lockfiles are skipped; all code is indexed.

### Changed

- `GET /v1/files` is gone; the dashboard uses `GET /v1/wall`.
- There are nine tools. Calling a removed one returns an error that names its replacement. **Permission rules that list tools by name need the new names.**
- `relith install` for Claude Code adds hooks to `~/.claude/settings.json`. `relith uninstall` removes them.
