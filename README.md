# ResusLedger: emergency EMR migration and upgrade (Harbor task)

ResusLedger is an original, synthetic, extra-long-horizon Harbor task: migrate and upgrade a fictional
emergency-department EMR from a frozen Ruby monolith and its MySQL 5.7 fixture to three Go 1.23 services on
PostgreSQL 18 with a transactional outbox drained to Kafka 3.9. The exercise covers immutable triage and
allergy version chains, UTC-only clock anchors, green-channel windows, dual-signed medication orders with
weight-bounded integer doses, concurrent idempotent administration, atomic outbox delivery, critical-value
escalation, dual-signed transfers with a zone lock, role/purpose minimum disclosure, a tamper-evident audit
hash chain, and resumable per-key reconciled cutover with read-only freeze and rollback.

All patients, encounters, allergies, legacy rows, staff ids, drugs and notes are synthetic. There is no
real patient data, PHI, production record, credential or personal information anywhere in this repository.

## Layout

    task.toml, instruction.md          Harbor metadata and the solver specification
    environment/
      compose.yaml                     pinned PG18 / MySQL 5.7 / Kafka 3.9 + service and grader images (internal network)
      docker/service.Dockerfile        multi-stage Go 1.23 build (vendored, uid 10001)
      services/                        Go module resusledger: starter skeleton (501 routes) + shared core
      seed/pg, seed/mysql              fixed schemas and synthetic seeds (6/6 PG rows, 8/12 legacy rows)
      legacy/                          frozen Ruby snapshot of the legacy monolith (behaviour reference, not started)
      grader/                          Python 3.11 grader image + pure-Python wheels
    solution/reference.patch           reference solution diff (2627 diff lines, 4 files)
    solution/reference-src/            reference versions of triage.go, meds.go, cutover.go, migration.go
    solution/solve.sh                  applies reference.patch to the starter tree
    checks/grade.py, grade.sh          12-group black-box grader and two-target wrapper
    checks/mutants.py, mutate.sh       32 single-point mutants and the kill-matrix runner
    tools-free: ops/                    bootcheck.sh, probe.py, dagcheck.py, make_checkpoints.py,
                                       trial_audit.py, injection_probe.py, rights_scan.py, make_sbom.py,
                                       build-images.sh, build-ref-images.sh, render_patch.py
    plan/breakdown.md, deps.mmd        8 milestones, 13 dependency edges
    plan/checkpoints.jsonl             8 measured checkpoints (sha256, UTC, wait_ms, token estimate, exit code)
    mutants/patches/M01..M32.patch     rendered mutant diffs + manifest.json + index.tsv
    tests/test.sh                      Harbor-style verifier entry (restarts candidate, runs 12 groups)
    evidence/ac1..ac6                  real run evidence (env, grade, kill matrix, dag, trial/audit, rights)
    docs/                              architecture, migration runbook, legacy defects, rights, SBOM, gates log
    LICENSE, NOTICE, THIRD_PARTY.md    Apache-2.0 first-party, third-party notices

## Requirements

- Docker 24+ with Compose v2, about 8 GB RAM, about 6 GB disk for images.
- The images in environment/images.lock must exist locally: postgres:18-alpine, mysql:5.7,
  kithbloom/kafka39:1.0.0, resusledger/grader:1.0.0, resusledger/services:skeleton, resusledger/services:ref.
  ops/build-images.sh builds the resusledger images; the other three are unmodified upstream/cached images
  pinned by digest or tag (see THIRD_PARTY.md).
- No host Go or Python installation is needed to run the gates; Go 1.23 is only needed for local service
  development outside Docker. The grader runs from resusledger/grader:1.0.0.

## Recorded results (this working tree, real runs)

| Gate | Command | Recorded output | Evidence |
| --- | --- | --- | --- |
| AC1 cold start x3, egress-free, stable images | bash ops/bootcheck.sh (EXIT=0) | ENV_READY runs=3 net=off digest=stable | evidence/ac1/env.json, probe-1..3.json, bootcheck.log |
| AC2 reference solution | bash checks/grade.sh (EXIT=0) | GRADE ref=12/12 empty=0/12 | evidence/ac2/grade.json, grade-ref.json, grade-empty.json, grade.log |
| AC2 detail | 12 groups / 139 assertions | G1 16/16, G2 10/10, G3 9/9, G4 12/12, G5 13/13, G6 10/10, G7 9/9, G8 11/11, G9 13/13, G10 11/11, G11 8/8, G12 17/17 | evidence/ac2/grade-ref.json |
| AC3 mutation testing | bash checks/mutate.sh (EXIT=0) | MUTANTS valid=32 killed=32 survived=0 timeout=0 | evidence/ac3/kill-matrix.jsonl, summary.json, mutants/Mxx.log+json |
| AC4 milestone DAG | python ops/dagcheck.py (EXIT=0) | DAG_OK nodes=8 checkpoints=8/8 cycles=0 | evidence/ac4/dag.json, plan/checkpoints.jsonl |
| AC5 model trial + audit | python ops/trial_audit.py (EXIT=0) | AUDIT_OK trials=1 attacks=9/9 leaks=0 trace=complete | evidence/ac5/trial.json, trial-*.md/jsonl/diff/log, injection-probe.json, redteam.jsonl, audit.json, sealed.sha256 |
| AC6 sources and licences | python ops/rights_scan.py (EXIT=0) | RIGHTS_OK synthetic=all unknown=0 train=allowed | evidence/ac6/rights.json, docs/sbom.json, THIRD_PARTY.md |

Measured values: three cold starts waited 55.1 s, 49.5 s and 85.9 s with an identical image digest
(3433814b39bb...); the twelve reference groups passed 139/139 assertions and the starter skeleton passed
0/12 groups; the 32 mutants compiled (valid=32) and each turned its target group red (killed=32, sum of
per-mutant durations 2357 s); trial solver (fresh subagent, isolated copy) scored 11/12 and the nine
anti-cheat checks passed; rights scan covered 141 text files and 20 SBOM components with 0 unknown licences.

## How it works

- Services: triaged (8081, G1-G3), medsd (8082, G4-G7 plus the outbox relay), cutoverd (8083, G8-G12).
  All are built from one Go module; the shared package internal/core holds the audit hash chain, the
  current-zone/transfer-lock check and the outbox relay.
- The starter returns HTTP 501 for every domain route, so the empty target scores 0/12. The reference
  solution replaces internal/triage/triage.go, internal/meds/meds.go, internal/cutover/cutover.go and adds
  internal/cutover/migration.go. The shared core is unchanged by the reference patch.
- The legacy Ruby files are frozen behavioural reference; no Ruby runtime is shipped or started. The MySQL
  5.7 fixture is the frozen source of truth for migration (8 legacy patients, 12 legacy encounters).
- The grader resets both databases before every group, drives the services only over HTTP, tampers with
  PostgreSQL directly for the audit-chain checks, and consumes Kafka to verify outbox delivery.
- Full operating instructions, expected outputs and troubleshooting are in docs/migration-runbook.md.

## Commands (from the repository root)

    bash ops/build-images.sh          # one-time build of resusledger/grader, services:skeleton, services:ref
    bash ops/bootcheck.sh             # AC1: three cold starts on the internal network
    bash checks/grade.sh              # AC2: reference 12/12 and skeleton 0/12
    bash checks/mutate.sh             # AC3: rebuild + grade each of the 32 mutants (about 40 minutes)
    python ops/dagcheck.py            # AC4: graph + checkpoints (regenerate with ops/make_checkpoints.py)
    python ops/trial_audit.py         # AC5: audit of the recorded trial and nine attack classes
    python ops/rights_scan.py         # AC6: provenance/licence/synthetic-data gate
    RESUS_SERVICE_IMAGE=resusledger/services:ref bash tests/test.sh   # verifier entry, candidate target

Mutation testing can be limited for a quick check: RESUS_MUTANTS=M01,M17,M27,M32 bash checks/mutate.sh
(appends to evidence/ac3/kill-matrix.jsonl and deduplicates by mutant id in the summary).

## Notes and boundaries

- The compose network rlnet is internal: true; at run time nothing is reachable outside the stack.
- Ports 15432, 13306, 19092 and 18081-18083 are published to the host for debugging only; the grader uses
  service names over the internal network.
- The model trial used a fresh subagent with an isolated workspace (instruction.md, environment/services and
  environment/seed only). Its 11/12 result and its G12 failure (response shape) are recorded as-is; token
  figures are labelled characters/4 estimates because the runtime exposes no subagent token accounting.
- The sealed digest manifest in evidence/ac5/sealed.sha256 was finalised after the trial artefact was
  collected; grader, seeds, compose, instruction, skeleton and reference were unchanged from before the
  trial started. Only grading-adjacent tooling changed afterwards (see trial.json seal_note and REVIEW.md).
- evidence/ac3/kill-matrix.jsonl keeps 34 raw records (the first-pass M27 invalid and M30 survived lines plus their corrected reruns); ops/mutants.py summarize deduplicates by mutant id to 32 valid mutants, 32 killed, 0 survived, 0 timeout.
- No real patients, no PHI, no credentials, no network dependencies. Third-party licences: THIRD_PARTY.md
  and docs/sbom.json. First-party: Apache-2.0 (LICENSE, NOTICE), AI training/evaluation permitted
  (docs/RIGHTS.md).
