#!/usr/bin/env python3
"""Compare Claude Code with and without Relith on the tasks in claude-tasks.json.

  claude-agent-eval.py --work DIR prepare     clone the repository and index it
  claude-agent-eval.py --work DIR preflight   show what each arm sends; no model call
  claude-agent-eval.py --work DIR run         run the missing sessions
  claude-agent-eval.py --work DIR answers     print the answers without their arm
  claude-agent-eval.py --work DIR report      print the measurements as JSON
  claude-agent-eval.py selftest

DIR receives the clone, the index and the transcripts. Keep it outside any
repository. Build relith first (make build-all). See docs/claude-evaluation.md.
"""

import argparse
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import threading
import time
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SUITE = json.loads((ROOT / "bench/claude-tasks.json").read_text())
TASKS = {task["id"]: task for task in SUITE["tasks"]}
# relith leaves its tools behind ToolSearch, as Claude Code does by default.
# eager is the same with every tool visible from the start.
ARMS = ("baseline", "relith", "eager")
# The rule for round 2 was set before round 1: eager if no session used Relith.
# No session did.
ROUNDS = {1: ("baseline", "relith"), 2: ("baseline", "eager")}
MODEL = "claude-sonnet-5-6"
EFFORT = "medium"
MAX_TURNS = 60
MAX_SESSIONS = 12
SESSION_TIMEOUT = 1200
# No shell: with one, the baseline could start relithmcp or read its database.
BUILTIN_TOOLS = "Read,Grep,Glob,ToolSearch"


def relith_env(data):
    return {"RELITH_CORE_DATA_DIR": str(data), "XDG_CONFIG_HOME": str(data / "config")}


def child_env(**extra):
    """Only what claude needs, so that the caller's session settings do not leak in."""
    keep = ("HOME", "PATH", "USER", "LANG", "TERM")
    return {
        **{key: os.environ[key] for key in keep if key in os.environ},
        "GIT_CONFIG_GLOBAL": os.devnull,
        "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1",
        "CLAUDE_CODE_DISABLE_CLAUDE_MDS": "1",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
        **extra,
    }


def arm_env(arm):
    return {"ENABLE_TOOL_SEARCH": "false"} if arm == "eager" else {}


def prepare(work):
    repo = work / "restic"
    if not repo.exists():
        subprocess.run(["git", "init", "-q", repo], check=True)
        subprocess.run(["git", "-C", repo, "fetch", "-q", "--depth=1", SUITE["repository"], SUITE["commit"]], check=True)
        subprocess.run(["git", "-C", repo, "-c", "advice.detachedHead=false", "checkout", "-q", "FETCH_HEAD"], check=True)
    head = subprocess.run(["git", "-C", repo, "rev-parse", "HEAD"], check=True, capture_output=True, text=True).stdout.strip()
    if head != SUITE["commit"]:
        sys.exit(f"{repo} is at {head}, not at {SUITE['commit']}")
    index = work / "index"
    if not index.exists():
        index.mkdir()
        env = {**os.environ, **relith_env(index)}
        for command in (["repo", "add", repo], ["index", repo]):
            subprocess.run([ROOT / "bin/relith", *command], check=True, env=env)


def command(work, name, arm, prompt):
    servers = {}
    if arm != "baseline":
        # A copy per session: notes saved by one must not reach the next.
        data = work / "data" / name
        shutil.copytree(work / "index", data)
        servers["relith"] = {"command": str(ROOT / "bin/relithmcp"), "env": relith_env(data)}
    argv = [
        "claude", "-p", prompt,
        "--model", MODEL, "--effort", EFFORT, "--max-turns", str(MAX_TURNS),
        "--output-format", "stream-json", "--verbose",
        "--restricted", "--setting-sources", "", "--disable-slash-commands", "--no-session-persistence",
        "--strict-mcp-config", "--mcp-config", json.dumps({"mcpServers": servers}),
        "--tools", BUILTIN_TOOLS,
        "--allowedTools", BUILTIN_TOOLS + ("" if arm == "baseline" else ",mcp__relith"),
    ]
    return argv


def session(work, name, arm, prompt, env):
    log = work / "runs" / f"{name}.jsonl"
    log.parent.mkdir(exist_ok=True)
    argv = command(work, name, arm, prompt)
    with log.open("x") as out, log.with_suffix(".stderr").open("w") as err:
        try:
            subprocess.run(argv, cwd=work / "restic", env=env, stdin=subprocess.DEVNULL, stdout=out, stderr=err, timeout=SESSION_TIMEOUT)
        except subprocess.TimeoutExpired:
            print(f"{name}: timed out", file=sys.stderr)
    return log


def preflight(work):
    """Send each arm's first request to a local stub that refuses it, and describe it."""
    bodies = []

    class Stub(BaseHTTPRequestHandler):
        def do_POST(self):
            bodies.append(self.rfile.read(int(self.headers.get("Content-Length", 0))).decode())
            answer = b'{"type":"error","error":{"type":"invalid_request_error","message":"preflight"}}'
            self.send_response(400)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(answer)))
            self.end_headers()
            self.wfile.write(answer)

        def log_message(self, *args):
            pass

    server = HTTPServer(("127.0.0.1", 0), Stub)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    stub = {"ANTHROPIC_BASE_URL": f"http://127.0.0.1:{server.server_port}", "ANTHROPIC_API_KEY": "preflight"}
    for arm in ARMS:
        bodies.clear()
        log = session(work, f"preflight-{arm}-{time.time_ns()}", arm, "preflight", child_env(**stub, **arm_env(arm)))
        start = next(e for e in read_events(log) if e.get("subtype") == "init")
        print(arm, json.dumps({key: start.get(key) for key in ("model", "tools", "mcp_servers", "plugins", "skills", "agents", "memory_paths")}, indent=1))
        for body in bodies:
            request = json.loads(body)
            print(" request:", len(body), "bytes, tools", [t.get("name") for t in request.get("tools", [])])
        (log.with_suffix(".requests.json")).write_text(json.dumps([json.loads(b) for b in bodies], indent=1))
    server.shutdown()


def run(work, only):
    """Launch missing sessions, pairs of arms side by side, never more than MAX_SESSIONS in all."""
    ledger = work / "sessions.txt"
    lock = threading.Lock()
    names = [(f"{task}-{rep}-{arm}", task, arm) for rep, arms in ROUNDS.items() for task in TASKS for arm in arms]
    if only:
        names = [entry for entry in names if entry[0] in only]

    def launch(entry):
        name, task, arm = entry
        with lock:
            launched = ledger.read_text().split() if ledger.exists() else []
            if name in launched:
                return
            if len(launched) >= MAX_SESSIONS:
                sys.exit("session budget is used up")
            ledger.write_text("\n".join([*launched, name]) + "\n")
        log = session(work, name, arm, TASKS[task]["prompt"], child_env(**arm_env(arm)))
        print(name, "done" if measure(read_events(log))["finished"] else "DID NOT FINISH", flush=True)

    with ThreadPoolExecutor(4) as pool:
        list(pool.map(launch, names))


def read_events(path):
    return [json.loads(line) for line in Path(path).read_text().splitlines() if line.strip()]


def result_size(content):
    if isinstance(content, list):
        return sum(len(part.get("text", "")) for part in content if isinstance(part, dict))
    return len(content or "")


def measure(events):
    """Totals come from the result event; assistant events repeat usage per content block."""
    calls, results = {}, {}
    final = {}
    for event in events:
        if event.get("type") == "result":
            final = event
        content = (event.get("message") or {}).get("content")
        for part in content if isinstance(content, list) else []:
            if part.get("type") == "tool_use":
                calls[part["id"]] = part
            elif part.get("type") == "tool_result":
                results[part["tool_use_id"]] = part
    usage = final.get("usage") or {}
    seen = Counter(json.dumps([c["name"], c["input"]], sort_keys=True) for c in calls.values())
    sizes = Counter()
    for key, call in calls.items():
        sizes[call["name"]] += result_size(results.get(key, {}).get("content"))
    return {
        "finished": final.get("subtype") == "success" and not final.get("is_error"),
        "input": usage.get("input_tokens", 0),
        "cache_write": usage.get("cache_creation_input_tokens", 0),
        "cache_read": usage.get("cache_read_input_tokens", 0),
        "output": usage.get("output_tokens", 0),
        "cost_usd": final.get("total_cost_usd"),
        "turns": final.get("num_turns"),
        "seconds": round(final.get("duration_ms", 0) / 1000, 1),
        "calls": dict(Counter(c["name"] for c in calls.values()).most_common()),
        "result_chars": dict(sizes.most_common()),
        "failed_calls": sum(bool(r.get("is_error")) for r in results.values()),
        "repeated_calls": sum(n - 1 for n in seen.values()),
        "denied": len(final.get("permission_denials") or []),
        "answer": final.get("result") or "",
    }


def matched(task, answer):
    return [f["id"] for f in task["facts"] if f["pattern"] and re.search(f["pattern"], answer)]


def finished_runs(work):
    for name in (work / "sessions.txt").read_text().split():
        task, rep, arm = name.split("-")
        yield name, task, int(rep), arm, measure(read_events(work / "runs" / f"{name}.jsonl"))


def answers(work):
    """Print answers in an order and under labels that do not give the arm away."""
    runs = [(hashlib.sha256(m["answer"].encode()).hexdigest()[:6], task, m) for _, task, _, _, m in finished_runs(work)]
    for label, task, m in sorted(runs, key=lambda r: (r[1], r[0])):
        print(f"\n######## {task} {label}\npattern matches: {matched(TASKS[task], m['answer'])}\n\n{m['answer']}")


def report(work):
    rows = []
    for name, task, rep, arm, m in finished_runs(work):
        answer = m.pop("answer")
        label = hashlib.sha256(answer.encode()).hexdigest()[:6]
        rows.append({"session": name, "label": label, **m, "pattern_matches": len(matched(TASKS[task], answer)), "answer_chars": len(answer)})
    print(json.dumps(rows, indent=1))


def selftest():
    use = {"type": "tool_use", "id": "a", "name": "Read", "input": {"file_path": "x"}}
    events = [
        {"type": "assistant", "message": {"content": [use], "usage": {"output_tokens": 9}}},
        {"type": "assistant", "message": {"content": [use], "usage": {"output_tokens": 9}}},
        {"type": "user", "message": {"content": [{"type": "tool_result", "tool_use_id": "a", "content": [{"type": "text", "text": "abc"}]}]}},
        {"type": "assistant", "message": {"content": [{**use, "id": "b"}]}},
        {"type": "user", "message": {"content": [{"type": "tool_result", "tool_use_id": "b", "content": "no", "is_error": True}]}},
        {"type": "result", "subtype": "success", "usage": {"output_tokens": 10}, "num_turns": 3, "result": "LoadRaw in raw.go"},
    ]
    m = measure(events)
    assert m["calls"] == {"Read": 2} and m["result_chars"] == {"Read": 5}
    assert m["output"] == 10 and m["failed_calls"] == 1 and m["repeated_calls"] == 1 and m["finished"]
    assert matched(TASKS["callers"], m["answer"]) == ["function"]
    assert not measure([])["finished"]
    print("ok")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--work", type=Path)
    parser.add_argument("action", choices=("prepare", "preflight", "run", "answers", "report", "selftest"))
    parser.add_argument("sessions", nargs="*", help="limit run to these, for example callers-1-relith")
    args = parser.parse_args()
    if args.action == "selftest":
        return selftest()
    if not args.work:
        parser.error("--work is required")
    work = args.work.resolve()
    work.mkdir(parents=True, exist_ok=True)
    if args.action == "run":
        run(work, args.sessions)
    else:
        globals()[args.action](work)


if __name__ == "__main__":
    main()
