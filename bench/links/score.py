#!/usr/bin/env python3
"""Compare the links of a Relith index with those a compiler reports.

usage: score.py RELITH_DB TRUTH_TSV

TRUTH_TSV has a line "file<TAB>" for every file and "file<TAB>target" for every
file it calls. Links to files that are not in it are left out.
"""
import sqlite3
import sys

database, truth_file = sys.argv[1:3]
truth = {}
with open(truth_file) as lines:
    for line in lines:
        source, target = line.rstrip("\n").split("\t")
        truth.setdefault(source, set())
        if target:
            truth[source].add(target)
real = {(a, b) for a, targets in truth.items() for b in targets if b in truth}
links = {"references": set(), "imports": set()}
for kind, a, b in sqlite3.connect(database).execute("""
        SELECT kind, a.path, b.path FROM graph_edges e
        JOIN documents a ON a.id = e.source_doc_id JOIN documents b ON b.id = e.target_doc_id"""):
    if a in truth and b in truth:
        links[kind].add((a, b))
calls = links["references"]
found = real & (calls | links["imports"])
print(f"{len(calls)} call links, {100 * len(calls - real) / max(len(calls), 1):.0f} % wrong; "
      f"{100 * len(found) / max(len(real), 1):.0f} % of {len(real)} real ones found")
