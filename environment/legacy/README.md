# Legacy ResusLedger monolith (frozen behavioural reference)

This directory is a small **synthetic** Ruby snapshot of the fictional legacy emergency EMR that the new Go
services replace. It is kept read-only and **is not started** by the task environment. The MySQL 5.7
fixture (database legacy_resus, seeded by environment/seed/mysql) is the frozen source of truth for the
migration; these files only explain where the old behaviour came from and which defects the new platform
must remove. Ruby 3.2 syntax is shown for fidelity; no Ruby runtime, gem or Rails framework is required.

Known legacy defects (each maps to a grading group in the new platform):

- G1: TriageNote.update! overwrites the single row in place, so prior acuity and vitals are lost.
- G2: Clock stamps are stored as local Time strings without a zone; corrections overwrite the previous value.
- G3: Green-channel activation always inserts, never deduplicates and never checks the 30 minute window.
- G4: an order is a single mutable row; the same clinician may review, co-sign and administer it, and there is no
  state machine.
- G5: doses are floats in arbitrary units and allergy rows are informational only.
- G6: administration is a plain INSERT with no row lock and no idempotency key.
- G7: the outbox table is written in a second transaction after the administration commits (not atomic).
- G8: critical values are a note; there is no acknowledgement, timeout or escalation.
- G9: transfers overwrite the encounter zone directly and both signatures are optional.
- G10: any authenticated user can read the whole patient row for any purpose.
- G11: the audit table has no hash chain, so edits and deletions are invisible.
- G12: export_legacy.rb dumps rows with one SELECT and a timestamp filter, which loses or duplicates rows on
  retry and performs no reconciliation before cutover.

All names, ids, notes and dates in this snapshot are synthetic fixtures.
