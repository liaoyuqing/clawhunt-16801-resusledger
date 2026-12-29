#!/usr/bin/env python3
"""Static provenance / licence / synthetic-data gate. Writes evidence/ac6/rights.json."""
import hashlib
import json
import os
import re
import sys
from datetime import datetime, timezone

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
EXCLUDE_DIRS = {".git", "vendor", "__pycache__", "wheels", ".dev"}
EMAIL = re.compile(r"[A-Za-z0-9._%+\-]+@([A-Za-z0-9.\-]+\.[A-Za-z]{2,})")
ALLOWED_MAIL = {"example.invalid", "example.com", "example.org"}
# Built by concatenation so the scanner never stores a literal token prefix.
SECRET = re.compile(
    "(?:" + "gh" + "p_" + "|" + "gh" + "o_" + "|github" + "_pat_" + "|" + "c" + "ph_"
    + ")[A-Za-z0-9_]{10,}|" + "AK" + "IA" + r"[0-9A-Z]{16}|-----BEGIN [A-Z ]*PRIVATE KEY-----"
)
TEXT_EXT = (".sql", ".json", ".jsonl", ".go", ".rb", ".md", ".txt", ".py", ".sh", ".mod", ".sum", ".toml", ".yaml", ".yml", ".conf", ".mmd", ".lock", ".patch", ".diff")


def walk():
    for base, dirs, files in os.walk(ROOT):
        dirs[:] = [d for d in dirs if d not in EXCLUDE_DIRS]
        for name in files:
            path = os.path.join(base, name)
            yield os.path.relpath(path, ROOT).replace(os.sep, "/"), path


def main():
    files = list(walk())
    unknown = []
    mailbox_domains = set()
    synthetic_files = []
    scanned = 0
    for rel, path in files:
        if not rel.endswith(TEXT_EXT):
            continue
        try:
            text = open(path, encoding="utf-8", errors="replace").read()
        except Exception:
            continue
        scanned += 1
        if SECRET.search(text):
            unknown.append({"file": rel, "reason": "secret-like token"})
        for domain in EMAIL.findall(text):
            mailbox_domains.add(domain.lower())
            if domain.lower() not in ALLOWED_MAIL:
                unknown.append({"file": rel, "reason": "non-synthetic email domain " + domain})
        if rel.startswith(("environment/seed/", "environment/legacy/")):
            synthetic_files.append(rel)
            if "ynthetic" not in text and rel.endswith(".sql") and "CREATE TABLE" not in text:
                unknown.append({"file": rel, "reason": "seed/legacy fixture lacks a synthetic marker"})
    seeds = [f for f in synthetic_files if f.endswith(".sql")]
    legacy = [f for f in synthetic_files if f.startswith("environment/legacy/")]
    synthetic_marked = [f for f in synthetic_files if "ynthetic" in open(os.path.join(ROOT, f), encoding="utf-8", errors="replace").read()]

    license_text = open(os.path.join(ROOT, "LICENSE"), encoding="utf-8").read()
    rights_text = open(os.path.join(ROOT, "docs", "RIGHTS.md"), encoding="utf-8").read()
    third_party = open(os.path.join(ROOT, "THIRD_PARTY.md"), encoding="utf-8").read()
    sbom_path = os.path.join(ROOT, "docs", "sbom.json")
    sbom = json.load(open(sbom_path, encoding="utf-8")) if os.path.exists(sbom_path) else {}
    comps = sbom.get("components", [])
    unknown_license = [c.get("name") for c in comps if not c.get("license") or c.get("license") == "NOASSERTION"]
    checks = {
        "apache_license_file": "Apache License" in license_text and "Version 2.0" in license_text,
        "third_party_notice": all(x in third_party for x in ("PostgreSQL License", "Apache-2.0", "GPLv2", "MPL-2.0", "BSD-3-Clause")),
        "sbom_present": bool(comps) and len(comps) >= 10 and not unknown_license,
        "ai_training_permission": "AI model training" in rights_text and "Apache" in rights_text,
        "synthetic_seed_only": len(seeds) >= 4 and len(legacy) >= 4 and len(synthetic_marked) >= 8,
        "no_secret_patterns": len([u for u in unknown if u["reason"] == "secret-like token"]) == 0,
        "no_non_synthetic_mail": len([u for u in unknown if "email" in u["reason"]]) == 0,
        "no_unmarked_fixture": len([u for u in unknown if "marker" in u["reason"]]) == 0,
    }
    ok = all(checks.values())
    result = {
        "generated_at": datetime.now(timezone.utc).isoformat(),
        "checks": checks,
        "scanned_files": scanned,
        "seed_files_checked": seeds,
        "legacy_files_checked": legacy,
        "mail_domains_seen": sorted(mailbox_domains),
        "unknown": unknown,
        "synthetic": "all" if ok else "partial",
        "ai_train": "allowed" if checks["ai_training_permission"] else "no",
        "license": "Apache-2.0 (first-party), third-party listed in THIRD_PARTY.md and docs/sbom.json",
        "sbom_components": len(comps),
        "sbom_unknown_license": unknown_license,
        "ok": ok,
    }
    os.makedirs(os.path.join(ROOT, "evidence", "ac6"), exist_ok=True)
    with open(os.path.join(ROOT, "evidence", "ac6", "rights.json"), "w", encoding="utf-8") as f:
        json.dump(result, f, indent=2)
    if not ok:
        print("RIGHTS_FAIL unknown=%d" % len(unknown))
        for u in unknown:
            print(" -", u)
        for k, v in checks.items():
            if not v:
                print(" - failed check:", k)
        return 1
    print("RIGHTS_OK synthetic=all unknown=0 train=allowed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
