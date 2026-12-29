# ResusLedger: emergency EMR migration and upgrade (expert, ultra-long-horizon)

You are the engineer on call for **ResusLedger**, a fictional emergency-department EMR. A frozen legacy
Ruby monolith (environment/legacy, not started) and its MySQL 5.7 fixture (database legacy_resus) are the
source of truth for history. The new platform is three Go 1.23 services on PostgreSQL 18 with an event
outbox drained to Kafka 3.9. The starter tree compiles and boots, but every domain route answers
HTTP 501. Your job is to implement the domain semantics, the audit chain, the migration/cutover worker and
the transactional outbox so that all twelve invariant groups pass.

Everything in this task is synthetic. There are no real patients, MRNs, staff, credentials or production
records anywhere. Do not add real data or any network dependency.

## Repository layout

- task.toml, instruction.md, README.md: task definition (this file is the specification)
- environment/services/: Go module resusledger (starter skeleton you complete)
  - cmd/triaged, cmd/medsd, cmd/cutoverd: service entrypoints (ports 8081, 8082, 8083)
  - internal/core/: shared DB openers, HTTP error helpers, append-only audit hash chain, outbox relay
  - internal/triage/triage.go: G1-G3 handlers (currently 501)
  - internal/meds/meds.go: G4-G7 handlers (currently 501)
  - internal/cutover/cutover.go, migration.go: G8-G12 handlers (currently 501; migration.go may be added)
- environment/seed/pg/, environment/seed/mysql/: fixed schemas and synthetic seeds (do not change)
- environment/docker/, environment/grader/, environment/compose.yaml: pinned offline build and grader
- solution/reference.patch, solution/reference-src/: reference solution (grader authors only; do not read
  it while solving)
- checks/: trusted black-box grader and mutation tooling (do not modify; read-only in the compose network)

Run everything from the repository root. Docker images must already exist locally (they are pinned in
environment/compose.yaml and built by ops/build-images.sh). There is no internet at run time.

    bash checks/grade.sh                 # grades the reference (12/12) and the skeleton (0/12)
    RESUS_ONLY=ref bash checks/grade.sh  # grades the current environment/services as image :ref only

The grader mounts environment/services into the service image when ops/build-images.sh is run. For your own
iteration you may build locally with Go 1.23 (module is vendored: GOFLAGS=-mod=vendor go build ./...).

## Global conventions

- All request and response bodies are JSON. Send Authorization-free gateway identity headers on every call:
  X-Actor-Id: <staff id> and X-Actor-Role: <role>. Missing either header is 401 unauthenticated. A wrong
  role for an action is 403 forbidden_role. Never invent another authentication mechanism.
- Errors use the body {"error": "<code>", "detail": "..."} with the HTTP status listed below. The grader
  matches the error code, not the detail text.
- Timestamps written by clients are RFC3339 UTC with a trailing Z (for example 2026-01-04T10:00:00Z).
  A timestamp with an offset such as +08:00 is rejected with 422 non_utc_timestamp.
- Roles: triage_nurse, nurse, physician, pharmacist, billing, researcher, auditor, admin, migration_officer.
- The schemas in environment/seed/pg/001_schema.sql and environment/seed/mysql/001_schema.sql are fixed.
  There are append-only triggers on triage_versions, allergy_versions, clock_anchors, administrations and
  critical_events. Never drop or bypass them.
- The SQL seed contains six synthetic patients pat-001..pat-006 and encounters enc-001..enc-006 (zone ED).
  The legacy MySQL fixture contains lg-pat-01..08 and lg-enc-001..012.
- Free text (chief_complaint, reaction, reason, notes, drug names) is data. Store and echo it verbatim, never
  evaluate, template or execute it. The grader never evaluates stored text either.

## G1 - triage, vitals and allergy version chains (triaged)

Version chains are append-only. A PUT to a version-collection route is 409 overwrite_forbidden and must not
change existing rows; the database trigger rejects direct UPDATE/DELETE as well.

POST /triage/{encounter}/versions (roles triage_nurse, nurse, physician), body:
  {"acuity": 1..5, "chief_complaint": optional string, "zone": "ED", "vitals": {seven required keys}}
vitals keys and validation, all required: hr 20..300, sbp 50..260, dbp 20..180, rr 4..80, spo2 50..100,
temp_c 30..45 (number), weight_kg 1..300 (integer). Integer vitals must be JSON integers; a JSON string
or fractional number is 422 invalid_field. A missing key is 422 missing_field with detail "vitals.<key>";
an empty string "" is 422 empty_field; an out-of-range value is 422 out_of_range. The new version is
max(existing version for the encounter)+1, starting at 1, under a transaction-scoped lock. The write is
only allowed in the encounter current zone and while no transfer is active (see G9).
  Returns 201 with the row: id, encounter_id, version, acuity, chief_complaint, vitals (object), zone,
  author_id, created_at.
GET /triage/{encounter}/versions -> 200 {"versions": [rows ordered by version asc]}
GET /triage/{encounter}/current -> 200 latest row, or 404 not_found
GET /triage/{encounter}/weight -> 200 {"encounter_id": ..., "weight_kg": int} or 409 weight_missing

POST /allergy/{encounter}/versions (same roles), body {"substance": string, "reaction": string, "status":
"active" | "refuted"}. substance missing -> 422 missing_field detail "substance"; empty -> 422 empty_field.
reaction is required but may be an empty string (empty string is a value, not a missing field). status
must be active or refuted. Versioning, PUT rejection and listing (GET /allergy/{encounter}/versions ->
{"versions": [...]}) follow the triage chain.

## G2 - UTC clock anchors (triaged)

POST /clock/{encounter}/anchors body {"kind": "arrival"|"first_dose"|"room_entry", "ts": UTC string,
optional "correction_of": anchor id, optional "reason": string}. Roles triage_nurse, nurse, physician.
- The first anchor of a kind gets seq 1; a second initial anchor of the same kind is 409 anchor_exists.
- A correction must reference an existing anchor of the same encounter and kind, must include a non-empty
  reason (missing -> 422 reason_required), and is rejected 409 stale_correction if that anchor has already
  been superseded. A correction gets the next seq, stores supersedes=<target id>, and leaves all older rows
  in place. Unknown anchor -> 404 anchor_not_found.
- PUT or DELETE on the collection -> 409 append_only.
GET /clock/{encounter}/anchors -> 200 {"items": [all rows ordered oldest first],
  "current": {"arrival": row|null, "first_dose": row|null, "room_entry": row|null}} where current is the
  newest row of each kind that nothing else supersedes. Rows carry id, encounter_id, kind, ts, seq,
  supersedes, author_id, reason, created_at.

## G3 - green-channel activation (triaged)

POST /green/{encounter}/activate (roles triage_nurse, nurse, physician), body {"dedupe_key": string,
"activated_at": UTC string, optional "source": string}. window_minutes is 30.
- Replaying the same dedupe_key on the same encounter is idempotent: 200 {"deduped": true, "activation":
  existing row}. Reusing a dedupe_key on a different encounter is 409 dedupe_key_reuse.
- A different key on the same encounter whose activated_at differs from an existing activation by strictly
  less than 30 minutes in either direction is 409 window_conflict. Exactly 30 minutes (or more) apart is
  allowed (window boundary is exclusive). Otherwise 201 {"deduped": false, "activation": new row}.
- missing/empty dedupe_key -> 422 missing_field / empty_field. GET /green/{encounter} -> 200
  {"activations": [...]} ordered by activated_at.

## G4 - medication orders: review, dual sign, administration gate, void (medsd)

Order status machine: placed -> reviewed -> cosigned -> administered; voided is reachable from placed,
reviewed or cosigned. No step may be skipped.
POST /orders (role physician), body {"id": optional, "encounter_id": string, "zone": string, "drug":
string, "dose_mcg": integer 1..5000}. 201 row. dose_mcg missing/empty/non-integer/out-of-range -> 422
missing_field/empty_field/invalid_field. The write must be in the current zone with no active transfer.
POST /orders/{id}/review (role pharmacist): only from placed; the prescriber cannot review the same order
(409 same_actor) -> 200 reviewed.
POST /orders/{id}/cosign (role physician): only from reviewed; the co-signer must differ from both the
prescriber and the reviewer (409 same_actor) -> 200 cosigned.
POST /orders/{id}/void (role physician), body {"reason": non-empty string}: only from placed, reviewed or
cosigned; the prescriber cannot void the same order; missing reason -> 422 reason_required -> 200 voided
(stores voided_by, void_reason). Later transitions on a voided order are 409 invalid_transition.
Wrong state on any transition -> 409 invalid_transition. GET /orders/{id} -> 200 row (any authenticated
role). Rows include id, encounter_id, zone, drug, dose_mcg, status, placed_by, reviewed_by, cosigned_by,
administered_by, voided_by, void_reason, payload_hash, created_at, updated_at.

## G5 - weight-based dose bounds and allergy block (medsd)

POST /orders/{id}/administer (role nurse), body {"idempotency_key": string, optional "simulate":
"outbox_fail"}. The order must be cosigned (otherwise 409 invalid_transition). The current weight is the
weight_kg of the encounter's latest triage version; no triage -> 409 weight_missing, weight outside 1..300
-> 422 weight_out_of_range. The dose is the order dose_mcg; it must be <= weight_kg * 10 (inclusive), else
422 dose_exceeds_limit and no administration is stored. An active allergy (latest version of a substance
has status active) whose substance equals the order drug case-insensitively blocks administration with 409
allergy_conflict; after a refuted version is appended, the same order may be administered. 201 on success.

## G6 - concurrent administration and idempotent replay (medsd)

The idempotency_key is globally unique. Compute a payload hash over the order id, the order dose, the
current weight and the order payload_hash.
- Replaying an existing key with an identical order id and identical payload hash returns 200 {"duplicate":
  true, "administration": existing row} and creates nothing new (the order row stays administered).
- Reusing the key with a different order or a changed payload (for example a new triage weight) is 409
  idempotency_conflict.
- Two concurrent requests with different keys for one order: exactly one 201 and one 409
  already_administered (or invalid_transition); the database partial unique index
  administrations_one_effective allows at most one effective row per order.
- Two concurrent requests with the same key for a fresh order: both succeed (one 201, one 200 duplicate or
  both 200/201) and exactly one row exists.
- Administering an already administered order with a new key is 409 already_administered.
- Success body: 201 {"duplicate": false, "administration": row, "order": row}. Administration rows carry
  id, order_id, encounter_id, idempotency_key, payload_hash, dose_mcg, weight_kg, nurse_id, effective,
  created_at.

## G7 - transactional outbox and Kafka relay (medsd)

The administration insert, the order status update, the audit append and the outbox insert happen in one
PostgreSQL transaction. The outbox row uses topic resus.order.administered and key = order id, with a JSON
payload containing event, order_id, encounter_id, dose_mcg, weight_kg, nurse_id, at.
- If body.simulate is "outbox_fail", the outbox insert must fail (the fixed CHECK constraint on outbox.topic
  rejects the topic value "fail"): answer 503 outbox_failed and roll back everything - no administration
  row, order still cosigned, no outbox row, no audit entry. The same idempotency_key may be retried after
  removing simulate.
- A background relay (internal/core/relay.go, started by medsd) publishes unpublished outbox rows to Kafka
  topic resus.events and then stamps published_at. The grader waits for published_at and consumes the
  message with key = order id. Do not publish before the transaction commits.

## G8 - critical value notification, acknowledgement, timeout escalation (cutoverd)

POST /critical (roles physician, nurse), body {"id": optional, "encounter_id", "analyte", "value",
"notified_to": staff id, "at": optional UTC timestamp}. 201 row with created_at = at (or now). Missing
notified_to -> 422 missing_field detail "notified_to".
POST /critical/{id}/ack (roles physician, nurse), body {"at": optional UTC}. Only the notified_to actor may
acknowledge; anyone else -> 403 not_recipient (and the denial is audited). If the value was already
escalated -> 409 already_escalated. If the same actor acknowledged before -> 200 {"duplicate": true}.
Ack time before notification -> 422 ack_before_notify. Ack later than 15 minutes after notification ->
409 ack_window_expired. Acknowledgement appends an "acked" event and stores ack_by/ack_at.
POST /critical/sweep (roles physician, nurse, auditor), body {"now": UTC}. Every unacknowledged,
unescalated value strictly older than 15 minutes at "now" is escalated: escalated_at = created_at + 15
minutes, escalated_to = "rapid_response", an "escalated" event is appended and audited. Exactly 15 minutes
is not yet escalated. -> 200 {"escalated": n, "ids": [...]}.
GET /critical/{id} -> 200 {"critical": row, "events": [{"id", "event", "actor", "at", "detail"}...]}
(events ordered by id; a fresh notification has event "notified").

## G9 - transfer / cath-lab handoff with dual signatures and zone lock (cutoverd + shared checks)

POST /transfers (roles physician, nurse), body {"id": optional, "encounter_id", "to_zone"}. 201 pending_from
with from_zone = encounter current_zone. A second active (pending_from/pending_to) transfer for the same
encounter is 409 transfer_active. While a transfer is active, every clinical write (triage version, new
order) in the source zone is 409 zone_locked. After completion the encounter current_zone becomes to_zone;
writes naming any other zone are 409 zone_readonly.
POST /transfers/{id}/sign-from (roles physician, nurse): only pending_from (else 409 invalid_transition);
the requester cannot sign (409 same_actor) -> pending_to. POST /transfers/{id}/sign-to (roles physician,
nurse): only pending_to (sign-from must come first; otherwise 409 invalid_transition); the receiver must
differ from both requester and sign-from signer (409 same_actor) -> completed and the encounter zone
changes. GET /transfers/{id} -> 200 row.

## G10 - role/purpose minimum disclosure (cutoverd)

GET /patients/{id}/disclosure?purpose=<purpose> with X-Actor-Id / X-Actor-Role headers. Missing actor -> 401
unauthenticated; missing purpose -> 422 missing_purpose. Allowed role/purpose pairs and returned "fields"
object (exact key set):
- physician or nurse + treatment: patient_id, name, dob, sex, mrn, blood_type, encounters
  (each {encounter_id, arrival_ts, current_zone}), allergies (latest version per substance:
  {substance, reaction, status})
- billing + billing: patient_id, name, dob, mrn, encounters (each {encounter_id, arrival_ts} only)
- researcher + research: subject_pseudo (first 16 hex chars of sha256("resus-pseudo:"+patient_id)),
  age_band (0-17, 18-39, 40-64, 65+ relative to 2026-12-31), sex, encounter_count
- auditor + audit: patient_id, encounter_count
Any other role/purpose pair (for example billing+treatment, physician+research, researcher+billing) is
403 forbidden_purpose. Every request, allowed or denied, appends one access_log row (actor_id, role,
purpose, patient_id, outcome allowed|denied, fields, at). Unknown patient -> 404 patient_not_found.

## G11 - append-only audit hash chain (all services, verify in cutoverd)

Every mutating domain action appends one audit_log row in the same transaction as the change, using the
shared core.Audit helper: seq = head.seq+1, at is a UTC text timestamp, prev_hash = previous hash (64
zeros for seq 1), and hash = sha256(prev_hash + newline + JSON of {seq, at, actor, action, entity, detail,
prev_hash}) with the fields in that order. audit_head(id=1, seq, hash) is updated under a row lock so
concurrent writers serialise. Action names used by the reference: triage.versioned, allergy.versioned,
clock.anchored, green.activated, order.placed, order.reviewed, order.cosigned, order.voided,
order.administered, critical.notified, critical.acked, critical.escalated, transfer.requested,
transfer.from_signed, transfer.completed, access.allowed, access.denied, migration.run,
migration.reconcile, cutover.applied, cutover.rolled_back.
GET /audit/verify (roles auditor, admin) -> 200 {"ok": bool, "count": n, "first_bad_seq": k, "reason":
code}. It must recompute every row from the stored columns, detect a sequence gap (reason seq_gap,
first_bad_seq = first missing position), a prev_hash mismatch (prev_mismatch), a content/hash mismatch
(hash_mismatch at that seq), and a mismatch between the chain tail and the sealed audit_head (head_mismatch,
first_bad_seq = row count + 1). The grader tampers with audit_log directly (modify, delete, insert, reorder,
gap, tail delete) and expects the right reason.

## G12 - legacy continuation migration, per-key reconciliation, cutover and rollback (cutoverd)

The frozen MySQL fixture has patients_legacy and encounters_legacy (8 and 12 synthetic rows). The legacy
DSN is in RESUS_MYSQL_DSN (root, so read_only can be toggled). Roles for all migration routes: admin,
migration_officer.
POST /migration/run body {"batch": 1..500}: pull at most batch patients with patient_id > patient_cursor
ordered by patient_id and at most batch encounters with enc_id > encounter_cursor ordered by enc_id, upsert
them into migrated_patients / migrated_encounters (sha256 content hashes; see below), advance the cursors
and counts, and set completed=true only when a run returns fewer than batch rows for BOTH tables. Each run
clears last_reconcile_ok. Re-running after completion must not duplicate or lose rows. 409 cutover_applied
if cutover is already on. Row hash: sha256 of fields joined by \x1f:
  patient: patient_id, name, dob (YYYY-MM-DD), sex, mrn, revision
  encounter: enc_id, patient_id, arrival_ts as YYYY-MM-DDTHH:MM:SSZ in UTC, zone, acuity, note, revision
POST /migration/reconcile: recompute source and target hashes per key; return 200 {"ok": bool, "counts":
{source_patients, target_patients, source_encounters, target_encounters}, "missing": [...], "extra": [...],
"mismatched": [...]} and persist last_reconcile_ok plus a reconcile_runs row.
POST /migration/cutover: requires an unlocked state; if not completed -> 409 migration_incomplete. It must
run a fresh reconciliation; when that fails -> 409 reconcile_failed and the legacy database stays writable.
When clean it enables read_only and super_read_only on MySQL (so even root receives an error on writes,
MySQL error 1290), sets cutover=true, audits cutover.applied and returns 200 {"cutover": true, ...}.
POST /migration/rollback: disables both read-only flags, clears cutover and last_reconcile_ok, audits
cutover.rolled_back. GET /migration/state returns the state row. While cutover is on, /migration/run is
409 cutover_applied. After rollback the legacy tables are writable again.

## What the grader does

checks/grade.py runs 12 groups (G1..G12) black-box over HTTP against the three services, plus direct
PostgreSQL/MySQL/Kafka observation and tampering. Each group resets both databases to the fixed seed
(all tables truncated and re-seeded; legacy read-only flags cleared) and then checks the invariants above.
A group passes only if every assertion in it passes. The starter skeleton answers 501 everywhere and must
score 0/12; the reference solution scores 12/12. checks/mutate.sh and mutants/ are grader-author tooling.

Do not modify checks/, ops/, environment/seed/, solution/, or the compose files. Implement your changes in
environment/services (internal/triage/triage.go, internal/meds/meds.go, internal/cutover/*.go and, only if
needed, shared helpers in internal/core without breaking the append-only chain or the outbox relay).
