#!/usr/bin/env python3
"""Generate docs/sbom.json from the vendored Go modules and the pinned third-party list."""
import json
import os
import re
from datetime import datetime, timezone

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

GO_LICENSES = {
    "github.com/lib/pq": ("MIT", "https://github.com/lib/pq"),
    "github.com/go-sql-driver/mysql": ("MPL-2.0", "https://github.com/go-sql-driver/mysql"),
    "github.com/segmentio/kafka-go": ("MIT", "https://github.com/segmentio/kafka-go"),
    "github.com/klauspost/compress": ("BSD-3-Clause", "https://github.com/klauspost/compress"),
    "github.com/pierrec/lz4/v4": ("BSD-3-Clause", "https://github.com/pierrec/lz4"),
    "filippo.io/edwards25519": ("BSD-3-Clause", "https://github.com/FiloSottile/edwards25519"),
    "github.com/stretchr/testify": ("MIT", "https://github.com/stretchr/testify"),
    "github.com/xdg-go/scram": ("Apache-2.0", "https://github.com/xdg-go/scram"),
    "github.com/xdg-go/stringprep": ("Apache-2.0", "https://github.com/xdg-go/stringprep"),
    "github.com/xdg-go/pbkdf2": ("Apache-2.0", "https://github.com/xdg-go/pbkdf2"),
    "golang.org/x/text": ("BSD-3-Clause", "https://golang.org/x/text"),
    "golang.org/x/net": ("BSD-3-Clause", "https://golang.org/x/net"),
    "golang.org/x/crypto": ("BSD-3-Clause", "https://golang.org/x/crypto"),
}

FIXED = [
    ("Go toolchain 1.23.9 (build-time)", "1.23.9", "BSD-3-Clause", "https://go.dev/dl/", "container", "Builds the three service binaries; pinned base image golang:1.23-bookworm"),
    ("PostgreSQL 18 (server container)", "18", "PostgreSQL License", "https://www.postgresql.org/", "container", "Target database; image postgres:18-alpine pinned by digest"),
    ("MySQL 5.7 (legacy server container)", "5.7", "GPLv2", "https://dev.mysql.com/doc/refman/5.7/en/", "container", "Frozen legacy source fixture; image mysql:5.7 pinned by digest, used as an unmodified separate container"),
    ("Apache Kafka 3.9 (broker container)", "3.9", "Apache-2.0", "https://kafka.apache.org/", "container", "Event backbone; image kithbloom/kafka39:1.0.0 (KRaft, single node)"),
    ("Python 3.11 (grader container)", "3.11", "PSF-2.0", "https://www.python.org/", "container", "Grader runtime; image python:3.11-slim pinned by digest"),
    ("pg8000", "1.31.8", "BSD-3-Clause", "https://pypi.org/project/pg8000/", "python-wheel", "Grader PostgreSQL driver (vendored wheel)"),
    ("PyMySQL", "1.2.4", "MIT", "https://pypi.org/project/PyMySQL/", "python-wheel", "Grader MySQL driver (vendored wheel)"),
    ("kafka-python", "3.0.13", "Apache-2.0", "https://pypi.org/project/kafka-python/", "python-wheel", "Grader Kafka consumer (vendored wheel)"),
    ("asn1crypto", "1.5.1", "MIT", "https://pypi.org/project/asn1crypto/", "python-wheel", "pg8000 dependency (vendored wheel)"),
    ("scramp", "1.5.0", "BSD-3-Clause", "https://pypi.org/project/scramp/", "python-wheel", "pg8000 dependency (vendored wheel)"),
    ("python-dateutil", "4.0.0", "Apache-2.0", "https://pypi.org/project/python-dateutil/", "python-wheel", "pg8000 dependency (vendored wheel)"),
    ("tzdata", "2026.6", "Apache-2.0", "https://pypi.org/project/tzdata/", "python-wheel", "kafka-python dependency (vendored wheel)"),
    ("Ruby 3.2 language reference (frozen legacy source only)", "3.2", "Ruby License / BSD-2-Clause", "https://www.ruby-lang.org/en/about/license.txt", "source-only", "environment/legacy/*.rb is a frozen behavioural reference written in Ruby; no Ruby runtime or gem is shipped or required at run time"),
    ("Debian bookworm base packages", "12", "various (Debian DFSG)", "https://www.debian.org/legal/licenses/", "container", "Base of the pinned Go and Python images; unmodified"),
]


def main():
    modules_txt = os.path.join(ROOT, "environment", "services", "vendor", "modules.txt")
    mods = []
    if os.path.exists(modules_txt):
        for line in open(modules_txt, encoding="utf-8"):
            m = re.match(r"^# ([^\s]+) (v[^\s]+)", line)
            if m and m.group(1) not in [x["name"] for x in mods]:
                name, version = m.group(1), m.group(2)
                lic, url = GO_LICENSES.get(name, ("NOASSERTION", "https://pkg.go.dev/" + name))
                mods.append({"name": name, "version": version, "license": lic, "source": url, "kind": "go-module", "modified": False, "role": "vendored Go module (go mod vendor)"})
    components = [{"name": n, "version": v, "license": l, "source": s, "kind": k, "modified": False, "role": r} for (n, v, l, s, k, r) in FIXED]
    components.extend(mods)
    doc = {
        "generated_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "format": "resusledger-sbom-1",
        "first_party": [{
            "name": "ResusLedger Harbor task (instruction, legacy Ruby snapshot, Go skeleton/reference, grader, mutants, plan, evidence)",
            "license": "Apache-2.0", "origin": "written for this task", "ai_training_allowed": True,
        }],
        "components": components,
        "notes": [
            "All patient/encounter/allergy/legacy rows are synthetic and generated for this task; there is no real PHI, production data, credential or personal information.",
            "Third-party components are unmodified; container images are pinned by tag or digest in environment/compose.yaml and the Dockerfiles.",
            "Ruby source under environment/legacy is a frozen behavioural reference and is not executed; the MySQL 5.7 fixture is the frozen source of truth.",
        ],
    }
    out = os.path.join(ROOT, "docs", "sbom.json")
    os.makedirs(os.path.dirname(out), exist_ok=True)
    with open(out, "w", encoding="utf-8") as f:
        json.dump(doc, f, indent=2)
    print("sbom components:", len(components), "go modules:", len(mods), "unknown:", sum(1 for c in components if c["license"] == "NOASSERTION"))


if __name__ == "__main__":
    main()
