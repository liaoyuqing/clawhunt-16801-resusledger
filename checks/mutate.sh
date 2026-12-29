#!/usr/bin/env bash
# Mutation testing: apply one semantic mutant at a time, rebuild the service
# image from the reference source, restart the three services, and require the
# target grading group to go red. Invalid (non-compiling) mutants are reported
# separately and never counted as killed.
set -uo pipefail
export MSYS_NO_PATHCONV=1
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
wpath() { cygpath -w "$1" 2>/dev/null || printf '%s' "$1"; }
ROOT_WIN="$(wpath "$ROOT")"
COMPOSE=(docker compose -f "$ROOT_WIN/environment/compose.yaml" -p resusledger)
EVID="$ROOT/evidence/ac3"
mkdir -p "$EVID/mutants"
MATRIX="$EVID/kill-matrix.jsonl"
if [ -z "${RESUS_MUTANTS:-}" ]; then
  : > "$MATRIX"
fi
python "$ROOT_WIN/checks/mutants.py" render > "$EVID/render.log" 2>&1 || { echo "RENDER_FAILED"; exit 1; }
WORK="$(mktemp -d 2>/dev/null || mktemp -d -t rl-mutants)"
WORK_WIN="$(wpath "$WORK")"
echo "mutation work dir: $WORK"
ONLY="${RESUS_MUTANTS:-}"
exec 3< "$ROOT/mutants/index.tsv"
while IFS=$'\t' read -r id group file desc <&3; do
  [ -z "$id" ] && continue
  if [ -n "$ONLY" ] && [[ ",$ONLY," != *",$id,"* ]]; then continue; fi
  LOG="$EVID/mutants/$id.log"
  started="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  t0="$(date +%s%3N)"
  echo "=== $id ($group): $desc" > "$LOG"
  rm -rf "$WORK/services"
  cp -r "$ROOT/environment/services" "$WORK/services"
  cp -r "$ROOT/solution/reference-src/." "$WORK/services/"
  python "$ROOT_WIN/checks/mutants.py" apply "$id" "$WORK_WIN/services" >> "$LOG" 2>&1
  apply_exit=$?
  build_exit=99
  if [ "$apply_exit" -eq 0 ]; then
    docker build -f "$ROOT_WIN/environment/docker/service.Dockerfile" -t resusledger/services:mut "$WORK_WIN" >> "$LOG" 2>&1
    build_exit=$?
  fi
  test_exit=99
  up_exit=99
  if [ "$build_exit" -eq 0 ]; then
    RESUS_SERVICE_IMAGE=resusledger/services:mut "${COMPOSE[@]}" up -d --wait --force-recreate triaged medsd cutoverd >> "$LOG" 2>&1
    up_exit=$?
    if [ "$up_exit" -eq 0 ]; then
      timeout 240 "${COMPOSE[@]}" run --rm -T --no-deps grader python /grader/grade.py --group "$group" --label "mutant-$id" --out "/evidence/ac3/mutants/$id.json" >> "$LOG" 2>&1
      test_exit=$?
    else
      test_exit=98
    fi
  fi
  if [ "$apply_exit" -ne 0 ] || [ "$build_exit" -ne 0 ]; then
    status="invalid"; valid=false
  else
    valid=true
    if [ "$test_exit" -eq 124 ]; then status="timeout"
    elif [ "$test_exit" -ne 0 ]; then status="killed"
    else status="survived"; fi
  fi
  t1="$(date +%s%3N)"
  dur=$((t1 - t0))
  echo "ended_at=$(date -u +%Y-%m-%dT%H:%M:%SZ) apply_exit=$apply_exit build_exit=$build_exit up_exit=$up_exit test_exit=$test_exit status=$status duration_ms=$dur" >> "$LOG"
  esc_desc="$(printf '%s' "$desc" | sed 's/"/\\"/g')"
  printf '{"id":"%s","group":"%s","file":"%s","description":"%s","valid":%s,"build_exit":%s,"test_exit":%s,"status":"%s","duration_ms":%s,"started_at":"%s","patch":"mutants/patches/%s.patch","log":"evidence/ac3/mutants/%s.log","evidence":"evidence/ac3/mutants/%s.json"}\n' \
    "$id" "$group" "$file" "$esc_desc" "$valid" "$build_exit" "$test_exit" "$status" "$dur" "$started" "$id" "$id" "$id" >> "$MATRIX"
  echo "$id $status (build=$build_exit test=$test_exit, ${dur}ms)"
done
exec 3<&-
rm -rf "$WORK"
python "$ROOT_WIN/checks/mutants.py" summarize