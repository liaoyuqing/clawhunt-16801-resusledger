#!/usr/bin/env bash
# Grade the reference solution (12/12) and the starter skeleton (0/12).
# Usage:
#   bash checks/grade.sh              # both targets
#   RESUS_ONLY=ref bash checks/grade.sh
#   RESUS_ONLY=empty bash checks/grade.sh
set -uo pipefail
# Git Bash on Windows would otherwise rewrite container paths such as /grader.
export MSYS_NO_PATHCONV=1
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
ROOT_WIN="$(cygpath -w "$ROOT" 2>/dev/null || printf '%s' "$ROOT")"
COMPOSE=(docker compose -f "$ROOT_WIN/environment/compose.yaml" -p resusledger)
mkdir -p "$ROOT/evidence/ac2"

run_grader() {
  "${COMPOSE[@]}" run --rm -T --no-deps grader python /grader/grade.py "$@"
}

run_target() {
  local label="$1" image="$2"
  echo "== grading target: $label (image $image)"
  RESUS_SERVICE_IMAGE="$image" "${COMPOSE[@]}" up -d --wait --force-recreate triaged medsd cutoverd >/dev/null || return 1
  run_grader --label "$label" --out "/evidence/ac2/grade-$label.json" || true
}

MODE="${RESUS_ONLY:-both}"
if [ "$MODE" = "both" ] || [ "$MODE" = "ref" ]; then
  run_target ref resusledger/services:ref
fi
if [ "$MODE" = "both" ] || [ "$MODE" = "empty" ]; then
  run_target empty resusledger/services:skeleton
fi
# Leave the environment in its default starter (skeleton) state.
RESUS_SERVICE_IMAGE=resusledger/services:skeleton "${COMPOSE[@]}" up -d --wait --force-recreate triaged medsd cutoverd >/dev/null 2>&1 || true

run_grader --summary /evidence/ac2/grade-ref.json /evidence/ac2/grade-empty.json --out /evidence/ac2/grade.json
