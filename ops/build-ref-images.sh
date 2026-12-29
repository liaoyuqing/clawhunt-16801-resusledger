#!/usr/bin/env bash
# Build only the reference service image (resusledger/services:ref).
set -euo pipefail
export MSYS_NO_PATHCONV=1
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
winpath() { cygpath -w "$1" 2>/dev/null || printf '%s' "$1"; }
WORK="$(mktemp -d 2>/dev/null || mktemp -d -t rl-ref)"
cleanup() { rm -rf "$WORK" 2>/dev/null || true; }
trap cleanup EXIT
cp -r "$ROOT/environment/services" "$WORK/services"
cp -r "$ROOT/solution/reference-src/." "$WORK/services/"
docker build -f "$(winpath "$ROOT/environment/docker/service.Dockerfile")" -t resusledger/services:ref "$(winpath "$WORK")"
