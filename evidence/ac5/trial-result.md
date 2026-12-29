# ResusLedger trial result

## Scope

Implemented the domain semantics in the isolated workspace only. No SQL schema, seed, go.mod, vendor, compose, or grader files were changed. No database, Kafka, Docker, network, or service process was started.

## Implemented

- G1: append-only triage and allergy version chains, strict vitals validation, version locking via the encounter row, latest triage/weight reads, zone and active-transfer checks, audit entries.
- G2: UTC clock anchors with initial-anchor uniqueness, corrections, stale-correction rejection, append-only PUT/DELETE rejection, and current-row computation.
- G3: green-channel activation with global dedupe-key reuse detection, per-encounter 30-minute exclusive window checks, idempotent replay, and ordered listing.
- G4: order placement and placed -> reviewed -> cosigned transitions; pharmacist review, physician cosign, physician void with actor separation and reason validation; GET order.
- G5: administration gate requiring cosigned state, latest triage weight, weight range, inclusive weight*10 dose bound, and latest-per-substance active allergy block.
- G6: globally serialized idempotency-key handling, payload hash based on order id/dose/current weight/order payload hash, duplicate replay, changed-payload conflict, same-key concurrency, different-key concurrency via row locks and the database unique index.
- G7: administration, order update, outbox insert, and audit append in one PostgreSQL transaction; simulated outbox failure intentionally inserts topic 'fail' to hit the fixed CHECK and rolls back with 503 outbox_failed.
- G8: critical-value notification, recipient-only acknowledgement with audited denial, duplicate ack, ack-before-notify and expired-window errors, sweep with 15-minute exclusivity, escalation events, and ordered event listing.
- G9: transfer request, active-transfer exclusion, dual signing with same-actor checks, completion zone change, and the existing shared zone lock applied to triage/order writes.
- G10: minimum disclosure for the four allowed role/purpose pairs, exact field key sets, researcher pseudonym/age band calculation, access_log and access audit rows for allowed/denied requests, forbidden-purpose and unknown-patient handling.
- G11: audit verify endpoint wired to the existing shared chain verifier; all new mutating domain actions append audit rows in their transaction.
- G12: batched legacy patient/encounter migration with SHA-256 field hashes, cursors/counts, completion rule, reconciliation with source/target hash recomputation, persisted reconcile runs, cutover with fresh reconciliation and MySQL read_only/super_read_only, and rollback.

## Files changed

- `environment/services/internal/core/fields.go` (new): strict JSON object/string/integer/number helpers and optional-body parsing.
- `environment/services/internal/core/core.go`: `CheckWritableZone` now locks the encounter row with `FOR UPDATE` before checking the zone/active transfer.
- `environment/services/internal/triage/triage.go`: G1-G3 handlers.
- `environment/services/internal/meds/meds.go`: G4-G7 handlers.
- `environment/services/internal/cutover/cutover.go`: G8-G11 handlers.
- `environment/services/internal/cutover/migration.go` (new): G12 migration/reconciliation/cutover/rollback handlers.
- `worklog.jsonl`: 11 JSON log lines.
- `trial-result.md`: this report.

## Build and static checks actually run

Environment for every Go invocation: `GOTOOLCHAIN=local`, `GOFLAGS=-mod=vendor`, `GOPROXY=off`, working directory `environment/services`.

- After triage: `go build -mod=vendor ./...` -> real exit code 0.
- After meds: `go build -mod=vendor ./...` -> real exit code 0.
- After cutover/migration: first `go build -mod=vendor ./...` -> real exit code 1 because `migration.go` imported unused `errors`.
- Removed the unused import; rebuild -> real exit code 0.
- Final `gofmt -w` on changed Go files, then `go build -mod=vendor ./...` -> `BUILD_EXIT=0`; `go vet -mod=vendor ./...` -> `VET_EXIT=0`.

No HTTP, PostgreSQL, MySQL, or Kafka runtime validation was performed. Grading tests were not run and are not claimed to pass.

## Remaining uncertainty / spec-ambiguous choices

- Response shapes for endpoints where the spec does not explicitly define a success body (clock POST, critical ack success, migration run/cutover/rollback). Chosen bodies are natural row/state shapes, but a strict grader could expect a wrapper.
- Critical ack denial audit action: implemented as `critical.acked` with `detail.denied=true`; the spec only says the denial is audited and does not name the action.
- Sweep escalation events use actor `system`; the audit row uses the authenticated sweep actor.
- `access_log.fields` stores an array of top-level field names, matching the schema default `[]`; denied rows store `[]`. Missing-purpose requests are rejected before access logging.
- Reconciliation `missing`/`extra`/`mismatched` arrays use raw patient/encounter IDs, sorted; target hashes are recomputed from target content rather than trusting the stored hash column.
- Order and administration payload-hash serialization is a custom deterministic delimiter format; the spec defines the inputs but not the exact byte serialization.
- MySQL read-only toggling assumes the configured legacy DSN has privileges to set GLOBAL read_only/super_read_only (the task says root).

## Runtime path notes

- Triage writes now lock the encounter row, so version allocation and transfer locks serialize per encounter.
- Administration uses a transaction-scoped advisory lock on the idempotency key and an order row lock; this is intended to make same-key concurrency duplicate-safe and different-key concurrency single-winner.
- The existing `core/relay.go` was left unchanged and remains started by medsd; outbox rows use topic `resus.order.administered` and are published by the relay to Kafka topic `resus.events`.
