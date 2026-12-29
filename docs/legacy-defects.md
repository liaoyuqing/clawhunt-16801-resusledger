# Legacy defects that the new platform removes

The frozen legacy Ruby snapshot (environment/legacy) and the MySQL fixture (legacy_resus) encode the old
behaviour. The new Go services must not reproduce these defects; each one is covered by a grading group.

| Group | Legacy behaviour | New invariant |
| --- | --- | --- |
| G1 | TriageNote.update! overwrites one row; NULL conflates empty and missing | Append-only triage/allergy version chains; empty string distinct from missing; PUT rejected; DB trigger |
| G2 | Local Time strings, corrections overwrite the value | UTC-only anchors, append-only correction rows with reason and supersedes link; DB trigger |
| G3 | Every activation inserts; no dedupe key or window | Idempotent dedupe_key, 30 minute exclusive window in both directions, cross-encounter key reuse rejected |
| G4 | One mutable order row; same clinician can review and co-sign; no state machine | placed -> reviewed -> cosigned -> administered state machine; distinct actors; role checks; void with reason |
| G5 | Float doses, no allergy enforcement | Integer microgram dose 1..5000, <= 10 mcg/kg of latest triage weight, active allergy blocks the drug |
| G6 | No row lock, no idempotency key; retries duplicate administrations | Row lock + payload hash + unique key; duplicate replay 200; conflicting replay 409; one effective row per order |
| G7 | Outbox written after commit, not atomic | Administration, order update, audit and outbox in one transaction; CHECK failure rolls everything back; relay publishes after commit |
| G8 | Critical values are free-text notes | Notify/ack with recipient identity, 15-minute window, sweep escalation, immutable events and audit trail |
| G9 | Transfer overwrites zone silently; no signatures | Dual distinct signatures in order, active-transfer zone lock, old zone read-only after completion |
| G10 | Any authenticated user sees the whole patient row | Role + purpose matrix with exact minimum field sets, 403 denied combos, every access logged |
| G11 | Audit table has no chain | sha256 hash chain with prev_hash and sealed head; verifier detects modify, delete, insert, reorder, gap and tail delete |
| G12 | Timestamp-window export, no cursor, no reconciliation | Keyset continuation by stable key, upsert with content hashes, per-key reconciliation, mismatch blocks cutover, read-only legacy freeze and rollback |

The reference solution shows the intended implementation; the 32 single-point mutants in mutants/ show
that the grader detects regressions in every one of these areas.
