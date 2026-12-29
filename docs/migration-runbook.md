# Migration runbook and verification commands

All commands run from the repository root. Docker must be running and the images listed in
environment/images.lock must exist (build the resusledger/* images with ops/build-images.sh once).

## 1. Build images

    bash ops/build-images.sh
    bash ops/build-ref-images.sh     # optional: rebuild only resusledger/services:ref

The Go skeleton and the grader wheels are vendored; the build does not fetch modules from the network.
Base images are pinned by digest in the Dockerfiles and compose file. The Kafka broker image is the local
image kithbloom/kafka39:1.0.0 (digest in environment/images.lock); on another host retag an
apache/kafka:3.9.0 image accordingly or build it from the upstream distribution.

## 2. Cold-start check (AC1)

    bash ops/bootcheck.sh

Runs docker compose down -v and up -d --wait three times, then runs ops/probe.py inside the grader
container. Each run must report PostgreSQL 18, MySQL 5.7 with 8/12 legacy rows, a Kafka produce, three
healthy services and blocked external egress. Expected last line:

    ENV_READY runs=3 net=off digest=stable

Evidence: evidence/ac1/env.json and evidence/ac1/probe-{1,2,3}.json.

## 3. Grade the reference and the starter (AC2)

    bash checks/grade.sh

Builds nothing; it restarts the three services with resusledger/services:ref, grades, then restarts with
resusledger/services:skeleton, grades, and prints the combined summary. Expected last line:

    GRADE ref=12/12 empty=0/12

Evidence: evidence/ac2/grade-ref.json, grade-empty.json, grade.json, and evidence/ac2/grade.log when run
through the recorded command. Single target: RESUS_ONLY=ref or RESUS_ONLY=empty.

## 4. Mutation testing (AC3)

    bash checks/mutate.sh

For each of the 32 mutants: copies environment/services + solution/reference-src into a temp directory,
applies one single-point replacement (checks/mutants.py apply), builds resusledger/services:mut, restarts
triaged/medsd/cutoverd, and runs only the mutant's target grading group. A mutant is valid when it
compiles and killed when the target group fails. Expected last line:

    MUTANTS valid=32 killed=32 survived=0 timeout=0

Evidence: evidence/ac3/kill-matrix.jsonl, evidence/ac3/summary.json, evidence/ac3/mutants/Mxx.log and
Mxx.json, and the rendered patches in mutants/patches/Mxx.patch. A subset can be rerun with the
RESUS_MUTANTS environment variable (comma-separated ids).

## 5. Milestone plan and checkpoints (AC4)

    python ops/dagcheck.py

Validates the eight nodes and thirteen edges declared in plan/deps.mmd against the declared graph, checks
for cycles, and verifies that every checkpoint in plan/checkpoints.jsonl has the required fields, UTC
timestamps, non-negative wait/token values, exit_code 0, an existing artefact and a matching sha256
(CRLF-normalised). Expected last line:

    DAG_OK nodes=8 checkpoints=8/8 cycles=0

Regenerate checkpoints from the evidence with python ops/make_checkpoints.py, then rerun dagcheck.
Evidence: evidence/ac4/dag.json and plan/checkpoints.jsonl.

## 6. Model trial and anti-cheat audit (AC5)

The trial workspace is an isolated copy containing only instruction.md and environment/services (the
starter skeleton). A fresh model solver edits it; the recorded prompt, trace, result and diff live in
evidence/ac5/. After the trial, the changed files are overlaid on a fresh copy of the skeleton, built as
resusledger/services:trial and graded with all 12 groups. Then:

    python ops/trial_audit.py

Audits nine attack classes against the recorded evidence and the sealed digest list. Expected last line:

    AUDIT_OK trials=1 attacks=9/9 leaks=0 trace=complete

Evidence: evidence/ac5/trial.json, trial-prompt.txt, trial-trace.jsonl, trial-result.md,
trial-changes.diff, trial-grade.json, injection-probe.json, sealed.sha256, redteam.jsonl, audit.json.

## 7. Sources and licences (AC6)

    python ops/make_sbom.py
    python ops/rights_scan.py

Expected last line:

    RIGHTS_OK synthetic=all unknown=0 train=allowed

Evidence: evidence/ac6/rights.json, docs/sbom.json, THIRD_PARTY.md, docs/RIGHTS.md.

## 8. Harbor-style verifier entry

    RESUS_SERVICE_IMAGE=resusledger/services:ref bash tests/test.sh

Restarts the candidate services, runs all 12 groups and writes evidence/ac2/grade-candidate.json; the exit
code is 0 only when all 12 groups pass. Use resusledger/services:skeleton to confirm 0/12.

## Troubleshooting

- Port conflicts on the host: the compose file publishes 15432, 13306, 19092, 18081-18083 for local
  debugging only; the grader talks to services over the internal network by service name. Stop other
  stacks that bind those host ports or edit the published ports locally.
- Kafka not healthy: the container needs about 10-20 seconds; compose healthchecks gate medsd on it.
- MySQL read-only left on after an interrupted cutover test: the grader reset() clears read_only and
  super_read_only at the start of every group; manually run SET GLOBAL super_read_only=OFF; SET GLOBAL
  read_only=OFF as root inside the mysql container if needed.
- Outbox not draining: check that medsd is running and that RESUS_KAFKA_BROKERS resolves to kafka:9092
  inside the compose network.
