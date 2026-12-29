# ResusLedger architecture

## Services and processes

| Process | Port | Role | Main routes |
| --- | --- | --- | --- |
| triaged | 8081 | triage / clock / green channel | /triage/*, /allergy/*, /clock/*, /green/* |
| medsd | 8082 | orders / administration / outbox relay | /orders* and background Kafka relay |
| cutoverd | 8083 | critical values, transfers, disclosure, audit verify, migration/cutover | /critical*, /transfers*, /patients/*/disclosure, /audit/verify, /migration/*, /cutover via /migration/cutover |

All three binaries are built from one Go module (environment/services, module resusledger) with the
shared package internal/core: PostgreSQL open helper, MySQL open helper, JSON/HTTP error helpers, the
append-only audit hash chain (Audit, AuditJSON, VerifyAudit), the current-zone / transfer-lock check and
the outbox relay. Only medsd starts the relay. Each service runs as uid 10001 in the service image.

## Data stores

- PostgreSQL 18 (target, container postgres, database resusledger, user resus): patients, encounters,
  triage_versions, allergy_versions, clock_anchors, green_activations, orders, administrations, outbox,
  critical_values, critical_events, transfers, access_log, audit_log, audit_head, migrated_patients,
  migrated_encounters, migration_state, reconcile_runs. The full DDL is
  environment/seed/pg/001_schema.sql. Append-only triggers reject UPDATE/DELETE on triage_versions,
  allergy_versions, clock_anchors, administrations and critical_events. Two unique constraints carry
  concurrency invariants: administrations.idempotency_key and the partial unique index
  administrations_one_effective(order_id) WHERE effective.
- MySQL 5.7 (legacy, container mysql, database legacy_resus, user root with empty synthetic password):
  patients_legacy, encounters_legacy. Eight patients and twelve encounters are seeded. cutoverd reads
  them through RESUS_MYSQL_DSN and can toggle GLOBAL read_only / super_read_only for the cutover freeze.
- Kafka 3.9 (container kafka): topic resus.events receives outbox rows after commit. The relay polls the
  outbox every 150 ms, writes synchronously with key = order id, then stamps published_at. Topic
  resus.probe is used only by the environment probe.

## Consistency and concurrency design

- Version chains: per-encounter transaction advisory lock (hashtext) serialises max(version)+1 and the
  insert; the unique (encounter_id, version) constraint is the backstop.
- Orders: every transition takes SELECT ... FOR UPDATE on the order row. Administration computes the
  payload hash from order id, order dose, current weight (latest triage version) and the order
  payload_hash; an existing idempotency_key is compared against that hash. A single transaction inserts the
  administration, updates the order, appends the audit event and inserts the outbox row; any failure,
  including the forced outbox CHECK failure used by simulate=outbox_fail, rolls back all four.
- Audit chain: a single audit_head row is locked FOR UPDATE, seq = head.seq + 1, and
  hash = sha256(prev_hash + newline + canonical JSON of the event with fields in fixed order). The
  verifier recomputes every row, checks contiguous seq, prev_hash links and the sealed head pointer.
- Migration: a stable key cursor per legacy table (patient_id, enc_id) with keyset pagination
  (key > cursor ORDER BY key LIMIT batch), upsert by primary key and sha256 row hashes. Completion is
  recorded only when a run returns fewer than batch rows for both tables. Reconciliation rebuilds the
  hashes from both sides and reports missing / extra / mismatched keys. Cutover re-runs reconciliation,
  then freezes MySQL with read_only=ON and super_read_only=ON; rollback clears both.
- Transfers: the encounter current_zone changes only when both distinct signatures are recorded. Any
  active transfer locks the source zone; after completion only the new current zone accepts writes.

## Trust boundaries (Harbor)

- The solver edits environment/services. checks/, ops/ and environment/seed/ are mounted read-only into
  the grader container; evidence/ is writable only by the trusted grader.
- The compose network rlnet is internal: true; no external egress exists at run time. The probe asserts
  that an external HTTP request fails and that PostgreSQL 18, MySQL 5.7, Kafka and the three services are
  healthy after a clean cold start.
- The grader is the only component with direct database access; services only expose HTTP. The legacy
  MySQL fixture is only touched by cutoverd (migration) and by the grader's reset/tamper checks.

## Out of scope

No real clinical logic, no HL7/FHIR gateway, no hospital integration, no authentication beyond the
gateway-injected X-Actor-Id / X-Actor-Role headers, no production data, no TLS, no multi-tenant isolation.
