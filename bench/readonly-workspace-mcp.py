#!/usr/bin/env python3
"""Evaluation-only, read-only MCP view of tracked source files under one repo root.

This is not a general filesystem server. It never runs commands or follows paths
outside the supplied repository. The Pi benchmark uses it in both arms so the
control can inspect the current workspace without reaching sibling repositories.
"""

from __future__ import annotations

import json
import re
import subprocess
import sys
from pathlib import Path, PurePosixPath

ALLOWED_SUFFIXES = {
    ".go", ".js", ".jsx", ".md", ".mjs", ".prisma", ".sql", ".ts", ".tsx",
}
EXCLUDED_NAMES = {
    ".env", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock",
}
EXCLUDED_DIRS = {".git", ".pi", ".next", "node_modules", ".devenv", "secrets", "data", "tmp"}
MAX_FILE_BYTES = 512 * 1024
MAX_SEARCH_FILES = 1000


def repo_root() -> Path:
    if len(sys.argv) != 2:
        raise SystemExit("usage: readonly-workspace-mcp.py <repo-root>")
    return Path(sys.argv[1]).resolve(strict=True)


ROOT = repo_root()


def git_tracked_paths() -> set[str]:
    result = subprocess.run(
        ["git", "-C", str(ROOT), "ls-files", "-z"],
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
        check=True,
    )
    return {
        item.decode("utf-8", errors="strict")
        for item in result.stdout.split(b"\0")
        if item
    }


TRACKED = git_tracked_paths()


def resolve_source(raw_path: object) -> tuple[str, Path]:
    if not isinstance(raw_path, str) or not raw_path:
        raise ValueError("path is required")
    rel = PurePosixPath(raw_path)
    if rel.is_absolute() or any(
        part in {".", ".."} or part.startswith(".") or part in EXCLUDED_DIRS
        for part in rel.parts
    ):
        raise ValueError("path must be a visible repository-relative source path")
    normalized = rel.as_posix()
    if normalized not in TRACKED:
        raise ValueError("path is not tracked in the workspace")
    if rel.name in EXCLUDED_NAMES or rel.suffix.lower() not in ALLOWED_SUFFIXES:
        raise ValueError("path type is not exposed by this read-only workspace server")

    full = (ROOT / Path(*rel.parts)).resolve(strict=True)
    if full != ROOT and ROOT not in full.parents:
        raise ValueError("path escapes the workspace root")
    if not full.is_file():
        raise ValueError("path is not a regular file")
    if full.stat().st_size > MAX_FILE_BYTES:
        raise ValueError("file exceeds the workspace read limit")
    return normalized, full


def visible_files() -> list[tuple[str, Path]]:
    files: list[tuple[str, Path]] = []
    for rel in sorted(TRACKED):
        try:
            files.append(resolve_source(rel))
        except (ValueError, OSError):
            continue
    return files[:MAX_SEARCH_FILES]


def tool_specs() -> list[dict[str, object]]:
    annotations = {
        "readOnlyHint": True,
        "destructiveHint": False,
        "idempotentHint": True,
        "openWorldHint": False,
    }
    return [
        {
            "name": "list_files",
            "description": "List visible tracked source files under the current workspace root.",
            "inputSchema": {
                "type": "object",
                "properties": {
                    "prefix": {"type": "string", "description": "Optional workspace-relative prefix"},
                    "max_results": {"type": "integer", "description": "Maximum paths, capped at 200", "default": 100},
                },
            },
            "annotations": annotations,
        },
        {
            "name": "read_file",
            "description": "Read one tracked source file by workspace-relative path. Traversal, hidden paths, untracked files, and unsupported types are rejected.",
            "inputSchema": {
                "type": "object",
                "properties": {"path": {"type": "string", "description": "Tracked path relative to workspace root"}},
                "required": ["path"],
            },
            "annotations": annotations,
        },
        {
            "name": "search_files",
            "description": "Search tracked source files inside the current workspace only; returns bounded matching line snippets.",
            "inputSchema": {
                "type": "object",
                "properties": {
                    "query": {"type": "string", "description": "One or more terms that must occur in the file"},
                    "max_results": {"type": "integer", "description": "Maximum matching lines, capped at 20", "default": 10},
                },
                "required": ["query"],
            },
            "annotations": annotations,
        },
    ]


def call_tool(name: str, args: dict[str, object]) -> str:
    if name == "list_files":
        prefix = args.get("prefix", "")
        if not isinstance(prefix, str) or prefix.startswith("/") or ".." in PurePosixPath(prefix).parts:
            raise ValueError("prefix must be workspace-relative")
        limit = max(1, min(int(args.get("max_results", 100)), 200))
        paths = [rel for rel, _ in visible_files() if rel.startswith(prefix)]
        return "\n".join(paths[:limit]) or "No tracked source files found."

    if name == "read_file":
        rel, full = resolve_source(args.get("path"))
        content = full.read_text(encoding="utf-8", errors="replace")
        return f"File: {rel}\n\n{content}"

    if name == "search_files":
        query = args.get("query", "")
        if not isinstance(query, str) or not query.strip():
            raise ValueError("query is required")
        terms = [term.casefold() for term in re.findall(r"[A-Za-z0-9_]+", query)]
        if not terms:
            raise ValueError("query must contain a searchable term")
        limit = max(1, min(int(args.get("max_results", 10)), 20))
        snippets: list[str] = []
        for rel, full in visible_files():
            lines = full.read_text(encoding="utf-8", errors="replace").splitlines()
            folded = "\n".join(lines).casefold()
            if not all(term in folded for term in terms):
                continue
            for index, line in enumerate(lines):
                if any(term in line.casefold() for term in terms):
                    first, last = max(0, index - 1), min(len(lines), index + 2)
                    excerpt = "\n".join(f"{i + 1}: {lines[i]}" for i in range(first, last))
                    snippets.append(f"{rel}:{index + 1}\n{excerpt}")
                    if len(snippets) >= limit:
                        return "\n\n".join(snippets)
        return "\n\n".join(snippets) or "No matching source lines found."

    raise ValueError(f"unknown tool: {name}")


def send(message: dict[str, object]) -> None:
    sys.stdout.write(json.dumps(message, separators=(",", ":"), ensure_ascii=False) + "\n")
    sys.stdout.flush()


def main() -> None:
    for line in sys.stdin:
        if not line.strip():
            continue
        try:
            request = json.loads(line)
        except json.JSONDecodeError:
            continue
        method = request.get("method")
        request_id = request.get("id")
        params = request.get("params") or {}
        if request_id is None:
            continue
        if method == "initialize":
            send({"jsonrpc": "2.0", "id": request_id, "result": {
                "protocolVersion": params.get("protocolVersion", "2024-11-05"),
                "capabilities": {"tools": {"listChanged": False}},
                "serverInfo": {"name": "readonly-workspace", "version": "0.1.0"},
            }})
        elif method == "ping":
            send({"jsonrpc": "2.0", "id": request_id, "result": {}})
        elif method == "tools/list":
            send({"jsonrpc": "2.0", "id": request_id, "result": {"tools": tool_specs()}})
        elif method == "tools/call":
            try:
                output = call_tool(params.get("name", ""), params.get("arguments") or {})
                send({"jsonrpc": "2.0", "id": request_id, "result": {
                    "content": [{"type": "text", "text": output}], "isError": False,
                }})
            except Exception as error:
                send({"jsonrpc": "2.0", "id": request_id, "result": {
                    "content": [{"type": "text", "text": str(error)}], "isError": True,
                }})
        else:
            send({"jsonrpc": "2.0", "id": request_id, "error": {
                "code": -32601, "message": f"method not found: {method}",
            }})


if __name__ == "__main__":
    main()
