#!/usr/bin/env bash
# Harbor verifier entry: build/restart the candidate services, then run all 12 groups.
# The candidate image is selected with RESUS_SERVICE_IMAGE (default: the reference image,
# which must exist locally; use resusledger/services:skeleton to score the empty starter).
set -uo pipefail
export MSYS_NO_PATHCONV=1
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
ROOT_WIN="$(cygpath -w "$ROOT" 2>/dev/null || printf '%s' "$ROOT")"
COMPOSE=(docker compose -f "$ROOT_WIN/environment/compose.yaml" -p resusledger)
IMAGE="${RESUS_SERVICE_IMAGE:-resusledger/services:ref}"
mkdir -p "$ROOT/evidence/ac2"
RESUS_SERVICE_IMAGE="$IMAGE" "${COMPOSE[@]}" up -d --wait --force-recreate triaged medsd cutoverd >/dev/null || exit 1
"${COMPOSE[@]}" run --rm -T --no-deps grader python /grader/grade.py --label candidate --out /evidence/ac2/grade-candidate.json
