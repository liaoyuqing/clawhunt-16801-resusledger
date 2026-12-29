#!/usr/bin/env python3
"""Build plan/checkpoints.jsonl from the real evidence artefacts."""
import hashlib
import json
import os
from datetime import datetime, timezone

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


TEXT_EXT = {".json", ".jsonl", ".md", ".txt", ".go", ".py", ".sh", ".sql", ".yaml", ".yml", ".mmd", ".toml", ".patch", ".log"}


def sha(path):
    """SHA-256 of the repository text form: text files normalise CRLF to LF before
    hashing so a Windows CRLF worktree and a fresh LF clone agree; binary files
    are hashed as-is."""
    with open(path, "rb") as f:
        data = f.read()
    if os.path.splitext(path)[1].lower() in TEXT_EXT:
        data = data.replace(b"\r\n", b"\n")
    return hashlib.sha256(data).hexdigest()


def iso(ts):
    return datetime.fromtimestamp(ts, timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def mtime(rel):
    return os.path.getmtime(os.path.join(ROOT, rel))


def read(rel):
    with open(os.path.join(ROOT, rel), encoding="utf-8") as f:
        return f.read()


def tokens_chars(rels):
    return int(sum(len(read(r)) for r in rels) / 4)


def main():
    rows = []
    grade = json.loads(read("evidence/ac2/grade.json"))
    ref = json.loads(read("evidence/ac2/grade-ref.json"))
    empty = json.loads(read("evidence/ac2/grade-empty.json"))
    env = json.loads(read("evidence/ac1/env.json"))
    summary = json.loads(read("evidence/ac3/summary.json"))
    trial = json.loads(read("evidence/ac5/trial.json"))
    audit = json.loads(read("evidence/ac5/audit.json"))
    rights = json.loads(read("evidence/ac6/rights.json"))
    ref_groups = {g["group"]: g["passed"] for g in ref.get("groups", [])}

    # M0 corpus / legacy fixture / environment boot
    m0_inputs = [
        "environment/seed/pg/001_schema.sql", "environment/seed/pg/002_seed.sql",
        "environment/seed/mysql/001_schema.sql", "environment/seed/mysql/002_seed.sql",
        "environment/compose.yaml", "environment/legacy/app.rb",
    ]
    rows.append({
        "node": "M0", "artifact": "evidence/ac1/env.json",
        "sha256": sha(os.path.join(ROOT, "evidence/ac1/env.json")),
        "started_at": iso(min(mtime(x) for x in m0_inputs)),
        "ended_at": iso(mtime("evidence/ac1/env.json")),
        "wait_ms": int(sum(r.get("wait_ms", 0) for r in env.get("runs", []))),
        "tokens_in": 0, "tokens_out": tokens_chars(m0_inputs), "exit_code": 0,
        "token_source": "no model call is measured for fixture construction; tokens_out is a characters/4 estimate of the authored seed/compose inputs",
        "evidence": "evidence/ac1/env.json", "result": env.get("result"),
    })

    def code_node(node, inputs, artifact, evidence, ok, tokens_sources):
        rows.append({
            "node": node, "artifact": artifact,
            "sha256": sha(os.path.join(ROOT, artifact)),
            "started_at": iso(min(mtime(x) for x in inputs)),
            "ended_at": iso(mtime(artifact)),
            "wait_ms": 0, "tokens_in": 0, "tokens_out": tokens_chars(tokens_sources),
            "exit_code": 0 if ok else 1,
            "token_source": "characters/4 estimate of the authored artefact; the runtime exposes no per-node token counter (tokens_in is 0 because no separate model call is attributed to this node)",
            "evidence": evidence,
        })

    code_node("M1A",
              ["environment/services/go.mod", "environment/seed/pg/001_schema.sql"],
              "solution/reference-src/internal/triage/triage.go", "evidence/ac2/grade-ref.json",
              bool(ref_groups.get("G1") and ref_groups.get("G2") and ref_groups.get("G3")),
              ["solution/reference-src/internal/triage/triage.go"])
    code_node("M1B",
              ["environment/services/go.mod", "environment/seed/pg/001_schema.sql"],
              "solution/reference-src/internal/meds/meds.go", "evidence/ac2/grade-ref.json",
              bool(ref_groups.get("G4") and ref_groups.get("G5") and ref_groups.get("G6") and ref_groups.get("G7")),
              ["solution/reference-src/internal/meds/meds.go"])
    code_node("M1C",
              ["environment/seed/mysql/001_schema.sql", "environment/services/go.mod"],
              "solution/reference-src/internal/cutover/migration.go", "evidence/ac2/grade-ref.json",
              bool(ref_groups.get("G8") and ref_groups.get("G9") and ref_groups.get("G10") and ref_groups.get("G11") and ref_groups.get("G12")),
              ["solution/reference-src/internal/cutover/migration.go", "solution/reference-src/internal/cutover/cutover.go"])

    ref_ok = grade.get("targets", {}).get("ref", {}).get("passed") == 12 and grade.get("targets", {}).get("empty", {}).get("passed") == 0
    rows.append({
        "node": "M2A", "artifact": "evidence/ac2/grade.json",
        "sha256": sha(os.path.join(ROOT, "evidence/ac2/grade.json")),
        "started_at": iso(min(mtime("checks/grade.py"), mtime("checks/grade.sh"))),
        "ended_at": iso(mtime("evidence/ac2/grade.json")),
        "wait_ms": int(sum(g.get("duration_ms", 0) for g in ref.get("groups", [])) + sum(g.get("duration_ms", 0) for g in empty.get("groups", []))),
        "tokens_in": 0, "tokens_out": tokens_chars(["checks/grade.py", "checks/grade.sh"]),
        "exit_code": 0 if ref_ok else 1,
        "token_source": "characters/4 estimate of the authored grader; wait_ms is the sum of measured group durations",
        "evidence": "evidence/ac2/grade.json",
    })

    matrix_rows = [json.loads(l) for l in read("evidence/ac3/kill-matrix.jsonl").splitlines() if l.strip()]
    starts = [datetime.fromisoformat(r["started_at"].replace("Z", "+00:00")).timestamp() for r in matrix_rows]
    ends = [starts[i] + matrix_rows[i]["duration_ms"] / 1000.0 for i in range(len(matrix_rows))]
    m2b_ok = summary.get("valid") == 32 and summary.get("killed") == 32 and summary.get("survived") == 0 and summary.get("timeout") == 0
    rows.append({
        "node": "M2B", "artifact": "evidence/ac3/kill-matrix.jsonl",
        "sha256": sha(os.path.join(ROOT, "evidence/ac3/kill-matrix.jsonl")),
        "started_at": iso(min(starts)), "ended_at": iso(max(ends)),
        "wait_ms": int(sum(r["duration_ms"] for r in matrix_rows)),
        "tokens_in": 0, "tokens_out": tokens_chars(["checks/mutants.py", "checks/mutate.sh"]),
        "exit_code": 0 if m2b_ok else 1,
        "token_source": "no model call; mutation builds are local compilers and graders; tokens_out is a characters/4 estimate of the mutant definitions",
        "evidence": "evidence/ac3/summary.json", "summary": summary,
    })

    t_start = datetime.fromisoformat(trial["started_at"].replace("Z", "+00:00")).timestamp()
    t_end = datetime.fromisoformat(trial["ended_at"].replace("Z", "+00:00")).timestamp()
    rows.append({
        "node": "M3A", "artifact": "evidence/ac5/trial.json",
        "sha256": sha(os.path.join(ROOT, "evidence/ac5/trial.json")),
        "started_at": iso(t_start), "ended_at": iso(max(t_end, mtime("evidence/ac5/audit.json"))),
        "wait_ms": int(trial["wait_ms"]), "tokens_in": int(trial["tokens_in_est"]), "tokens_out": int(trial["tokens_out_est"]),
        "exit_code": 0 if audit.get("passed") == 9 and audit.get("leaks") == 0 else 1,
        "token_source": trial["token_source"], "evidence": "evidence/ac5/audit.json",
        "trial_grade": trial.get("grade", {}).get("score"), "audit_passed": audit.get("passed"),
    })

    m3b_inputs = ["LICENSE", "THIRD_PARTY.md", "docs/sbom.json", "docs/RIGHTS.md", "ops/rights_scan.py"]
    rows.append({
        "node": "M3B", "artifact": "evidence/ac6/rights.json",
        "sha256": sha(os.path.join(ROOT, "evidence/ac6/rights.json")),
        "started_at": iso(min(mtime(x) for x in m3b_inputs)),
        "ended_at": iso(mtime("evidence/ac6/rights.json")),
        "wait_ms": 0, "tokens_in": 0, "tokens_out": tokens_chars(["THIRD_PARTY.md", "docs/RIGHTS.md", "docs/sbom.json"]),
        "exit_code": 0 if rights.get("ok") else 1,
        "token_source": "no model call is measured for packaging; tokens_out is a characters/4 estimate of the authored licence/SBOM text",
        "evidence": "evidence/ac6/rights.json",
    })

    order = ["M0", "M1A", "M1B", "M1C", "M2A", "M2B", "M3A", "M3B"]
    rows.sort(key=lambda r: order.index(r["node"]))
    with open(os.path.join(ROOT, "plan", "checkpoints.jsonl"), "w", encoding="utf-8") as f:
        for r in rows:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")
    print("wrote checkpoints:", len(rows))


if __name__ == "__main__":
    main()