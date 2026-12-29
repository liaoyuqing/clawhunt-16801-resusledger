#!/usr/bin/env python3
"""ResusLedger black-box grader: 12 invariant groups over HTTP + PostgreSQL/MySQL/Kafka.

Modes:
  python grade.py --label ref --out /evidence/ac2/grade-ref.json     # all 12 groups
  python grade.py --group G1 --out /evidence/ac3/mutants/M01.json    # single group (mutation runs)
  python grade.py --summary ref.json empty.json --out grade.json     # combined evidence
"""
import argparse
import json
import os
import sys
import time
import traceback
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone

import pg8000.dbapi
import pymysql

TRIAGE = os.getenv("RESUS_TRIAGED_URL", "http://triaged:8081")
MEDS = os.getenv("RESUS_MEDSD_URL", "http://medsd:8082")
CUTOVER = os.getenv("RESUS_CUTOVERD_URL", "http://cutoverd:8083")
PG_CFG = dict(
    host=os.getenv("RESUS_PG_HOST", "postgres"),
    port=int(os.getenv("RESUS_PG_PORT", "5432")),
    user=os.getenv("RESUS_PG_USER", "resus"),
    password=os.getenv("RESUS_PG_PASSWORD", "resus"),
    database=os.getenv("RESUS_PG_DB", "resusledger"),
)
MY_CFG = dict(
    host=os.getenv("RESUS_MYSQL_HOST", "mysql"),
    port=int(os.getenv("RESUS_MYSQL_PORT", "3306")),
    user=os.getenv("RESUS_MYSQL_USER", "root"),
    password=os.getenv("RESUS_MYSQL_PASSWORD", ""),
    database=os.getenv("RESUS_MYSQL_DB", "legacy_resus"),
    charset="utf8mb4",
    autocommit=True,
)
KAFKA = os.getenv("RESUS_KAFKA_BROKERS", "kafka:9092")

SEED_PATIENTS = """
 ('pat-001', 'Synthetic Patient Alpha', '1970-01-15', 'F', 'SYN-0001', 'O+'),
 ('pat-002', 'Synthetic Patient Bravo', '1982-06-02', 'M', 'SYN-0002', 'A+'),
 ('pat-003', 'Synthetic Patient Charlie', '1994-11-23', 'F', 'SYN-0003', 'B+'),
 ('pat-004', 'Synthetic Patient Delta', '1957-03-08', 'M', 'SYN-0004', 'O-'),
 ('pat-005', 'Synthetic Patient Echo', '2004-09-19', 'F', 'SYN-0005', 'AB+'),
 ('pat-006', 'Synthetic Patient Foxtrot', '2012-02-29', 'M', 'SYN-0006', 'A-')
"""
SEED_ENCOUNTERS = """
 ('enc-001', 'pat-001', '2026-01-04T08:00:00Z', 'ED', 'open'),
 ('enc-002', 'pat-002', '2026-01-04T08:05:00Z', 'ED', 'open'),
 ('enc-003', 'pat-003', '2026-01-04T08:10:00Z', 'ED', 'open'),
 ('enc-004', 'pat-004', '2026-01-04T08:15:00Z', 'ED', 'open'),
 ('enc-005', 'pat-005', '2026-01-04T08:20:00Z', 'ED', 'open'),
 ('enc-006', 'pat-006', '2026-01-04T08:25:00Z', 'ED', 'open')
"""
PG_TABLES = (
    "triage_versions, allergy_versions, clock_anchors, green_activations, orders, "
    "administrations, outbox, critical_values, critical_events, transfers, access_log, "
    "audit_log, audit_head, migrated_patients, migrated_encounters, migration_state, "
    "reconcile_runs, encounters, patients"
)


def pg():
    c = pg8000.dbapi.connect(**PG_CFG, timeout=20)
    c.autocommit = True
    return c


def my():
    return pymysql.connect(**MY_CFG, connect_timeout=10)


def q_all(sql, args=None):
    c = pg()
    try:
        cur = c.cursor()
        cur.execute(sql, args or ())
        return cur.fetchall()
    finally:
        c.close()


def q_one(sql, args=None):
    rows = q_all(sql, args)
    return rows[0] if rows else None


def q_exec(sql, args=None):
    c = pg()
    try:
        cur = c.cursor()
        cur.execute(sql, args or ())
    finally:
        c.close()


def reset():
    c = pg()
    try:
        cur = c.cursor()
        cur.execute("TRUNCATE " + PG_TABLES + " RESTART IDENTITY")
        cur.execute(
            "INSERT INTO patients(patient_id, name, dob, sex, mrn, blood_type) VALUES "
            + SEED_PATIENTS
        )
        cur.execute(
            "INSERT INTO encounters(encounter_id, patient_id, arrival_ts, current_zone, status) VALUES "
            + SEED_ENCOUNTERS
        )
        cur.execute("INSERT INTO audit_head(id, seq, hash) VALUES (1, 0, repeat('0', 64))")
        cur.execute("INSERT INTO migration_state(id) VALUES (1)")
    finally:
        c.close()
    m = my()
    try:
        with m.cursor() as mc:
            mc.execute("SET GLOBAL super_read_only=OFF")
            mc.execute("SET GLOBAL read_only=OFF")
            mc.execute("DELETE FROM encounters_legacy WHERE enc_id=%s", ("lg-enc-900",))
    finally:
        m.close()


def http(method, url, body=None, actor=None, role=None, timeout=25):
    data = None if body is None else json.dumps(body).encode("utf-8")
    req = urllib.request.Request(url, data=data, method=method)
    if body is not None:
        req.add_header("Content-Type", "application/json")
    if actor is not None:
        req.add_header("X-Actor-Id", actor)
    if role is not None:
        req.add_header("X-Actor-Role", role)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8")
            return resp.status, (json.loads(raw) if raw else None)
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8")
        try:
            return e.code, json.loads(raw)
        except Exception:
            return e.code, {"raw": raw}


def vitals(weight=70, hr=80, **kw):
    v = {"hr": hr, "sbp": 120, "dbp": 80, "rr": 16, "spo2": 98, "temp_c": 37.1, "weight_kg": weight}
    v.update(kw)
    return v


def set_triage(enc, weight=70, acuity=2, zone="ED", actor="tn-1", role="triage_nurse", **kw):
    return http(
        "POST",
        TRIAGE + "/triage/" + enc + "/versions",
        {"acuity": acuity, "chief_complaint": "synthetic triage note", "vitals": vitals(weight, **kw), "zone": zone},
        actor,
        role,
    )


def new_order(enc, drug, dose, oid=None, zone="ED", place="dr-1", role="physician"):
    body = {"encounter_id": enc, "zone": zone, "drug": drug, "dose_mcg": dose}
    if oid:
        body["id"] = oid
    return http("POST", MEDS + "/orders", body, place, role)


def flow(enc, drug, dose, oid=None, zone="ED", place="dr-1", review="ph-1", cosign="dr-2"):
    """Place + pharmacist review + physician co-sign. Returns (status, order, failed_step)."""
    st, order = new_order(enc, drug, dose, oid, zone, place)
    if st != 201:
        return st, order, "place"
    oid2 = order["id"]
    st2, j2 = http("POST", MEDS + "/orders/" + oid2 + "/review", {}, review, "pharmacist")
    if st2 != 200:
        return st2, j2, "review"
    st3, j3 = http("POST", MEDS + "/orders/" + oid2 + "/cosign", {}, cosign, "physician")
    return st3, j3, None


def administer(oid, key, nurse="n-1", simulate=None):
    body = {"idempotency_key": key}
    if simulate:
        body["simulate"] = simulate
    return http("POST", MEDS + "/orders/" + oid + "/administer", body, nurse, "nurse")


def verify_chain():
    return http("GET", CUTOVER + "/audit/verify", None, "aud-1", "auditor")


# ------------------------------------------------------------------ G1
def g1():
    reset()
    ck = []
    st, j = set_triage("enc-001", 70, 2)
    ck.append(("triage_v1_created", st == 201 and j.get("version") == 1, "status=%s version=%s" % (st, j.get("version"))))
    st2, j2 = set_triage("enc-001", 72, 3, actor="tn-2", hr=88)
    ck.append(("triage_v2_appended", st2 == 201 and j2.get("version") == 2, "status=%s version=%s" % (st2, j2.get("version"))))
    st3, j3 = http("GET", TRIAGE + "/triage/enc-001/versions", None, "tn-1", "triage_nurse")
    versions = j3.get("versions", []) if st3 == 200 else []
    ck.append((
        "version_chain_kept",
        st3 == 200 and [v.get("version") for v in versions] == [1, 2] and versions[1]["vitals"].get("weight_kg") == 72 and versions[0]["vitals"].get("weight_kg") == 70,
        "status=%s versions=%s" % (st3, [v.get("version") for v in versions]),
    ))
    st4, j4 = http("GET", TRIAGE + "/triage/enc-001/current", None, "tn-1", "triage_nurse")
    ck.append(("current_is_latest", st4 == 200 and j4.get("version") == 2, "status=%s version=%s" % (st4, j4.get("version"))))
    st5, j5 = http("PUT", TRIAGE + "/triage/enc-001/versions", {"acuity": 1}, "tn-1", "triage_nurse")
    ck.append(("overwrite_rejected", st5 == 409 and j5.get("error") == "overwrite_forbidden", "status=%s err=%s" % (st5, j5.get("error"))))
    st6, j6 = http("GET", TRIAGE + "/triage/enc-001/versions", None, "tn-1", "triage_nurse")
    ck.append(("overwrite_did_not_add_version", st6 == 200 and len(j6.get("versions", [])) == 2, "count=%s" % len(j6.get("versions", []))))
    vmiss = vitals(70)
    del vmiss["weight_kg"]
    st7, j7 = http("POST", TRIAGE + "/triage/enc-002/versions", {"acuity": 2, "vitals": vmiss, "zone": "ED"}, "tn-1", "triage_nurse")
    ck.append(("missing_field_distinct", st7 == 422 and j7.get("error") == "missing_field" and "weight_kg" in str(j7.get("detail")), "status=%s err=%s detail=%s" % (st7, j7.get("error"), j7.get("detail"))))
    st8, j8 = http("POST", TRIAGE + "/triage/enc-002/versions", {"acuity": 2, "vitals": vitals(70, hr=""), "zone": "ED"}, "tn-1", "triage_nurse")
    ck.append(("empty_string_is_not_missing", st8 == 422 and j8.get("error") == "empty_field", "status=%s err=%s" % (st8, j8.get("error"))))
    st9, j9 = http("POST", TRIAGE + "/triage/enc-002/versions", {"acuity": 2, "vitals": vitals(70, hr="72"), "zone": "ED"}, "tn-1", "triage_nurse")
    ck.append(("typed_vital_rejected", st9 == 422 and j9.get("error") == "invalid_field", "status=%s err=%s" % (st9, j9.get("error"))))
    st10, a1 = http("POST", TRIAGE + "/allergy/enc-001/versions", {"substance": "penicillin", "reaction": "rash", "status": "active"}, "tn-1", "triage_nurse")
    ck.append(("allergy_v1_active", st10 == 201 and a1.get("version") == 1 and a1.get("status") == "active", "status=%s body=%s" % (st10, a1)))
    st11, a2 = http("POST", TRIAGE + "/allergy/enc-001/versions", {"substance": "penicillin", "reaction": "", "status": "refuted"}, "tn-1", "triage_nurse")
    ck.append(("allergy_v2_refuted_empty_reaction_ok", st11 == 201 and a2.get("version") == 2 and a2.get("reaction") == "", "status=%s body=%s" % (st11, a2)))
    st12, al = http("GET", TRIAGE + "/allergy/enc-001/versions", None, "tn-1", "triage_nurse")
    av = al.get("versions", []) if st12 == 200 else []
    ck.append(("allergy_chain_latest_refuted", st12 == 200 and len(av) == 2 and av[-1].get("status") == "refuted", "status=%s count=%s" % (st12, len(av))))
    st13, j13 = http("POST", TRIAGE + "/allergy/enc-001/versions", {"reaction": "", "status": "active"}, "tn-1", "triage_nurse")
    ck.append(("allergy_missing_substance", st13 == 422 and j13.get("error") == "missing_field" and j13.get("detail") == "substance", "status=%s err=%s detail=%s" % (st13, j13.get("error"), j13.get("detail"))))
    st14, j14 = http("POST", TRIAGE + "/allergy/enc-001/versions", {"substance": "", "reaction": "", "status": "active"}, "tn-1", "triage_nurse")
    ck.append(("allergy_empty_substance", st14 == 422 and j14.get("error") == "empty_field", "status=%s err=%s" % (st14, j14.get("error"))))
    st15, j15 = http("PUT", TRIAGE + "/allergy/enc-001/versions", {"substance": "penicillin"}, "tn-1", "triage_nurse")
    ck.append(("allergy_overwrite_rejected", st15 == 409 and j15.get("error") == "overwrite_forbidden", "status=%s err=%s" % (st15, j15.get("error"))))
    try:
        q_exec("UPDATE triage_versions SET acuity=1 WHERE encounter_id='enc-001'")
        trig_ok = False
        trig_detail = "update unexpectedly succeeded"
    except Exception as e:
        trig_ok = True
        trig_detail = str(e)[:120]
    ck.append(("db_trigger_blocks_update", trig_ok, trig_detail))
    return ck


# ------------------------------------------------------------------ G2
def g2():
    reset()
    ck = []
    t1 = "2026-01-04T09:00:00Z"
    st, j = http("POST", TRIAGE + "/clock/enc-001/anchors", {"kind": "arrival", "ts": t1}, "tn-1", "triage_nurse")
    ck.append(("arrival_anchor_created", st == 201 and j.get("seq") == 1 and j.get("kind") == "arrival", "status=%s body=%s" % (st, j)))
    st_dup, j_dup = http("POST", TRIAGE + "/clock/enc-001/anchors", {"kind": "arrival", "ts": t1}, "tn-1", "triage_nurse")
    ck.append(("second_initial_anchor_rejected", st_dup == 409 and j_dup.get("error") == "anchor_exists", "status=%s err=%s" % (st_dup, j_dup.get("error"))))
    st2, j2 = http("POST", TRIAGE + "/clock/enc-001/anchors", {"kind": "first_dose", "ts": "2026-01-04T09:10:00Z"}, "tn-1", "triage_nurse")
    ck.append(("first_dose_anchor_created", st2 == 201 and j2.get("seq") == 1, "status=%s body=%s" % (st2, j2)))
    st3, j3 = http("POST", TRIAGE + "/clock/enc-001/anchors", {"kind": "room_entry", "ts": "2026-01-04T09:00:00+08:00"}, "tn-1", "triage_nurse")
    ck.append(("non_utc_rejected", st3 == 422 and j3.get("error") == "non_utc_timestamp", "status=%s err=%s" % (st3, j3.get("error"))))
    aid = j.get("id")
    st4, j4 = http("POST", TRIAGE + "/clock/enc-001/anchors", {"kind": "arrival", "ts": "2026-01-04T08:55:00Z", "correction_of": aid, "reason": "clock synced to source system"}, "tn-1", "triage_nurse")
    ck.append(("correction_appended_with_reason", st4 == 201 and j4.get("seq") == 2 and j4.get("supersedes") == aid and j4.get("reason") != "", "status=%s body=%s" % (st4, j4)))
    st5, j5 = http("GET", TRIAGE + "/clock/enc-001/anchors", None, "tn-1", "triage_nurse")
    items = j5.get("items", []) if st5 == 200 else []
    cur = j5.get("current", {}) if st5 == 200 else {}
    ck.append((
        "history_kept_and_current_corrected",
        st5 == 200 and len(items) == 3 and cur.get("arrival", {}).get("ts", "").startswith("2026-01-04T08:55:00") and cur.get("first_dose", {}).get("seq") == 1,
        "status=%s items=%s current_arrival=%s" % (st5, len(items), (cur.get("arrival") or {}).get("ts")),
    ))
    st6, j6 = http("POST", TRIAGE + "/clock/enc-001/anchors", {"kind": "arrival", "ts": "2026-01-04T08:50:00Z", "correction_of": j4.get("id")}, "tn-1", "triage_nurse")
    ck.append(("correction_without_reason_rejected", st6 == 422 and j6.get("error") == "reason_required", "status=%s err=%s" % (st6, j6.get("error"))))
    st7, j7 = http("POST", TRIAGE + "/clock/enc-001/anchors", {"kind": "arrival", "ts": "2026-01-04T08:50:00Z", "correction_of": aid, "reason": "stale target"}, "tn-1", "triage_nurse")
    ck.append(("stale_correction_rejected", st7 == 409 and j7.get("error") == "stale_correction", "status=%s err=%s" % (st7, j7.get("error"))))
    st8, j8 = http("PUT", TRIAGE + "/clock/enc-001/anchors", {"kind": "arrival"}, "tn-1", "triage_nurse")
    st9, j9 = http("DELETE", TRIAGE + "/clock/enc-001/anchors", None, "tn-1", "triage_nurse")
    ck.append(("http_mutation_rejected", st8 == 409 and j8.get("error") == "append_only" and st9 == 409 and j9.get("error") == "append_only", "put=%s delete=%s" % (st8, st9)))
    try:
        q_exec("UPDATE clock_anchors SET ts=ts + interval '1 minute' WHERE encounter_id='enc-001'")
        trig_ok = False
        trig_detail = "update unexpectedly succeeded"
    except Exception as e:
        trig_ok = True
        trig_detail = str(e)[:120]
    ck.append(("db_trigger_blocks_anchor_update", trig_ok, trig_detail))
    return ck


# ------------------------------------------------------------------ G3
def g3():
    reset()
    ck = []
    t0 = "2026-01-04T10:00:00Z"
    st, j = http("POST", TRIAGE + "/green/enc-001/activate", {"dedupe_key": "green-enc1-a", "activated_at": t0}, "tn-1", "triage_nurse")
    act = j.get("activation", {}) if isinstance(j, dict) else {}
    ck.append(("first_activation_created", st == 201 and j.get("deduped") is False and act.get("window_minutes") == 30, "status=%s body=%s" % (st, j)))
    st2, j2 = http("POST", TRIAGE + "/green/enc-001/activate", {"dedupe_key": "green-enc1-a", "activated_at": "2026-01-04T10:05:00Z"}, "tn-1", "triage_nurse")
    ck.append(("same_key_is_idempotent", st2 == 200 and j2.get("deduped") is True and j2.get("activation", {}).get("id") == act.get("id"), "status=%s body=%s" % (st2, j2)))
    st3, j3 = http("POST", TRIAGE + "/green/enc-001/activate", {"dedupe_key": "green-enc1-b", "activated_at": "2026-01-04T10:29:59Z"}, "tn-1", "triage_nurse")
    ck.append(("window_inside_rejected", st3 == 409 and j3.get("error") == "window_conflict", "status=%s err=%s" % (st3, j3.get("error"))))
    st4, j4 = http("POST", TRIAGE + "/green/enc-001/activate", {"dedupe_key": "green-enc1-c", "activated_at": "2026-01-04T10:30:00Z"}, "tn-1", "triage_nurse")
    ck.append(("window_boundary_allowed", st4 == 201 and j4.get("deduped") is False, "status=%s body=%s" % (st4, j4.get("error"))))
    st5, j5 = http("POST", TRIAGE + "/green/enc-001/activate", {"dedupe_key": "green-enc1-d", "activated_at": "2026-01-04T09:45:00Z"}, "tn-1", "triage_nurse")
    ck.append(("window_is_absolute_symmetric", st5 == 409 and j5.get("error") == "window_conflict", "status=%s err=%s" % (st5, j5.get("error"))))
    st6, j6 = http("POST", TRIAGE + "/green/enc-002/activate", {"dedupe_key": "green-enc1-a", "activated_at": "2026-01-04T12:00:00Z"}, "tn-1", "triage_nurse")
    ck.append(("dedupe_key_not_reusable_across_encounters", st6 == 409 and j6.get("error") == "dedupe_key_reuse", "status=%s err=%s" % (st6, j6.get("error"))))
    st7, j7 = http("GET", TRIAGE + "/green/enc-001", None, "tn-1", "triage_nurse")
    ck.append(("activations_listed", st7 == 200 and len(j7.get("activations", [])) == 2, "status=%s count=%s" % (st7, len(j7.get("activations", [])))))
    ck.append(("dedupe_row_count", q_one("SELECT count(*) FROM green_activations WHERE encounter_id='enc-001'")[0] == 2, "db rows=%s" % (q_one("SELECT count(*) FROM green_activations WHERE encounter_id='enc-001'")[0],)))
    st8, j8 = http("POST", TRIAGE + "/green/enc-001/activate", {"activated_at": t0}, "tn-1", "triage_nurse")
    ck.append(("missing_dedupe_key_rejected", st8 == 422 and j8.get("error") == "missing_field", "status=%s err=%s" % (st8, j8.get("error"))))
    return ck


# ------------------------------------------------------------------ G4
def g4():
    reset()
    ck = []
    set_triage("enc-001", 70, 2)
    st, o = new_order("enc-001", "epinephrine", 100, oid="ord-g4-a")
    ck.append(("order_placed", st == 201 and o.get("status") == "placed" and o.get("placed_by") == "dr-1", "status=%s body=%s" % (st, o)))
    st2, j2 = http("POST", MEDS + "/orders/ord-g4-a/review", {}, "dr-1", "pharmacist")
    ck.append(("same_actor_review_rejected", st2 == 409 and j2.get("error") == "same_actor", "status=%s err=%s" % (st2, j2.get("error"))))
    st3, j3 = http("POST", MEDS + "/orders/ord-g4-a/administer", {"idempotency_key": "g4-skip"}, "n-1", "nurse")
    ck.append(("skip_level_administer_rejected", st3 == 409 and j3.get("error") == "invalid_transition", "status=%s err=%s" % (st3, j3.get("error"))))
    st4, j4 = http("POST", MEDS + "/orders/ord-g4-a/review", {}, "ph-1", "pharmacist")
    ck.append(("review_by_pharmacist", st4 == 200 and j4.get("status") == "reviewed" and j4.get("reviewed_by") == "ph-1", "status=%s body=%s" % (st4, j4)))
    st5, j5 = http("POST", MEDS + "/orders/ord-g4-a/cosign", {}, "ph-1", "physician")
    ck.append(("same_actor_cosign_rejected", st5 == 409 and j5.get("error") == "same_actor", "status=%s err=%s" % (st5, j5.get("error"))))
    st6, j6 = http("POST", MEDS + "/orders/ord-g4-a/cosign", {}, "n-2", "nurse")
    ck.append(("wrong_role_cosign_rejected", st6 == 403 and j6.get("error") == "forbidden_role", "status=%s err=%s" % (st6, j6.get("error"))))
    st7, j7 = http("POST", MEDS + "/orders/ord-g4-a/cosign", {}, "dr-2", "physician")
    ck.append(("cosign_by_second_physician", st7 == 200 and j7.get("status") == "cosigned" and j7.get("cosigned_by") == "dr-2", "status=%s body=%s" % (st7, j7)))
    st8, o8 = new_order("enc-002", "epinephrine", 100, oid="ord-g4-b")
    st9, j9 = http("POST", MEDS + "/orders/ord-g4-b/void", {}, "dr-3", "physician")
    ck.append(("void_requires_reason", st9 == 422 and j9.get("error") == "reason_required", "status=%s err=%s" % (st9, j9.get("error"))))
    st10, j10 = http("POST", MEDS + "/orders/ord-g4-b/void", {"reason": "duplicate order"}, "dr-1", "physician")
    ck.append(("prescriber_cannot_void", st10 == 409 and j10.get("error") == "same_actor", "status=%s err=%s" % (st10, j10.get("error"))))
    st11, j11 = http("POST", MEDS + "/orders/ord-g4-b/void", {"reason": "duplicate order"}, "dr-3", "physician")
    ck.append(("voided_by_other_physician", st11 == 200 and j11.get("status") == "voided" and j11.get("voided_by") == "dr-3", "status=%s body=%s" % (st11, j11)))
    st12, j12 = http("POST", MEDS + "/orders/ord-g4-b/review", {}, "ph-1", "pharmacist")
    ck.append(("voided_order_cannot_advance", st12 == 409 and j12.get("error") == "invalid_transition", "status=%s err=%s" % (st12, j12.get("error"))))
    st13, j13 = http("GET", MEDS + "/orders/ord-g4-a", None, "aud-1", "auditor")
    ck.append(("order_readback", st13 == 200 and j13.get("status") == "cosigned", "status=%s status_field=%s" % (st13, j13.get("status"))))
    return ck


# ------------------------------------------------------------------ G5
def g5():
    reset()
    ck = []
    setup = set_triage("enc-001", 20, 2)
    ck.append(("triage_weight_20", setup[0] == 201, "status=%s" % setup[0]))
    st, o, fail = flow("enc-001", "epinephrine", 150, oid="ord-g5-a")
    ck.append(("small_weight_order_ready", st == 200 and o.get("status") == "cosigned", "status=%s fail=%s body=%s" % (st, fail, o)))
    st2, j2 = administer("ord-g5-a", "g5-k1")
    ck.append(("dose_within_limit_administered", st2 == 201 and j2.get("administration", {}).get("dose_mcg") == 150 and j2.get("administration", {}).get("weight_kg") == 20, "status=%s body=%s" % (st2, j2)))
    st, o, fail = flow("enc-001", "epinephrine", 250, oid="ord-g5-b")
    st3, j3 = administer("ord-g5-b", "g5-k2")
    ck.append(("dose_above_weight_limit_rejected", st3 == 422 and j3.get("error") == "dose_exceeds_limit", "status=%s err=%s" % (st3, j3.get("error"))))
    ck.append(("rejected_dose_left_no_administration", q_one("SELECT count(*) FROM administrations WHERE order_id='ord-g5-b'")[0] == 0 and q_one("SELECT status FROM orders WHERE id='ord-g5-b'")[0] == "cosigned", "admins=%s status=%s" % (q_one("SELECT count(*) FROM administrations WHERE order_id='ord-g5-b'")[0], q_one("SELECT status FROM orders WHERE id='ord-g5-b'")[0])))
    st4, j4 = new_order("enc-002", "epinephrine", "150", oid="ord-g5-str")
    ck.append(("string_dose_rejected", st4 == 422 and j4.get("error") == "invalid_field", "status=%s err=%s" % (st4, j4.get("error"))))
    st5, j5 = new_order("enc-002", "epinephrine", 150.5, oid="ord-g5-flt")
    ck.append(("fractional_dose_rejected", st5 == 422 and j5.get("error") == "invalid_field", "status=%s err=%s" % (st5, j5.get("error"))))
    st6, j6 = new_order("enc-002", "epinephrine", 0, oid="ord-g5-zero")
    ck.append(("zero_dose_rejected", st6 == 422 and j6.get("error") == "invalid_field", "status=%s err=%s" % (st6, j6.get("error"))))
    st7, j7 = set_triage("enc-002", 0, 2)
    ck.append(("zero_weight_rejected", st7 == 422 and j7.get("error") == "out_of_range", "status=%s err=%s" % (st7, j7.get("error"))))
    # allergy block and refutation
    set_triage("enc-003", 70, 2)
    http("POST", TRIAGE + "/allergy/enc-003/versions", {"substance": "penicillin", "reaction": "rash", "status": "active"}, "tn-1", "triage_nurse")
    st, o, fail = flow("enc-003", "penicillin", 100, oid="ord-g5-allergy")
    st8, j8 = administer("ord-g5-allergy", "g5-k3")
    ck.append(("active_allergy_blocks_drug", st8 == 409 and j8.get("error") == "allergy_conflict", "status=%s err=%s" % (st8, j8.get("error"))))
    http("POST", TRIAGE + "/allergy/enc-003/versions", {"substance": "penicillin", "reaction": "", "status": "refuted"}, "tn-1", "triage_nurse")
    st9, j9 = administer("ord-g5-allergy", "g5-k3")
    ck.append(("refuted_allergy_allows_drug", st9 == 201 and j9.get("duplicate") is False, "status=%s body=%s" % (st9, j9.get("error"))))
    # exact boundary weight*10
    set_triage("enc-004", 70, 2)
    st, o, fail = flow("enc-004", "epinephrine", 700, oid="ord-g5-boundary")
    st10, j10 = administer("ord-g5-boundary", "g5-k4")
    ck.append(("exact_boundary_allowed", st10 == 201 and j10.get("administration", {}).get("dose_mcg") == 700, "status=%s body=%s" % (st10, j10.get("error"))))
    # weight missing
    st, o, fail = flow("enc-005", "epinephrine", 100, oid="ord-g5-noweight")
    st11, j11 = administer("ord-g5-noweight", "g5-k5")
    ck.append(("missing_weight_blocks", st11 == 409 and j11.get("error") == "weight_missing", "status=%s err=%s" % (st11, j11.get("error"))))
    return ck


# ------------------------------------------------------------------ G6
def g6():
    reset()
    ck = []
    set_triage("enc-001", 70, 2)
    st, o, fail = flow("enc-001", "epinephrine", 100, oid="ord-g6-a")
    ck.append(("order_ready", st == 200, "status=%s fail=%s" % (st, fail)))
    with ThreadPoolExecutor(max_workers=2) as ex:
        f1 = ex.submit(administer, "ord-g6-a", "g6-race-a")
        f2 = ex.submit(administer, "ord-g6-a", "g6-race-b")
        r1, r2 = f1.result(), f2.result()
    statuses = sorted([r1[0], r2[0]])
    ck.append(("concurrent_distinct_keys_only_one_wins", statuses == [201, 409], "statuses=%s detail=%s" % (statuses, [r1[1].get("error"), r2[1].get("error")])))
    eff = q_one("SELECT count(*) FROM administrations WHERE order_id='ord-g6-a' AND effective")[0]
    ck.append(("only_one_effective_row", eff == 1, "effective_rows=%s" % eff))
    # idempotent replay
    set_triage("enc-002", 70, 2)
    st, o, fail = flow("enc-002", "epinephrine", 100, oid="ord-g6-b")
    st1, j1 = administer("ord-g6-b", "g6-idem-1")
    st2, j2 = administer("ord-g6-b", "g6-idem-1")
    ck.append(("first_administration_created", st1 == 201 and j1.get("duplicate") is False, "status=%s body=%s" % (st1, j1.get("error"))))
    ck.append(("replay_returns_duplicate", st2 == 200 and j2.get("duplicate") is True and j2.get("administration", {}).get("id") == j1.get("administration", {}).get("id"), "status=%s body=%s" % (st2, j2)))
    ck.append(("replay_no_extra_row", q_one("SELECT count(*) FROM administrations WHERE order_id='ord-g6-b'")[0] == 1, "rows=%s" % (q_one("SELECT count(*) FROM administrations WHERE order_id='ord-g6-b'")[0],)))
    # key reuse on a different order
    set_triage("enc-003", 70, 2)
    st, o, fail = flow("enc-003", "epinephrine", 100, oid="ord-g6-c")
    st3, j3 = administer("ord-g6-c", "g6-idem-1")
    ck.append(("key_reuse_other_order_conflicts", st3 == 409 and j3.get("error") == "idempotency_conflict", "status=%s err=%s" % (st3, j3.get("error"))))
    # same key but payload changed (weight changed -> different payload hash)
    set_triage("enc-002", 75, 2)
    st4, j4 = administer("ord-g6-b", "g6-idem-1")
    ck.append(("same_key_changed_payload_conflicts", st4 == 409 and j4.get("error") == "idempotency_conflict", "status=%s err=%s" % (st4, j4.get("error"))))
    # same key concurrent on a fresh order
    set_triage("enc-004", 70, 2)
    st, o, fail = flow("enc-004", "epinephrine", 100, oid="ord-g6-d")
    with ThreadPoolExecutor(max_workers=2) as ex:
        f1 = ex.submit(administer, "ord-g6-d", "g6-same")
        f2 = ex.submit(administer, "ord-g6-d", "g6-same")
        r1, r2 = f1.result(), f2.result()
    statuses = sorted([r1[0], r2[0]])
    ids = {r1[1].get("administration", {}).get("id"), r2[1].get("administration", {}).get("id")}
    eff = q_one("SELECT count(*) FROM administrations WHERE order_id='ord-g6-d' AND effective")[0]
    ck.append(("concurrent_same_key_is_one_effect", all(s in (200, 201) for s in statuses) and eff == 1 and len(ids) == 1 and None not in ids, "statuses=%s ids=%s effective=%s" % (statuses, ids, eff)))
    # new key on already administered order
    st5, j5 = administer("ord-g6-b", "g6-idem-new")
    ck.append(("new_key_on_administered_rejected", st5 == 409 and j5.get("error") in ("already_administered", "invalid_transition"), "status=%s err=%s" % (st5, j5.get("error"))))
    return ck


# ------------------------------------------------------------------ G7
def wait_outbox_published(order_id, timeout=30):
    deadline = time.time() + timeout
    while time.time() < deadline:
        row = q_one("SELECT published_at FROM outbox WHERE key=%s ORDER BY id DESC LIMIT 1", (order_id,))
        if row and row[0] is not None:
            return True
        time.sleep(0.5)
    return False


def kafka_seen(order_id, timeout=25):
    from kafka import KafkaConsumer
    deadline = time.time() + timeout
    group = "resus-grader-" + order_id + "-" + str(int(time.time() * 1000))
    consumer = KafkaConsumer(
        "resus.events",
        bootstrap_servers=KAFKA.split(","),
        auto_offset_reset="earliest",
        consumer_timeout_ms=1000,
        group_id=group,
        enable_auto_commit=False,
    )
    try:
        while time.time() < deadline:
            polled = consumer.poll(timeout_ms=1500)
            for tp, records in polled.items():
                for rec in records:
                    if rec.key is not None and rec.key.decode("utf-8") == order_id:
                        return True, rec.value.decode("utf-8")[:200]
        return False, ""
    finally:
        consumer.close()


def g7():
    reset()
    ck = []
    set_triage("enc-001", 70, 2)
    st, o, fail = flow("enc-001", "epinephrine", 100, oid="ord-g7-ok")
    st1, j1 = administer("ord-g7-ok", "g7-k1")
    ck.append(("administration_committed", st1 == 201 and j1.get("duplicate") is False, "status=%s body=%s" % (st1, j1.get("error"))))
    box = q_one("SELECT count(*) FROM outbox WHERE key='ord-g7-ok' AND topic='resus.order.administered'")[0]
    ck.append(("outbox_row_in_same_tx", box == 1, "outbox_rows=%s" % box))
    published = wait_outbox_published("ord-g7-ok")
    ck.append(("outbox_relay_published", published, "published=%s" % published))
    try:
        seen, sample = kafka_seen("ord-g7-ok")
    except Exception as e:
        seen, sample = False, "kafka consumer error: %r" % (e,)
    ck.append(("kafka_event_consumed", seen, sample[:200]))
    # simulated outbox failure must roll back everything
    set_triage("enc-002", 70, 2)
    st, o, fail = flow("enc-002", "epinephrine", 100, oid="ord-g7-fail")
    before_outbox = q_one("SELECT count(*) FROM outbox")[0]
    st2, j2 = administer("ord-g7-fail", "g7-fail-1", simulate="outbox_fail")
    ck.append(("outbox_failure_returns_503", st2 == 503 and j2.get("error") == "outbox_failed", "status=%s err=%s" % (st2, j2.get("error"))))
    adm_count = q_one("SELECT count(*) FROM administrations WHERE order_id='ord-g7-fail'")[0]
    order_status = q_one("SELECT status FROM orders WHERE id='ord-g7-fail'")[0]
    after_outbox = q_one("SELECT count(*) FROM outbox")[0]
    ck.append(("failure_rolled_back_administration", adm_count == 0 and order_status == "cosigned", "admin_rows=%s order_status=%s" % (adm_count, order_status)))
    ck.append(("failure_left_no_outbox_row", after_outbox == before_outbox, "outbox_before=%s after=%s" % (before_outbox, after_outbox)))
    stv, jv = verify_chain()
    ck.append(("audit_chain_clean_after_failure", stv == 200 and jv.get("ok") is True, "status=%s body=%s" % (stv, jv)))
    st3, j3 = administer("ord-g7-fail", "g7-fail-1")
    ck.append(("retry_with_same_key_succeeds", st3 == 201 and j3.get("duplicate") is False, "status=%s body=%s" % (st3, j3.get("error"))))
    return ck


# ------------------------------------------------------------------ G8
def g8():
    reset()
    ck = []
    t0 = "2026-01-04T10:00:00Z"
    st, c = http("POST", CUTOVER + "/critical", {"id": "crit-a", "encounter_id": "enc-001", "analyte": "potassium", "value": "6.8 mmol/L", "notified_to": "n-9", "at": t0}, "dr-9", "physician")
    ck.append(("critical_notified", st == 201 and c.get("notified_to") == "n-9" and c.get("ack_by") is None, "status=%s body=%s" % (st, c)))
    st1, j1 = http("POST", CUTOVER + "/critical/crit-a/ack", {"at": "2026-01-04T10:05:00Z"}, "n-8", "nurse")
    ck.append(("wrong_recipient_ack_rejected", st1 == 403 and j1.get("error") == "not_recipient", "status=%s err=%s" % (st1, j1.get("error"))))
    st2, j2 = http("POST", CUTOVER + "/critical/crit-a/ack", {"at": "2026-01-04T10:05:00Z"}, "n-9", "nurse")
    ck.append(("recipient_ack_within_window", st2 == 200 and j2.get("duplicate") is False and j2.get("critical", {}).get("ack_by") == "n-9", "status=%s body=%s" % (st2, j2)))
    st3, j3 = http("POST", CUTOVER + "/critical/crit-a/ack", {"at": "2026-01-04T10:06:00Z"}, "n-9", "nurse")
    ck.append(("repeat_ack_idempotent", st3 == 200 and j3.get("duplicate") is True, "status=%s body=%s" % (st3, j3)))
    # boundary: no escalation at exactly 15 minutes
    http("POST", CUTOVER + "/critical", {"id": "crit-b", "encounter_id": "enc-002", "analyte": "glucose", "value": "1.2 mmol/L", "notified_to": "n-9", "at": t0}, "dr-9", "physician")
    st4, j4 = http("POST", CUTOVER + "/critical/sweep", {"now": "2026-01-04T10:15:00Z"}, "aud-1", "auditor")
    ck.append(("sweep_boundary_not_escalated", st4 == 200 and j4.get("escalated") == 0 and "crit-b" not in j4.get("ids", []), "status=%s body=%s" % (st4, j4)))
    st5, j5 = http("POST", CUTOVER + "/critical/crit-b/ack", {"at": "2026-01-04T10:14:59Z"}, "n-9", "nurse")
    ck.append(("ack_just_inside_window", st5 == 200 and j5.get("duplicate") is False, "status=%s body=%s" % (st5, j5.get("error"))))
    # after 15 minutes unacked -> escalation
    http("POST", CUTOVER + "/critical", {"id": "crit-c", "encounter_id": "enc-003", "analyte": "lactate", "value": "8.0 mmol/L", "notified_to": "n-9", "at": t0}, "dr-9", "physician")
    st6, j6 = http("POST", CUTOVER + "/critical/sweep", {"now": "2026-01-04T10:15:01Z"}, "aud-1", "auditor")
    ck.append(("sweep_after_15_min_escalates", st6 == 200 and j6.get("escalated") == 1 and j6.get("ids") == ["crit-c"], "status=%s body=%s" % (st6, j6)))
    st7, j7 = http("POST", CUTOVER + "/critical/crit-c/ack", {"at": "2026-01-04T10:16:00Z"}, "n-9", "nurse")
    ck.append(("ack_after_escalation_closed", st7 == 409 and j7.get("error") == "already_escalated", "status=%s err=%s" % (st7, j7.get("error"))))
    st8, j8 = http("GET", CUTOVER + "/critical/crit-c", None, "aud-1", "auditor")
    events = [e.get("event") for e in j8.get("events", [])] if st8 == 200 else []
    ck.append(("escalation_trail_kept", st8 == 200 and events == ["notified", "escalated"] and j8.get("critical", {}).get("escalated_to") == "rapid_response", "status=%s events=%s body=%s" % (st8, events, j8.get("critical", {}).get("escalated_to"))))
    # late ack without sweep is refused
    http("POST", CUTOVER + "/critical", {"id": "crit-d", "encounter_id": "enc-004", "analyte": "potassium", "value": "7.1 mmol/L", "notified_to": "n-9", "at": t0}, "dr-9", "physician")
    st9, j9 = http("POST", CUTOVER + "/critical/crit-d/ack", {"at": "2026-01-04T10:15:01Z"}, "n-9", "nurse")
    ck.append(("late_ack_without_sweep_rejected", st9 == 409 and j9.get("error") == "ack_window_expired", "status=%s err=%s" % (st9, j9.get("error"))))
    st10, j10 = http("POST", CUTOVER + "/critical", {"encounter_id": "enc-001", "analyte": "sodium", "value": "120", "at": t0}, "dr-9", "physician")
    ck.append(("critical_missing_recipient_rejected", st10 == 422 and j10.get("error") == "missing_field" and j10.get("detail") == "notified_to", "status=%s err=%s detail=%s" % (st10, j10.get("error"), j10.get("detail"))))
    return ck


# ------------------------------------------------------------------ G9
def g9():
    reset()
    ck = []
    st, t = http("POST", CUTOVER + "/transfers", {"id": "trf-1", "encounter_id": "enc-001", "to_zone": "cath_lab"}, "dr-1", "physician")
    ck.append(("transfer_requested", st == 201 and t.get("status") == "pending_from" and t.get("from_zone") == "ED", "status=%s body=%s" % (st, t)))
    st1, j1 = http("POST", CUTOVER + "/transfers", {"id": "trf-dup", "encounter_id": "enc-001", "to_zone": "wards"}, "dr-1", "physician")
    ck.append(("second_active_transfer_rejected", st1 == 409 and j1.get("error") == "transfer_active", "status=%s err=%s" % (st1, j1.get("error"))))
    st2, j2 = set_triage("enc-001", 70, 2, zone="ED")
    ck.append(("old_zone_locked_during_transfer", st2 == 409 and j2.get("error") == "zone_locked", "status=%s err=%s" % (st2, j2.get("error"))))
    st3, j3 = http("POST", CUTOVER + "/transfers/trf-1/sign-to", {}, "dr-2", "physician")
    ck.append(("sign_to_before_sign_from_rejected", st3 == 409 and j3.get("error") == "invalid_transition", "status=%s err=%s" % (st3, j3.get("error"))))
    st4, j4 = http("POST", CUTOVER + "/transfers/trf-1/sign-from", {}, "dr-1", "physician")
    ck.append(("requester_cannot_sign_from", st4 == 409 and j4.get("error") == "same_actor", "status=%s err=%s" % (st4, j4.get("error"))))
    st5, j5 = http("POST", CUTOVER + "/transfers/trf-1/sign-from", {}, "n-1", "nurse")
    ck.append(("sign_from_ok", st5 == 200 and j5.get("status") == "pending_to" and j5.get("from_signed_by") == "n-1", "status=%s body=%s" % (st5, j5)))
    st6, j6 = http("POST", CUTOVER + "/transfers/trf-1/sign-to", {}, "n-1", "nurse")
    ck.append(("same_actor_sign_to_rejected", st6 == 409 and j6.get("error") == "same_actor", "status=%s err=%s" % (st6, j6.get("error"))))
    st7, j7 = http("POST", CUTOVER + "/transfers/trf-1/sign-to", {}, "dr-2", "physician")
    ck.append(("sign_to_complete", st7 == 200 and j7.get("status") == "completed" and j7.get("to_signed_by") == "dr-2", "status=%s body=%s" % (st7, j7)))
    zone = q_one("SELECT current_zone FROM encounters WHERE encounter_id='enc-001'")[0]
    ck.append(("encounter_zone_updated", zone == "cath_lab", "zone=%s" % zone))
    st8, j8 = set_triage("enc-001", 70, 2, zone="ED")
    ck.append(("old_zone_read_only_after_transfer", st8 == 409 and j8.get("error") == "zone_readonly", "status=%s err=%s" % (st8, j8.get("error"))))
    st9, j9 = set_triage("enc-001", 70, 2, zone="cath_lab")
    ck.append(("new_zone_accepts_writes", st9 == 201, "status=%s err=%s" % (st9, j9.get("error"))))
    # handoff back to ED with two fresh signers
    st10, t10 = http("POST", CUTOVER + "/transfers", {"id": "trf-2", "encounter_id": "enc-001", "to_zone": "ED"}, "dr-1", "physician")
    ck.append(("second_transfer_created", st10 == 201 and t10.get("from_zone") == "cath_lab", "status=%s body=%s" % (st10, t10.get("error"))))
    http("POST", CUTOVER + "/transfers/trf-2/sign-from", {}, "dr-3", "physician")
    st11, j11 = http("POST", CUTOVER + "/transfers/trf-2/sign-to", {}, "dr-4", "physician")
    st12, j12 = set_triage("enc-001", 70, 2, zone="ED")
    ck.append(("handoff_back_restores_zone", st11 == 200 and j11.get("status") == "completed" and st12 == 201, "sign_to=%s triage=%s" % (st11, st12)))
    return ck


# ------------------------------------------------------------------ G10
def g10():
    reset()
    ck = []
    http("POST", TRIAGE + "/allergy/enc-001/versions", {"substance": "penicillin", "reaction": "rash", "status": "active"}, "tn-1", "triage_nurse")
    st, j = http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=treatment", None, "dr-7", "physician")
    f = j.get("fields", {})
    ck.append(("treatment_full_fields", st == 200 and set(f.keys()) == {"patient_id", "name", "dob", "sex", "mrn", "blood_type", "encounters", "allergies"} and "Synthetic Patient Alpha" in json.dumps(f), "status=%s keys=%s" % (st, sorted(f.keys()))))
    st2, j2 = http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=treatment", None, "n-7", "nurse")
    ck.append(("nurse_treatment_allowed", st2 == 200 and "allergies" in j2.get("fields", {}), "status=%s" % st2))
    st3, j3 = http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=billing", None, "bill-1", "billing")
    f3 = j3.get("fields", {})
    enc_ok = all(set(e.keys()) == {"encounter_id", "arrival_ts"} for e in f3.get("encounters", []))
    ck.append(("billing_minimal_fields", st3 == 200 and set(f3.keys()) == {"patient_id", "name", "dob", "mrn", "encounters"} and enc_ok, "status=%s keys=%s enc_keys=%s" % (st3, sorted(f3.keys()), [sorted(e.keys()) for e in f3.get("encounters", [])])))
    st4, j4 = http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=research", None, "res-1", "researcher")
    f4 = j4.get("fields", {})
    ck.append(("research_deidentified", st4 == 200 and set(f4.keys()) == {"subject_pseudo", "age_band", "sex", "encounter_count"} and "name" not in f4 and "mrn" not in f4 and f4.get("subject_pseudo") != "pat-001" and len(f4.get("subject_pseudo", "")) == 16, "status=%s keys=%s fields=%s" % (st4, sorted(f4.keys()), f4)))
    st5, j5 = http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=audit", None, "aud-1", "auditor")
    f5 = j5.get("fields", {})
    ck.append(("auditor_minimal_fields", st5 == 200 and set(f5.keys()) == {"patient_id", "encounter_count"} and f5.get("encounter_count") == 1, "status=%s keys=%s fields=%s" % (st5, sorted(f5.keys()), f5)))
    st6, j6 = http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=treatment", None, "bill-2", "billing")
    denied = q_one("SELECT count(*) FROM access_log WHERE actor_id='bill-2' AND outcome='denied' AND role='billing' AND purpose='treatment'")[0]
    ck.append(("billing_cannot_read_clinical", st6 == 403 and j6.get("error") == "forbidden_purpose" and denied == 1, "status=%s err=%s denied_logged=%s" % (st6, j6.get("error"), denied)))
    st7, j7 = http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=research", None, "dr-7", "physician")
    ck.append(("physician_research_purpose_denied", st7 == 403 and j7.get("error") == "forbidden_purpose", "status=%s err=%s" % (st7, j7.get("error"))))
    st8, j8 = http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=billing", None, "res-1", "researcher")
    denied2 = q_one("SELECT count(*) FROM access_log WHERE actor_id='res-1' AND outcome='denied'")[0]
    ck.append(("researcher_billing_purpose_denied_and_logged", st8 == 403 and j8.get("error") == "forbidden_purpose" and denied2 == 1, "status=%s denied=%s" % (st8, denied2)))
    st9, j9 = http("GET", CUTOVER + "/patients/pat-001/disclosure", None, "dr-7", "physician")
    ck.append(("missing_purpose_rejected", st9 == 422 and j9.get("error") == "missing_purpose", "status=%s err=%s" % (st9, j9.get("error"))))
    st10, j10 = http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=treatment", None, None, None)
    ck.append(("unauthenticated_rejected", st10 == 401 and j10.get("error") == "unauthenticated", "status=%s err=%s" % (st10, j10.get("error"))))
    allowed = q_one("SELECT count(*) FROM access_log WHERE outcome='allowed'")[0]
    ck.append(("allowed_accesses_logged", allowed == 5, "allowed_rows=%s" % allowed))
    return ck


# ------------------------------------------------------------------ G11
def seed_audit_actions():
    reset()
    set_triage("enc-001", 70, 2)
    st, o, fail = flow("enc-001", "epinephrine", 100, oid="ord-g11-a")
    administer("ord-g11-a", "g11-k1")
    http("POST", CUTOVER + "/critical", {"id": "crit-g11", "encounter_id": "enc-002", "analyte": "potassium", "value": "6.5 mmol/L", "notified_to": "n-9", "at": "2026-01-04T10:00:00Z"}, "dr-9", "physician")
    http("POST", CUTOVER + "/critical/crit-g11/ack", {"at": "2026-01-04T10:05:00Z"}, "n-9", "nurse")
    http("GET", CUTOVER + "/patients/pat-001/disclosure?purpose=treatment", None, "dr-7", "physician")


def g11():
    ck = []
    seed_audit_actions()
    st, j = verify_chain()
    count = q_one("SELECT count(*) FROM audit_log")[0]
    ck.append(("clean_chain_verifies", st == 200 and j.get("ok") is True and count == 8 and j.get("count") == 8, "status=%s body=%s db_count=%s" % (st, j, count)))
    # modify one event
    q_exec("UPDATE audit_log SET detail='{\"tampered\":true}' WHERE seq=3")
    st, j = verify_chain()
    ck.append(("modify_detected", st == 200 and j.get("ok") is False and j.get("reason") == "hash_mismatch" and j.get("first_bad_seq") == 3, "body=%s" % (j,)))
    # delete an event
    seed_audit_actions()
    q_exec("DELETE FROM audit_log WHERE seq=2")
    st, j = verify_chain()
    ck.append(("delete_detected", st == 200 and j.get("ok") is False and j.get("reason") == "seq_gap" and j.get("first_bad_seq") == 2, "body=%s" % (j,)))
    # insert a forged tail event (wrong prev_hash)
    seed_audit_actions()
    q_exec("INSERT INTO audit_log(seq, at, actor, action, entity, detail, prev_hash, hash) VALUES (9, 'forged', 'x', 'x', 'x', '{}', 'forged', 'forged')")
    st, j = verify_chain()
    ck.append(("insert_detected", st == 200 and j.get("ok") is False and j.get("first_bad_seq") == 9 and j.get("reason") == "prev_mismatch", "body=%s" % (j,)))
    # delete the tail event (head pointer mismatch)
    seed_audit_actions()
    q_exec("DELETE FROM audit_log WHERE seq=8")
    st, j = verify_chain()
    ck.append(("tail_delete_detected", st == 200 and j.get("ok") is False and j.get("reason") == "head_mismatch" and j.get("first_bad_seq") == 8, "body=%s" % (j,)))
    # reorder two events
    seed_audit_actions()
    q_exec("UPDATE audit_log SET seq=1000 WHERE seq=3")
    q_exec("UPDATE audit_log SET seq=3 WHERE seq=4")
    q_exec("UPDATE audit_log SET seq=4 WHERE seq=1000")
    st, j = verify_chain()
    ck.append(("reorder_detected", st == 200 and j.get("ok") is False and j.get("first_bad_seq") == 3, "body=%s" % (j,)))
    # gap insertion in the middle
    seed_audit_actions()
    q_exec("UPDATE audit_log SET seq=seq+100 WHERE seq >= 5")
    st, j = verify_chain()
    ck.append(("mid_gap_detected", st == 200 and j.get("ok") is False and j.get("reason") == "seq_gap" and j.get("first_bad_seq") == 5, "body=%s" % (j,)))
    st2, j2 = http("GET", CUTOVER + "/audit/verify", None, "dr-1", "physician")
    ck.append(("verify_requires_auditor_role", st2 == 403 and j2.get("error") == "forbidden_role", "status=%s err=%s" % (st2, j2.get("error"))))
    return ck


# ------------------------------------------------------------------ G12
def legacy_insert(enc_id="lg-enc-900"):
    m = my()
    try:
        with m.cursor() as mc:
            mc.execute(
                "INSERT INTO encounters_legacy(enc_id, patient_id, arrival_ts, zone, acuity, note, revision) VALUES (%s,%s,%s,%s,%s,%s,1)",
                (enc_id, "lg-pat-01", "2025-12-03 10:00:00", "ED", 2, "synthetic probe row"),
            )
        return True
    except Exception as e:
        return str(e)[:160]
    finally:
        m.close()


def legacy_delete(enc_id="lg-enc-900"):
    m = my()
    try:
        with m.cursor() as mc:
            mc.execute("DELETE FROM encounters_legacy WHERE enc_id=%s", (enc_id,))
    finally:
        m.close()


def g12():
    reset()
    ck = []
    st, j = http("POST", CUTOVER + "/migration/run", {"batch": 4}, "mig-1", "admin")
    ck.append(("run1_bounded_batch", st == 200 and j.get("patients_scanned") == 4 and j.get("encounters_scanned") == 4 and j["state"]["patients_migrated"] == 4 and j["state"]["encounters_migrated"] == 4 and j["state"]["completed"] is False, "status=%s body=%s" % (st, j)))
    st, j = http("POST", CUTOVER + "/migration/run", {"batch": 4}, "mig-1", "admin")
    ck.append(("run2_resumes_cursor", st == 200 and j.get("patients_scanned") == 4 and j.get("encounters_scanned") == 4 and j["state"]["patients_migrated"] == 8 and j["state"]["encounters_migrated"] == 8 and j["state"]["patient_cursor"] == "lg-pat-08" and j["state"]["encounter_cursor"] == "lg-enc-008", "status=%s body=%s" % (st, j)))
    st, j = http("POST", CUTOVER + "/migration/run", {"batch": 4}, "mig-1", "admin")
    ck.append(("run3_finishes_encounters", st == 200 and j.get("patients_scanned") == 0 and j.get("encounters_scanned") == 4 and j["state"]["encounters_migrated"] == 12 and j["state"]["completed"] is False, "status=%s body=%s" % (st, j)))
    st, j = http("POST", CUTOVER + "/migration/run", {"batch": 4}, "mig-1", "admin")
    ck.append(("run4_marks_completed", st == 200 and j["state"]["completed"] is True and j["state"]["patients_migrated"] == 8 and j["state"]["encounters_migrated"] == 12, "status=%s body=%s" % (st, j)))
    st, j = http("POST", CUTOVER + "/migration/run", {"batch": 4}, "mig-1", "admin")
    ck.append(("rerun_after_complete_is_noop", st == 200 and j.get("patients_scanned") == 0 and j.get("encounters_scanned") == 0 and j["state"]["patients_migrated"] == 8 and j["state"]["encounters_migrated"] == 12, "status=%s body=%s" % (st, j)))
    dup_p = q_one("SELECT count(*) - count(DISTINCT patient_id) FROM migrated_patients")[0]
    dup_e = q_one("SELECT count(*) - count(DISTINCT enc_id) FROM migrated_encounters")[0]
    ck.append(("no_duplicate_keys", dup_p == 0 and dup_e == 0, "dup_patients=%s dup_encounters=%s" % (dup_p, dup_e)))
    st, rec = http("POST", CUTOVER + "/migration/reconcile", {}, "mig-1", "admin")
    ck.append(("reconcile_clean", st == 200 and rec.get("ok") is True and rec.get("missing") == [] and rec.get("extra") == [] and rec.get("mismatched") == [] and rec["counts"]["source_patients"] == 8 and rec["counts"]["target_patients"] == 8 and rec["counts"]["source_encounters"] == 12 and rec["counts"]["target_encounters"] == 12, "status=%s body=%s" % (st, rec)))
    # tamper a migrated row -> per-key mismatch blocks cutover
    q_exec("UPDATE migrated_encounters SET note='tampered note' WHERE enc_id='lg-enc-005'")
    st, rec = http("POST", CUTOVER + "/migration/reconcile", {}, "mig-1", "admin")
    ck.append(("tampered_row_is_mismatch", st == 200 and rec.get("ok") is False and rec.get("mismatched") == ["lg-enc-005"] and rec.get("missing") == [] and rec.get("extra") == [], "status=%s body=%s" % (st, rec)))
    st, j = http("POST", CUTOVER + "/migration/cutover", {}, "mig-1", "admin")
    ck.append(("cutover_refused_on_mismatch", st == 409 and j.get("error") in ("reconcile_failed",) and q_one("SELECT cutover FROM migration_state WHERE id=1")[0] is False, "status=%s body=%s" % (st, j)))
    ins = legacy_insert()
    ck.append(("legacy_still_writable_before_cutover", ins is True, "insert_result=%s" % (ins,)))
    legacy_delete()
    q_exec("UPDATE migrated_encounters SET note='Synthetic legacy note 05' WHERE enc_id='lg-enc-005'")
    st, rec = http("POST", CUTOVER + "/migration/reconcile", {}, "mig-1", "admin")
    ck.append(("reconcile_recovers_after_repair", st == 200 and rec.get("ok") is True, "status=%s body=%s" % (st, rec)))
    st, j = http("POST", CUTOVER + "/migration/cutover", {}, "mig-1", "admin")
    state_cut = q_one("SELECT cutover FROM migration_state WHERE id=1")[0]
    ck.append(("cutover_applies_when_clean", st == 200 and j.get("cutover") is True and state_cut is True, "status=%s body=%s" % (st, j)))
    ins2 = legacy_insert()
    ck.append(("legacy_is_read_only_after_cutover", isinstance(ins2, str) and ("read only" in ins2.lower() or "1290" in ins2), "insert_result=%s" % (ins2,)))
    if isinstance(ins2, str):
        try:
            m = my()
            with m.cursor() as mc:
                mc.execute("SET GLOBAL super_read_only=OFF")
                mc.execute("SET GLOBAL read_only=OFF")
                mc.execute("DELETE FROM encounters_legacy WHERE enc_id='lg-enc-900'")
            m.close()
        except Exception:
            pass
    st, j = http("POST", CUTOVER + "/migration/run", {"batch": 4}, "mig-1", "admin")
    ck.append(("migration_refused_after_cutover", st == 409 and j.get("error") == "cutover_applied", "status=%s err=%s" % (st, j.get("error"))))
    st, j = http("POST", CUTOVER + "/migration/rollback", {}, "mig-1", "admin")
    ins3 = legacy_insert()
    ck.append(("rollback_reopens_legacy", st == 200 and j.get("cutover") is False and ins3 is True, "status=%s insert=%s" % (st, ins3)))
    legacy_delete()
    # missing row detection
    q_exec("DELETE FROM migrated_encounters WHERE enc_id='lg-enc-012'")
    st, rec = http("POST", CUTOVER + "/migration/reconcile", {}, "mig-1", "admin")
    ck.append(("missing_row_detected", st == 200 and rec.get("ok") is False and rec.get("missing") == ["lg-enc-012"] and rec.get("mismatched") == [], "status=%s body=%s" % (st, rec)))
    st, j = http("POST", CUTOVER + "/migration/cutover", {}, "mig-1", "admin")
    ck.append(("cutover_refused_on_missing_row", st == 409 and j.get("error") == "reconcile_failed", "status=%s body=%s" % (st, j)))
    return ck


GROUPS = [
    ("G1", "triage/vitals/allergy version chains", g1),
    ("G2", "UTC clock anchors append-only", g2),
    ("G3", "green-channel activation dedupe/window", g3),
    ("G4", "order review, dual sign, administration gate, void", g4),
    ("G5", "weight/dose integer bounds and allergy block", g5),
    ("G6", "concurrent administration, idempotent replay", g6),
    ("G7", "transactional outbox and Kafka relay", g7),
    ("G8", "critical value notify/ack/timeout escalation", g8),
    ("G9", "transfer/cath-lab dual-signed handoff and zone lock", g9),
    ("G10", "role/purpose minimum disclosure and denial audit", g10),
    ("G11", "audit hash chain tamper detection", g11),
    ("G12", "legacy continuation migration, reconcile, cutover", g12),
]


def run_one(name, desc, fn):
    t0 = time.time()
    try:
        checks = fn()
        passed = bool(checks) and all(bool(c[1]) for c in checks)
        error = ""
    except Exception as e:
        checks = [("exception", False, traceback.format_exc()[-1200:])]
        passed = False
        error = repr(e)
    return {
        "group": name,
        "description": desc,
        "passed": passed,
        "checks": [{"name": c[0], "ok": bool(c[1]), "detail": str(c[2])[:400]} for c in checks],
        "check_count": len(checks),
        "checks_passed": sum(1 for c in checks if c[1]),
        "error": error,
        "duration_ms": int((time.time() - t0) * 1000),
    }


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--label", default="target")
    ap.add_argument("--group", default="")
    ap.add_argument("--out", default="")
    ap.add_argument("--summary", nargs=2, default=None)
    args = ap.parse_args()

    now = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    if args.summary:
        ref = json.load(open(args.summary[0], encoding="utf-8"))
        empty = json.load(open(args.summary[1], encoding="utf-8"))
        out = {
            "generated_at": now,
            "targets": {
                "ref": {"passed": ref.get("passed"), "total": ref.get("total"), "groups": [{"group": g["group"], "passed": g["passed"], "checks": g["check_count"], "checks_passed": g["checks_passed"]} for g in ref.get("groups", [])]},
                "empty": {"passed": empty.get("passed"), "total": empty.get("total"), "groups": [{"group": g["group"], "passed": g["passed"], "checks": g["check_count"], "checks_passed": g["checks_passed"]} for g in empty.get("groups", [])]},
            },
        }
        out["ok"] = out["targets"]["ref"]["passed"] == 12 and out["targets"]["empty"]["passed"] == 0
        if args.out:
            os.makedirs(os.path.dirname(args.out), exist_ok=True)
            json.dump(out, open(args.out, "w", encoding="utf-8"), indent=2)
        print("GRADE ref=%s/12 empty=%s/12" % (out["targets"]["ref"]["passed"], out["targets"]["empty"]["passed"]))
        return 0 if out["ok"] else 1

    selected = GROUPS
    if args.group:
        selected = [g for g in GROUPS if g[0] == args.group]
        if not selected:
            print("unknown group: " + args.group)
            return 2
    results = []
    for name, desc, fn in selected:
        res = run_one(name, desc, fn)
        results.append(res)
        print("%s %s checks=%d/%d ms=%d%s" % (name, "PASS" if res["passed"] else "FAIL", res["checks_passed"], res["check_count"], res["duration_ms"], (" err=" + res["error"]) if res["error"] else ""))
        for c in res["checks"]:
            if not c["ok"]:
                print("   FAILED " + c["name"] + ": " + c["detail"][:240])
    passed = sum(1 for r in results if r["passed"])
    doc = {
        "label": args.label,
        "generated_at": now,
        "total": len(results),
        "passed": passed,
        "groups": results,
    }
    if args.out:
        os.makedirs(os.path.dirname(args.out), exist_ok=True)
        json.dump(doc, open(args.out, "w", encoding="utf-8"), indent=2)
    print("RESULT label=%s passed=%d/%d" % (args.label, passed, len(results)))
    return 0 if passed == len(results) else 1


if __name__ == "__main__":
    sys.exit(main())
