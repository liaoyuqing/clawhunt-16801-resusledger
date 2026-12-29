#!/usr/bin/env python3
"""Validate the 8-node milestone DAG and its checkpoints; write evidence/ac4/dag.json."""
import hashlib
import json
import os
import sys
from datetime import datetime

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
NODES = ["M0", "M1A", "M1B", "M1C", "M2A", "M2B", "M3A", "M3B"]
EDGES = [
    ("M0", "M1A"), ("M0", "M1B"), ("M0", "M1C"),
    ("M1A", "M2A"), ("M1B", "M2A"), ("M1C", "M2A"),
    ("M1A", "M2B"), ("M1B", "M2B"), ("M1C", "M2B"),
    ("M2A", "M3A"), ("M2B", "M3A"), ("M2B", "M3B"), ("M3A", "M3B"),
]


TEXT_EXT = {".json", ".jsonl", ".md", ".txt", ".go", ".py", ".sh", ".sql", ".yaml", ".yml", ".mmd", ".toml", ".patch", ".log"}


def sha256_file(path):
    """SHA-256 of the repository text form: text files normalise CRLF to LF before
    hashing so a Windows CRLF worktree and a fresh LF clone agree; binary files
    are hashed as-is."""
    h = hashlib.sha256()
    with open(path, "rb") as f:
        data = f.read()
    if os.path.splitext(path)[1].lower() in TEXT_EXT:
        data = data.replace(b"\r\n", b"\n")
    h.update(data)
    return h.hexdigest()


def has_cycle(nodes, edges):
    graph = {n: [] for n in nodes}
    indeg = {n: 0 for n in nodes}
    for a, b in edges:
        graph[a].append(b)
        indeg[b] += 1
    queue = [n for n in nodes if indeg[n] == 0]
    seen = 0
    while queue:
        n = queue.pop()
        seen += 1
        for m in graph[n]:
            indeg[m] -= 1
            if indeg[m] == 0:
                queue.append(m)
    return seen != len(nodes)


def main():
    errors = []
    deps = open(os.path.join(ROOT, "plan", "deps.mmd"), encoding="utf-8").read()
    for node in NODES:
        if node not in deps:
            errors.append("node %s missing from deps.mmd" % node)
    for a, b in EDGES:
        if a + " --> " + b not in deps and a + "--> " + b not in deps:
            errors.append("edge %s -> %s missing from deps.mmd" % (a, b))
    cycles = 1 if has_cycle(NODES, EDGES) else 0
    if cycles:
        errors.append("dependency graph contains a cycle")

    cp_path = os.path.join(ROOT, "plan", "checkpoints.jsonl")
    checkpoints = {}
    if not os.path.exists(cp_path):
        errors.append("plan/checkpoints.jsonl is missing")
    else:
        for line in open(cp_path, encoding="utf-8"):
            line = line.strip()
            if not line:
                continue
            try:
                row = json.loads(line)
            except ValueError as e:
                errors.append("invalid checkpoint JSON: %s" % e)
                continue
            node = row.get("node")
            if node in checkpoints:
                errors.append("duplicate checkpoint for %s" % node)
            checkpoints[node] = row

    for node in NODES:
        row = checkpoints.get(node)
        if row is None:
            errors.append("missing checkpoint for %s" % node)
            continue
        for field in ("sha256", "started_at", "ended_at", "wait_ms", "tokens_in", "tokens_out", "exit_code", "artifact", "token_source"):
            if field not in row:
                errors.append("%s checkpoint lacks %s" % (node, field))
        if len(str(row.get("sha256", ""))) != 64:
            errors.append("%s sha256 is not a 64-hex digest" % node)
        try:
            started = datetime.fromisoformat(str(row["started_at"]).replace("Z", "+00:00"))
            ended = datetime.fromisoformat(str(row["ended_at"]).replace("Z", "+00:00"))
            if ended < started:
                errors.append("%s ends before it starts" % node)
        except Exception as e:
            errors.append("%s has invalid UTC timestamps: %s" % (node, e))
        if not isinstance(row.get("wait_ms"), (int, float)) or row.get("wait_ms") < 0:
            errors.append("%s wait_ms must be a non-negative number" % node)
        for t in ("tokens_in", "tokens_out"):
            if not isinstance(row.get(t), (int, float)) or row.get(t) < 0:
                errors.append("%s %s must be a non-negative number" % (node, t))
        if not isinstance(row.get("exit_code"), int):
            errors.append("%s exit_code must be an integer" % node)
        if row.get("exit_code") != 0:
            errors.append("%s checkpoint exit_code is not 0" % node)
        artifact = os.path.join(ROOT, row.get("artifact", ""))
        if not os.path.isfile(artifact):
            errors.append("%s artifact not found: %s" % (node, row.get("artifact")))
        elif sha256_file(artifact) != row.get("sha256"):
            errors.append("%s digest does not match %s" % (node, row.get("artifact")))
        ev = os.path.join(ROOT, str(row.get("evidence", "")))
        if not os.path.isfile(ev):
            errors.append("%s evidence file not found: %s" % (node, row.get("evidence")))

    result = {
        "nodes": NODES,
        "edges": [list(e) for e in EDGES],
        "node_count": len(NODES),
        "edge_count": len(EDGES),
        "checkpoint_count": sum(1 for n in NODES if n in checkpoints),
        "cycles": cycles,
        "errors": errors,
        "ok": not errors,
    }
    os.makedirs(os.path.join(ROOT, "evidence", "ac4"), exist_ok=True)
    with open(os.path.join(ROOT, "evidence", "ac4", "dag.json"), "w", encoding="utf-8") as f:
        json.dump(result, f, indent=2)
    if errors:
        print("DAG_FAIL errors=%d" % len(errors))
        for e in errors:
            print(" - " + e)
        sys.exit(1)
    print("DAG_OK nodes=%d checkpoints=%d/%d cycles=0" % (len(NODES), len(checkpoints), len(NODES)))


if __name__ == "__main__":
    main()