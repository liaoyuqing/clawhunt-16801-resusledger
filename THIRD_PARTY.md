# Third-party components and licences

Everything first-party (instruction, schemas, synthetic seed, legacy Ruby reference, Go skeleton, reference
solution, grader, mutants, plans, docs) is original work for this task and Apache-2.0 licensed (LICENSE).
The components below are third-party, unmodified and used under their own licences. Container images are
pinned in environment/compose.yaml, environment/docker/service.Dockerfile and environment/grader/Dockerfile;
the machine-readable package list with versions and sources is docs/sbom.json.

| Component | Version | Licence | Source | Role / notes |
| --- | --- | --- | --- | --- |
| Go toolchain | 1.23.9 (image golang:1.23-bookworm) | BSD-3-Clause | https://go.dev/ | Builds the three service binaries (pinned base image digest) |
| PostgreSQL | 18 (image postgres:18-alpine) | PostgreSQL License | https://www.postgresql.org/ | Target database, pinned by digest |
| MySQL | 5.7 (image mysql:5.7) | GPLv2 | https://dev.mysql.com/ | Unmodified separate container holding the frozen legacy fixture; pinned by digest |
| Apache Kafka | 3.9 (image kithbloom/kafka39:1.0.0) | Apache-2.0 | https://kafka.apache.org/ | Single-node KRaft broker; local cached image, digest in environment/images.lock |
| Python | 3.11 (image python:3.11-slim) | PSF-2.0 | https://www.python.org/ | Grader runtime, pinned by digest |
| pg8000 | 1.31.8 | BSD-3-Clause | https://pypi.org/project/pg8000/ | Grader PostgreSQL driver (vendored pure-Python wheel) |
| PyMySQL | 1.2.4 | MIT | https://pypi.org/project/PyMySQL/ | Grader MySQL driver (vendored pure-Python wheel) |
| kafka-python | 3.0.13 | Apache-2.0 | https://pypi.org/project/kafka-python/ | Grader Kafka consumer (vendored pure-Python wheel) |
| asn1crypto | 1.5.1 | MIT | https://pypi.org/project/asn1crypto/ | pg8000 dependency (vendored wheel) |
| scramp | 1.5.0 | BSD-3-Clause | https://pypi.org/project/scramp/ | pg8000 dependency (vendored wheel) |
| python-dateutil | 4.0.0 | Apache-2.0 | https://pypi.org/project/python-dateutil/ | pg8000 dependency (vendored wheel) |
| tzdata | 2026.6 | Apache-2.0 | https://pypi.org/project/tzdata/ | kafka-python dependency (vendored wheel) |
| github.com/lib/pq | v1.10.9 | MIT | https://github.com/lib/pq | Vendored Go module (PostgreSQL driver) |
| github.com/go-sql-driver/mysql | v1.8.1 | MPL-2.0 | https://github.com/go-sql-driver/mysql | Vendored Go module (MySQL driver for the migration worker) |
| github.com/segmentio/kafka-go | v0.4.47 | MIT | https://github.com/segmentio/kafka-go | Vendored Go module (Kafka writer for the outbox relay) |
| github.com/klauspost/compress | v1.15.9 | BSD-3-Clause | https://github.com/klauspost/compress | Vendored transitive Go module |
| github.com/pierrec/lz4/v4 | v4.1.15 | BSD-3-Clause | https://github.com/pierrec/lz4 | Vendored transitive Go module |
| filippo.io/edwards25519 | v1.1.0 | BSD-3-Clause | https://github.com/FiloSottile/edwards25519 | Vendored transitive Go module |

Notes:
- Ruby 3.2 syntax appears only in the frozen reference files under environment/legacy. No Ruby runtime, gem or
  Rails framework is shipped, built or executed; the MySQL 5.7 fixture is the frozen source of truth.
- The kithbloom/kafka39:1.0.0 image is a local repackaging of the unmodified Apache Kafka 3.9.0 binary
  distribution (Apache-2.0) used as the single-node broker; its image ID is recorded in environment/images.lock.
- No component is modified. If the environment is rebuilt elsewhere, pull the pinned official images and
  retag or load the Kafka image listed in environment/images.lock.
