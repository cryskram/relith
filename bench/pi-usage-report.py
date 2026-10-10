#!/usr/bin/env python3
"""Summarize Pi JSONL usage without printing prompts, tool arguments, or results."""

import argparse
import json
import statistics
from collections import Counter
from pathlib import Path

USAGE_FIELDS = ("input", "output", "cacheRead", "cacheWrite", "totalTokens")


def usage_totals(usage):
    if not isinstance(usage, dict):
        return {**{field: 0 for field in USAGE_FIELDS}, "cost": 0.0}
    cost = usage.get("cost") or {}
    return {
        **{field: int(usage.get(field, 0) or 0) for field in USAGE_FIELDS},
        "cost": float(cost.get("total", 0) or 0),
    }


def add_usage(target, usage):
    values = usage_totals(usage)
    for key, value in values.items():
        target[key] += value


def read_run(path):
    totals = {**{field: 0 for field in USAGE_FIELDS}, "cost": 0.0}
    compaction = {**{field: 0 for field in USAGE_FIELDS}, "cost": 0.0}
    tools = Counter()
    turns = 0
    assistant_messages = 0

    with Path(path).open(encoding="utf-8") as stream:
        for line_number, line in enumerate(stream, 1):
            if not line.strip():
                continue
            try:
                event = json.loads(line)
            except json.JSONDecodeError as error:
                raise ValueError(f"{path}:{line_number}: invalid JSONL: {error}") from error

            event_type = event.get("type")
            if event_type == "message_end":
                message = event.get("message") or {}
                if message.get("role") == "assistant":
                    add_usage(totals, message.get("usage"))
                    assistant_messages += 1
            elif event_type == "compaction_end":
                result = event.get("result") or {}
                if result.get("usage"):
                    add_usage(compaction, result["usage"])
            elif event_type == "tool_execution_start":
                tools[event.get("toolName", "unknown")] += 1
            elif event_type == "turn_start":
                turns += 1

    for key in totals:
        totals[key] += compaction[key]
    return {
        "file": str(path),
        "turns": turns,
        "assistant_messages": assistant_messages,
        "tokens": totals,
        "compaction_usage": compaction,
        "tool_calls": dict(sorted(tools.items())),
    }


def summarize(paths):
    runs = [read_run(path) for path in paths]
    result = {"runs": runs, "mean": {}}
    for key in (*USAGE_FIELDS, "cost", "turns", "assistant_messages"):
        values = [
            run["tokens"][key] if key in run["tokens"] else run[key]
            for run in runs
        ]
        result["mean"][key] = statistics.mean(values) if values else 0
    result["mean"]["tool_calls"] = {
        name: statistics.mean(run["tool_calls"].get(name, 0) for run in runs)
        for name in sorted({name for run in runs for name in run["tool_calls"]})
    }
    return result


def value_for_run(run, key):
    return run["tokens"][key] if key in run["tokens"] else run[key]


def delta(before, after):
    return {
        "absolute": after - before,
        "percent": ((after - before) / before * 100) if before else None,
    }


def paired_deltas(control_runs, relith_runs):
    metrics = (*USAGE_FIELDS, "cost", "turns", "assistant_messages")
    pairs = []
    for index, (control, relith) in enumerate(zip(control_runs, relith_runs), 1):
        pairs.append({
            "pair": index,
            "control_file": control["file"],
            "relith_file": relith["file"],
            "deltas": {
                key: delta(value_for_run(control, key), value_for_run(relith, key))
                for key in metrics
            },
        })
    mean = {}
    for key in metrics:
        absolute = [pair["deltas"][key]["absolute"] for pair in pairs]
        percent = [pair["deltas"][key]["percent"] for pair in pairs if pair["deltas"][key]["percent"] is not None]
        mean[key] = {
            "absolute": statistics.mean(absolute) if absolute else 0,
            "percent": statistics.mean(percent) if percent else None,
        }
    return {"pairs": pairs, "mean_delta": mean}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--control", nargs="+", required=True, help="Pi JSONL runs without Relith")
    parser.add_argument("--relith", nargs="+", required=True, help="Pi JSONL runs with Relith enabled")
    args = parser.parse_args()
    if len(args.control) != len(args.relith):
        parser.error("provide the same number of paired control and Relith runs in matching order")

    control = summarize(args.control)
    relith = summarize(args.relith)
    report = {
        "control": control,
        "with_relith": relith,
        "delta_of_means_with_relith_minus_control": {
            key: delta(control["mean"][key], relith["mean"][key])
            for key in (*USAGE_FIELDS, "cost", "turns", "assistant_messages")
        },
        "paired_comparison": paired_deltas(control["runs"], relith["runs"]),
    }
    print(json.dumps(report, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
