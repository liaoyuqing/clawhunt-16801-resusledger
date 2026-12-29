#!/usr/bin/env python3
"""Render solution/reference.patch as the diff from the starter skeleton in
environment/services to the reference source in solution/reference-src."""
import difflib
import os

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
FILES = [
    "internal/triage/triage.go",
    "internal/meds/meds.go",
    "internal/cutover/cutover.go",
    "internal/cutover/migration.go",
]


def read(path):
    with open(path, "r", encoding="utf-8") as f:
        return f.read().splitlines(keepends=True)


def read_optional(path):
    if not os.path.exists(path):
        return []
    return read(path)


chunks = []
for rel in FILES:
    a = read_optional(os.path.join(ROOT, "environment", "services", rel))
    b = read(os.path.join(ROOT, "solution", "reference-src", rel))
    chunks.extend(difflib.unified_diff(a, b, fromfile="a/" + rel, tofile="b/" + rel, n=3))
out = os.path.join(ROOT, "solution", "reference.patch")
with open(out, "w", encoding="utf-8", newline="\n") as f:
    f.writelines(chunks)
print("patch lines:", len(chunks))
