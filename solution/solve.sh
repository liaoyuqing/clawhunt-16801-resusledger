#!/usr/bin/env bash
# Apply the reference solution patch to the starter skeleton (Harbor oracle helper).
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT/environment/services"
if git apply --check "$ROOT/solution/reference.patch" 2>/dev/null; then
  git apply --whitespace=nowarn "$ROOT/solution/reference.patch"
else
  patch -p1 < "$ROOT/solution/reference.patch"
fi
echo "reference solution applied to environment/services"
