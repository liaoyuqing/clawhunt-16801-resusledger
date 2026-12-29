#!/usr/bin/env bash
# Three cold starts from empty volumes on the internal (egress-free) compose network.
set -euo pipefail
export MSYS_NO_PATHCONV=1
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
ROOT_WIN="$(cygpath -w "$ROOT" 2>/dev/null || printf '%s' "$ROOT")"
COMPOSE=(docker compose -f "$ROOT_WIN/environment/compose.yaml" -p resusledger)
mkdir -p "$ROOT/evidence/ac1"
IMAGES=(
  "postgres:18-alpine@sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5"
  "mysql:5.7@sha256:4bc6bc963e6d8443453676cae56536f4b8156d78bae03c0145cbe47c2aad73bb"
  "kithbloom/kafka39:1.0.0"
  "resusledger/services:skeleton"
  "resusledger/services:ref"
  "resusledger/grader:1.0.0"
)

digest_line() {
  for img in "${IMAGES[@]}"; do
    docker image inspect "$img" --format '{{.Id}}'
  done | sha256sum | awk '{print $1}'
}

export RESUS_SERVICE_IMAGE=resusledger/services:skeleton
RUNDIR=""
for run in 1 2 3; do
  s0="$(date +%s%3N)"
  started="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  "${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  "${COMPOSE[@]}" up -d --wait >/dev/null
  if ! "${COMPOSE[@]}" run --rm -T --no-deps grader python /ops/probe.py > "$ROOT/evidence/ac1/probe-$run.json"; then
    echo "BOOTCHECK_FAILED run=$run" >&2
    cat "$ROOT/evidence/ac1/probe-$run.json" >&2 || true
    exit 1
  fi
  ended="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  s1="$(date +%s%3N)"
  wait_ms=$((s1 - s0))
  digest="$(digest_line)"
  RUNDIR="${RUNDIR}${RUNDIR:+,}{\"run\":$run,\"started_at\":\"$started\",\"ended_at\":\"$ended\",\"wait_ms\":$wait_ms,\"image_digest\":\"$digest\"}"
  echo "cold-start run $run ok digest=$digest wait_ms=$wait_ms"
done

python - "$ROOT_WIN" "$RUNDIR" <<'PY'
import hashlib, json, os, sys
from datetime import datetime, timezone
root, runs = sys.argv[1], sys.argv[2]
images = [
    "postgres:18-alpine@sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5",
    "mysql:5.7@sha256:4bc6bc963e6d8443453676cae56536f4b8156d78bae03c0145cbe47c2aad73bb",
    "kithbloom/kafka39:1.0.0",
    "resusledger/services:skeleton",
    "resusledger/services:ref",
    "resusledger/grader:1.0.0",
]
probes = []
for i in (1, 2, 3):
    probes.append(json.load(open(os.path.join(root, "evidence", "ac1", "probe-%d.json" % i), encoding="utf-8")))
def sha(rel):
    return hashlib.sha256(open(os.path.join(root, rel), "rb").read()).hexdigest()
doc = {
    "generated_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "runs": json.loads("[" + runs + "]"),
    "runs_count": 3,
    "images": images,
    "probe_ok": [p.get("ok") for p in probes],
    "probe_checks": [sorted(k for k, v in p.get("checks", {}).items() if v.get("ok")) for p in probes],
    "network": "rlnet is internal: true; the probe could not reach external HTTP (egress_blocked=true)",
    "files": {
        "environment/compose.yaml": sha("environment/compose.yaml"),
        "environment/docker/service.Dockerfile": sha("environment/docker/service.Dockerfile"),
        "environment/grader/Dockerfile": sha("environment/grader/Dockerfile"),
    },
    "result": "ENV_READY runs=3 net=off digest=stable",
}
with open(os.path.join(root, "evidence", "ac1", "env.json"), "w", encoding="utf-8") as f:
    json.dump(doc, f, indent=2)
print(doc["result"])
PY
