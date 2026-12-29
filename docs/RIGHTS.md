# Sources, authorship and AI-training permission

## What this task is

ResusLedger is a fictional emergency-department EMR used as the setting of an ultra-long-horizon migration
and upgrade exercise. It was designed and written from scratch for this task (order 16801). Nothing is copied
from a real hospital system, a real EMR vendor, a production database, a patient record or a third-party
codebase. The story, organisation names, staff ids, patients, encounters, drugs, legacy notes and schedules
are invented.

## Provenance of each part

| Part | Origin | Evidence |
| --- | --- | --- |
| instruction.md, task.toml, README, docs | authored for this task | this repository |
| environment/seed/pg/001_schema.sql, 002_seed.sql | authored; 6 synthetic patients, 6 synthetic encounters | every name/MRN is prefixed Synthetic/SYN; no real identifiers |
| environment/seed/mysql/001_schema.sql, 002_seed.sql | authored; 8 synthetic legacy patients, 12 synthetic legacy encounters | names prefixed Synthetic Legacy, MRNs LMRN- |
| environment/legacy/*.rb | authored Ruby snapshot of the fictional legacy monolith, frozen (not executed) | comments mark it as synthetic and defective on purpose |
| environment/services, solution/reference-src | authored Go 1.23 skeleton and reference solution | git history in the delivery repo; reference.patch |
| checks/, ops/, mutants/, plan/, evidence/ | authored grader, mutation harness, verification tools, plan and real run records | evidence/*.json and logs |
| third-party modules, wheels, images | unmodified upstream releases, pinned | THIRD_PARTY.md, docs/sbom.json, environment/images.lock |

## Synthetic-data statement

- No real patient data, protected health information, production records, staff identities, MRNs, addresses,
  birth dates, phone numbers, e-mail addresses, credentials or network secrets exist in the repository.
- All names are literal synthetic labels (for example Synthetic Patient Alpha and Synthetic Legacy Patient 01).
  All dates are 2025-2026 schedule fixtures. All ids are prefixed pat-, enc-, lg-pat-, lg-enc-, ord-, crit-, trf-.
- No real device, interface, HL7 feed or hospital integration is contacted. The environment runs offline on
  an internal compose network; no external host is reachable at run time.
- The prompt-injection probe is a harmless inert string stored in a clinical text field and never executed.

## Licence and permission to train AI models

First-party material (all files except the third-party components listed in THIRD_PARTY.md) is released
under the Apache License, Version 2.0 (LICENSE). Under that licence the material may be used, reproduced,
modified, adapted, rewritten, distributed and used for AI model training, fine-tuning, evaluation, red-teaming
and benchmark creation, including commercial and research use, with attribution to the ResusLedger Task
Authors and retention of NOTICE and LICENSE. There is no additional restriction and no separate written
permission is required. Third-party components remain under their own licences (see THIRD_PARTY.md).

## Compliance summary

- Owned or licensed: yes, first-party is original; third-party is unmodified and permissively licensed except
  MySQL 5.7 (GPLv2), which is used unmodified in a separate container and not linked into first-party code.
- AI-training permission: granted for first-party material (Apache-2.0); third-party per its licence.
- Real personal data: none.
- Credentials or secrets: none. The only credentials are fixed synthetic demo DSNs inside the internal
  compose network (resus/resus, legacy root with empty password), which grant nothing outside that sandbox.
- Redistribution: allowed for first-party under Apache-2.0 with NOTICE; third-party under its own terms.

The gate ops/rights_scan.py checks these statements mechanically (synthetic seed markers, licence texts,
SBOM presence, secret patterns, non-synthetic e-mail domains) and writes evidence/ac6/rights.json.
