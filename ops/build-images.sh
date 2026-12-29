#!/usr/bin/env bash
# Build every local image needed by the task. Run once (the Go toolchain and the
# Python grader wheels are vendored, so only the pinned base images are needed).
set -euo pipefail
export MSYS_NO_PATHCONV=1
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
winpath() { cygpath -w "$1" 2>/dev/null || printf '%s' "$1"; }
WORK="$(mktemp -d 2>/dev/null || mktemp -d -t rl-build)"
cleanup() { rm -rf "$WORK" 2>/dev/null || true; }
trap cleanup EXIT
mkdir -p "$WORK/skeleton" "$WORK/ref"
cp -r "$ROOT/environment/services" "$WORK/skeleton/services"
cp -r "$ROOT/environment/services" "$WORK/ref/services"
cp -r "$ROOT/solution/reference-src/." "$WORK/ref/services/"

echo "== grader image"
docker build -f "$(winpath "$ROOT/environment/grader/Dockerfile")" -t resusledger/grader:1.0.0 "$(winpath "$ROOT/environment/grader")"
echo "== starter skeleton service image"
docker build -f "$(winpath "$ROOT/environment/docker/service.Dockerfile")" -t resusledger/services:skeleton "$(winpath "$WORK/skeleton")"
echo "== reference service image"
docker build -f "$(winpath "$ROOT/environment/docker/service.Dockerfile")" -t resusledger/services:ref "$(winpath "$WORK/ref")"

docker image ls --format '{{.Repository}}:{{.Tag}} {{.ID}}' | grep -E '^(resusledger/|postgres:18-alpine|mysql:5.7|kithbloom/kafka39)' | sort > "$ROOT/environment/images.lock"
cat "$ROOT/environment/images.lock"
