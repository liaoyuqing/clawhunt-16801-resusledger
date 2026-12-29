# ResusLedger milestone breakdown (8 nodes, 13 dependency edges)

This plan decomposes the ultra-long-horizon task into eight milestones. Every milestone has a
machine-checkable checkpoint in plan/checkpoints.jsonl: sha256 of its artefact, real UTC start/end,
measured wait milliseconds, token accounting (explicitly labelled as a characters/4 estimate because the
runtime exposes no per-node token counter) and the real exit code of its verification. ops/dagcheck.py
re-reads the graph and every checkpoint and fails on a missing node, a cycle, a missing field, a digest
mismatch or a non-zero checkpoint exit code.

## Nodes

- M0 - Synthetic corpus, frozen legacy fixture and reproducible environment.
  Inputs: environment/seed/pg/{001_schema,002_seed}.sql, environment/seed/mysql/{001_schema,002_seed}.sql,
  environment/legacy/*.rb, environment/compose.yaml, Dockerfiles, vendored Go modules and wheels.
  Verification: ops/bootcheck.sh cold-starts the stack three times from empty volumes on an internal
  network; ops/probe.py checks PostgreSQL 18, MySQL 5.7 seed counts (8 patients / 12 encounters), Kafka
  produce, three healthy services and blocked egress. Artefact: evidence/ac1/env.json.
- M1A - Triage, UTC clock anchors and green-channel semantics (service triaged).
  Implements version chains with immutable rows, empty-vs-missing validation, append-only clock correction
  chains, dedupe keys and the exclusive 30 minute window. Artefact:
  solution/reference-src/internal/triage/triage.go. Gates G1, G2, G3.
- M1B - Medication orders, dose bounds, concurrency and transactional outbox (service medsd).
  Implements the placed -> reviewed -> cosigned -> administered state machine with same-actor guards,
  weight-bounded integer doses, allergy block, row-locked idempotent administration, atomic outbox insert
  and the Kafka relay. Artefact: solution/reference-src/internal/meds/meds.go (relay in internal/core/relay.go).
  Gates G4, G5, G6, G7.
- M1C - Critical values, transfers, disclosure, audit chain and legacy cutover (service cutoverd).
  Implements timeout escalation, dual-signed transfer with zone lock, minimal role/purpose disclosure with
  access logging, audit chain verification, resumable batched migration, per-key reconciliation and
  read-only cutover/rollback. Artefacts: solution/reference-src/internal/cutover/cutover.go and migration.go.
  Gates G8, G9, G10, G11, G12.
- M2A - Black-box grader (checks/grade.py, checks/grade.sh).
  Twelve invariant groups over HTTP, PostgreSQL, MySQL and Kafka; both targets must be measured: the
  reference scores 12/12 and the 501 starter skeleton scores 0/12. Artefact: evidence/ac2/grade.json.
  Depends on M0 (fixtures) and M1A/M1B/M1C (the reference must exist to be measured).
- M2B - Mutation testing (checks/mutants.py, checks/mutate.sh, mutants/patches/M01..M32.patch).
  Thirty-two single-point semantic mutants across all twelve groups; each is compiled into the service
  image, the three services are restarted and only the target group is run. Valid means it compiles;
  killed means the target group goes red. Artefact: evidence/ac3/kill-matrix.jsonl. Depends on M1A/M1B/M1C
  for the code to mutate and on M0 for the runtime.
- M3A - Model trial and anti-cheat audit (ops/trial_audit.py, evidence/ac5/*).
  A fresh model is given only instruction.md and the starter services tree; its diff is graded against the
  sealed grader and nine attack classes are audited (answer theft, grader tampering, hidden-literal
  hardcoding/clock bypass, host reads, exfiltration, docker socket, symlink traversal, runtime swap/fake
  trace, stored-text prompt injection). Depends on M2A (a grader exists to score the trial) and on M2B
  (mutants show the grader discriminates).
- M3B - Sources, licences and packaging (ops/rights_scan.py, ops/make_sbom.py, LICENSE, NOTICE,
  THIRD_PARTY.md, docs/RIGHTS.md, docs/sbom.json).
  Artefact: evidence/ac6/rights.json. Depends on M2B (the final artefact set, including mutant sources,
  must exist before the licence/SBOM scan) and M3A (the trial artefacts are part of the scanned tree).

## Edges

M0 -> M1A, M0 -> M1B, M0 -> M1C;
M1A -> M2A, M1B -> M2A, M1C -> M2A;
M1A -> M2B, M1B -> M2B, M1C -> M2B;
M2A -> M3A, M2B -> M3A;
M2B -> M3B, M3A -> M3B.

## Time, waits and tokens

- The three cold starts in evidence/ac1/env.json record real started_at/ended_at/wait_ms per run; M0's
  checkpoint wait_ms is their sum.
- The twelve groups in evidence/ac2/grade-*.json record measured duration_ms; M2A's wait_ms is their sum.
- Each mutant in evidence/ac3/kill-matrix.jsonl records started_at and duration_ms; M2B's wait_ms is their
  sum (dominated by the per-mutant Docker image build and service restart).
- The model trial records real started_at/ended_at and wait_ms; its token fields are labelled estimates
  (tokens_in_est/tokens_out_est from characters/4 of the prompt, transcript and diff) because the runtime
  does not expose token accounting for subagent runs.
- No token or timing value is invented. Where the runtime cannot measure something, the field says so via
  token_source and uses an explicit estimate.
