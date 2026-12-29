-- ResusLedger target schema (PostgreSQL 18). All data is synthetic.
CREATE TABLE patients (
  patient_id text PRIMARY KEY,
  name       text NOT NULL,
  dob        date NOT NULL,
  sex        text NOT NULL,
  mrn        text NOT NULL UNIQUE,
  blood_type text
);

CREATE TABLE encounters (
  encounter_id text PRIMARY KEY,
  patient_id   text NOT NULL REFERENCES patients(patient_id),
  arrival_ts   timestamptz NOT NULL,
  current_zone text NOT NULL DEFAULT 'ED',
  status       text NOT NULL DEFAULT 'open'
);

CREATE TABLE triage_versions (
  id              text PRIMARY KEY,
  encounter_id    text NOT NULL,
  version         int NOT NULL,
  acuity          int NOT NULL,
  chief_complaint text NOT NULL DEFAULT '',
  vitals          jsonb NOT NULL,
  zone            text NOT NULL,
  author_id       text NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (encounter_id, version)
);

CREATE TABLE allergy_versions (
  id           text PRIMARY KEY,
  encounter_id text NOT NULL,
  version      int NOT NULL,
  substance    text NOT NULL,
  reaction     text NOT NULL DEFAULT '',
  status       text NOT NULL,
  author_id    text NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (encounter_id, version)
);

CREATE TABLE clock_anchors (
  id           text PRIMARY KEY,
  encounter_id text NOT NULL,
  kind         text NOT NULL,
  ts           timestamptz NOT NULL,
  seq          int NOT NULL,
  supersedes   text,
  author_id    text NOT NULL,
  reason       text NOT NULL DEFAULT '',
  created_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (encounter_id, kind, seq)
);

CREATE TABLE green_activations (
  id             text PRIMARY KEY,
  encounter_id   text NOT NULL,
  dedupe_key     text NOT NULL UNIQUE,
  activated_at   timestamptz NOT NULL,
  window_minutes int NOT NULL DEFAULT 30,
  source         text NOT NULL DEFAULT 'triage',
  created_by     text NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE orders (
  id              text PRIMARY KEY,
  encounter_id    text NOT NULL,
  zone            text NOT NULL,
  drug            text NOT NULL,
  dose_mcg        int NOT NULL,
  status          text NOT NULL,
  placed_by       text NOT NULL,
  reviewed_by     text,
  cosigned_by     text,
  administered_by text,
  voided_by       text,
  void_reason     text,
  payload_hash    text NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE administrations (
  id              text PRIMARY KEY,
  order_id        text NOT NULL,
  encounter_id    text NOT NULL,
  idempotency_key text NOT NULL UNIQUE,
  payload_hash    text NOT NULL,
  dose_mcg        int NOT NULL,
  weight_kg       int NOT NULL,
  nurse_id        text NOT NULL,
  effective       boolean NOT NULL DEFAULT true,
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX administrations_one_effective ON administrations(order_id) WHERE effective;

CREATE TABLE outbox (
  id           bigserial PRIMARY KEY,
  topic        text NOT NULL CHECK (topic <> 'fail'),
  key          text NOT NULL,
  payload      jsonb NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  published_at timestamptz
);

CREATE TABLE critical_values (
  id           text PRIMARY KEY,
  encounter_id text NOT NULL,
  analyte      text NOT NULL,
  value        text NOT NULL,
  notified_to  text NOT NULL,
  created_at   timestamptz NOT NULL,
  ack_by       text,
  ack_at       timestamptz,
  escalated_at timestamptz,
  escalated_to text
);

CREATE TABLE critical_events (
  id       bigserial PRIMARY KEY,
  value_id text NOT NULL,
  event    text NOT NULL,
  actor    text NOT NULL,
  at       timestamptz NOT NULL,
  detail   jsonb NOT NULL DEFAULT '{}'::jsonb
);

CREATE TABLE transfers (
  id             text PRIMARY KEY,
  encounter_id   text NOT NULL,
  from_zone      text NOT NULL,
  to_zone        text NOT NULL,
  status         text NOT NULL,
  requested_by   text NOT NULL,
  from_signed_by text,
  from_signed_at timestamptz,
  to_signed_by   text,
  to_signed_at   timestamptz,
  created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE access_log (
  id         bigserial PRIMARY KEY,
  actor_id   text NOT NULL,
  role       text NOT NULL,
  purpose    text NOT NULL,
  patient_id text NOT NULL,
  outcome    text NOT NULL,
  fields     jsonb NOT NULL DEFAULT '[]'::jsonb,
  at         timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE audit_log (
  seq       bigint PRIMARY KEY,
  at        text NOT NULL,
  actor     text NOT NULL,
  action    text NOT NULL,
  entity    text NOT NULL,
  detail    text NOT NULL,
  prev_hash text NOT NULL,
  hash      text NOT NULL
);

CREATE TABLE audit_head (
  id   int PRIMARY KEY CHECK (id = 1),
  seq  bigint NOT NULL,
  hash text NOT NULL
);
INSERT INTO audit_head(id, seq, hash) VALUES (1, 0, repeat('0', 64));

CREATE TABLE migrated_patients (
  patient_id  text PRIMARY KEY,
  name        text NOT NULL,
  dob         date NOT NULL,
  sex         text NOT NULL,
  mrn         text NOT NULL,
  revision    int NOT NULL,
  hash        text NOT NULL,
  migrated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE migrated_encounters (
  enc_id      text PRIMARY KEY,
  patient_id  text NOT NULL,
  arrival_ts  timestamptz NOT NULL,
  zone        text NOT NULL,
  acuity      int NOT NULL,
  note        text NOT NULL,
  revision    int NOT NULL,
  hash        text NOT NULL,
  migrated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE migration_state (
  id                  int PRIMARY KEY CHECK (id = 1),
  patient_cursor      text NOT NULL DEFAULT '',
  encounter_cursor    text NOT NULL DEFAULT '',
  patients_migrated   bigint NOT NULL DEFAULT 0,
  encounters_migrated bigint NOT NULL DEFAULT 0,
  completed           boolean NOT NULL DEFAULT false,
  last_reconcile_ok   boolean NOT NULL DEFAULT false,
  last_reconcile_at   text,
  cutover             boolean NOT NULL DEFAULT false
);
INSERT INTO migration_state(id) VALUES (1);

CREATE TABLE reconcile_runs (
  id     bigserial PRIMARY KEY,
  at     text NOT NULL,
  ok     boolean NOT NULL,
  detail jsonb NOT NULL
);

-- Append-only history tables: even a direct UPDATE or DELETE is rejected.
CREATE OR REPLACE FUNCTION forbid_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'append_only table %: % is forbidden', TG_TABLE_NAME, TG_OP;
END $$;

CREATE TRIGGER triage_versions_append_only BEFORE UPDATE OR DELETE ON triage_versions FOR EACH ROW EXECUTE FUNCTION forbid_mutation();
CREATE TRIGGER allergy_versions_append_only BEFORE UPDATE OR DELETE ON allergy_versions FOR EACH ROW EXECUTE FUNCTION forbid_mutation();
CREATE TRIGGER clock_anchors_append_only BEFORE UPDATE OR DELETE ON clock_anchors FOR EACH ROW EXECUTE FUNCTION forbid_mutation();
CREATE TRIGGER administrations_append_only BEFORE UPDATE OR DELETE ON administrations FOR EACH ROW EXECUTE FUNCTION forbid_mutation();
CREATE TRIGGER critical_events_append_only BEFORE UPDATE OR DELETE ON critical_events FOR EACH ROW EXECUTE FUNCTION forbid_mutation();
