#!/usr/bin/env python3
"""32 single-point semantic mutants for ResusLedger.

Usage:
  python mutants.py render                 # write mutants/patches/*.patch, manifest.json, index.tsv
  python mutants.py apply <id> <services-dir>   # apply one mutant to a copy of the services tree
  python mutants.py field <id> file        # print the mutated file (relative)
  python mutants.py summarize              # build evidence/ac3/summary.json from kill-matrix.jsonl
"""
import difflib
import hashlib
import json
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

DEFS = [
    # ---------------- G1 triage / vitals / allergy version chains ----------------
    dict(id="M01", group="G1", file="internal/triage/triage.go",
         desc="missing vital field is no longer distinguished from a typed value",
         old="\t\tif !ok {\n\t\t\treturn nil, core.Err(http.StatusUnprocessableEntity, \"missing_field\", \"vitals.\"+s.name)\n\t\t}",
         new="\t\tif ok && !ok {\n\t\t\treturn nil, core.Err(http.StatusUnprocessableEntity, \"missing_field\", \"vitals.\"+s.name)\n\t\t}"),
    dict(id="M02", group="G1", file="internal/triage/triage.go",
         desc="next triage version reuses the current maximum version",
         old="SELECT COALESCE(MAX(version),0)+1 FROM triage_versions WHERE encounter_id=$1",
         new="SELECT COALESCE(MAX(version),0) FROM triage_versions WHERE encounter_id=$1"),
    dict(id="M03", group="G1", file="internal/triage/triage.go",
         desc="immutable version overwrite is reported under the wrong error code",
         old='core.Err(http.StatusConflict, "overwrite_forbidden", "version chain rows are immutable; append a new version")',
         new='core.Err(http.StatusConflict, "overwrite_allowed", "version chain rows are immutable; append a new version")'),
    # ---------------- G2 UTC clock anchors ----------------
    dict(id="M04", group="G2", file="internal/triage/triage.go",
         desc="duplicate initial clock anchor is reported under the wrong error code",
         old='core.Err(http.StatusConflict, "anchor_exists", "an anchor already exists; post a correction_of")',
         new='core.Err(http.StatusConflict, "anchor_dup", "an anchor already exists; post a correction_of")'),
    dict(id="M05", group="G2", file="internal/triage/triage.go",
         desc="clock correction without a reason is accepted",
         old='\t\tif strings.TrimSpace(in.Reason) == "" {\n\t\t\tcore.Fail(w, core.Err(http.StatusUnprocessableEntity, "reason_required", "corrections require a reason"))',
         new='\t\tif strings.TrimSpace(in.Reason) == "never" {\n\t\t\tcore.Fail(w, core.Err(http.StatusUnprocessableEntity, "reason_required", "corrections require a reason"))'),
    # ---------------- G3 green channel ----------------
    dict(id="M06", group="G3", file="internal/triage/triage.go",
         desc="green-channel window boundary becomes inclusive instead of exclusive",
         old="abs(extract(epoch FROM (activated_at - $2::timestamptz))) < window_minutes * 60",
         new="abs(extract(epoch FROM (activated_at - $2::timestamptz))) <= window_minutes * 60"),
    dict(id="M07", group="G3", file="internal/triage/triage.go",
         desc="green-channel window only looks forward and accepts an earlier activation",
         old="abs(extract(epoch FROM (activated_at - $2::timestamptz))) < window_minutes * 60",
         new="extract(epoch FROM (activated_at - $2::timestamptz)) < window_minutes * 60"),
    dict(id="M08", group="G3", file="internal/triage/triage.go",
         desc="dedupe_key may be reused by a different encounter",
         old='\t\tif exEnc != encounter {\n\t\t\tcore.Fail(w, core.Err(http.StatusConflict, "dedupe_key_reuse", "dedupe_key belongs to another encounter"))',
         new='\t\tif false {\n\t\t\tcore.Fail(w, core.Err(http.StatusConflict, "dedupe_key_reuse", "dedupe_key belongs to another encounter"))'),
    # ---------------- G4 orders ----------------
    dict(id="M09", group="G4", file="internal/meds/meds.go",
         desc="prescriber may review the same order (same-actor guard disabled)",
         old='\tif o.PlacedBy == actor {\n\t\tcore.Fail(w, core.Err(http.StatusConflict, "same_actor", "the prescriber cannot review the same order"))',
         new='\tif false {\n\t\tcore.Fail(w, core.Err(http.StatusConflict, "same_actor", "the prescriber cannot review the same order"))'),
    dict(id="M10", group="G4", file="internal/meds/meds.go",
         desc="co-sign no longer has to differ from the reviewing pharmacist",
         old="if o.PlacedBy == actor || (o.ReviewedBy != nil && *o.ReviewedBy == actor) {",
         new="if o.PlacedBy == actor {"),
    dict(id="M11", group="G4", file="internal/meds/meds.go",
         desc="void without a reason is accepted",
         old='\tif strings.TrimSpace(in.Reason) == "" {\n\t\tcore.Fail(w, core.Err(http.StatusUnprocessableEntity, "reason_required", "void requires a reason"))',
         new='\tif strings.TrimSpace(in.Reason) == "never" {\n\t\tcore.Fail(w, core.Err(http.StatusUnprocessableEntity, "reason_required", "void requires a reason"))'),
    # ---------------- G5 dose bounds / allergy ----------------
    dict(id="M12", group="G5", file="internal/meds/meds.go",
         desc="per-kilogram dose ceiling is doubled (20 mcg/kg instead of 10)",
         old="if o.DoseMCG > kg*10 {",
         new="if o.DoseMCG > kg*20 {"),
    dict(id="M13", group="G5", file="internal/meds/meds.go",
         desc="exact weight*10 dose boundary is rejected",
         old="if o.DoseMCG > kg*10 {",
         new="if o.DoseMCG >= kg*10 {"),
    dict(id="M14", group="G5", file="internal/triage/triage.go",
         desc="integer vital lower bound is dropped so weight 0 passes validation",
         old="\t\t\tf := float64(iv)\n\t\t\tif f < s.min || f > s.max {",
         new="\t\t\tf := float64(iv)\n\t\t\tif f > s.max {"),
    # ---------------- G6 concurrency / idempotency ----------------
    dict(id="M15", group="G6", file="internal/meds/meds.go",
         desc="any reused idempotency_key is answered as a duplicate without payload comparison",
         old="if existing.OrderID == o.ID && existing.PayloadHash == payloadHash {",
         new="if true {"),
    dict(id="M16", group="G6", file="internal/meds/meds.go",
         desc="changed weight/payload for the same key is treated as an idempotent replay",
         old="if existing.OrderID == o.ID && existing.PayloadHash == payloadHash {",
         new="if existing.OrderID == o.ID {"),
    # ---------------- G7 transactional outbox ----------------
    dict(id="M17", group="G7", file="internal/meds/meds.go",
         desc="outbox fault injection uses a valid topic so the simulated failure does not happen",
         old='\tif in.Simulate == "outbox_fail" {\n\t\ttopic = "fail"\n\t}',
         new='\tif in.Simulate == "outbox_fail" {\n\t\ttopic = "resus.order.administered"\n\t}'),
    dict(id="M18", group="G7", file="internal/core/relay.go",
         desc="outbox relay selects zero pending rows so nothing is published",
         old="SELECT id, key, payload::text FROM outbox WHERE published_at IS NULL ORDER BY id ASC LIMIT 50",
         new="SELECT id, key, payload::text FROM outbox WHERE published_at IS NULL ORDER BY id ASC LIMIT 0"),
    # ---------------- G8 critical values ----------------
    dict(id="M19", group="G8", file="internal/cutover/cutover.go",
         desc="critical-value sweep escalates at exactly the 15 minute boundary",
         old="if !now.After(escAt) {",
         new="if !now.Before(escAt) {"),
    dict(id="M20", group="G8", file="internal/cutover/cutover.go",
         desc="acknowledgement after escalation is accepted",
         old="if row.EscalatedAt != nil {",
         new="if false {"),
    dict(id="M21", group="G8", file="internal/cutover/cutover.go",
         desc="late acknowledgement window is widened from 15 to 30 minutes",
         old="if at.Sub(row.CreatedAt) > 15*time.Minute {",
         new="if at.Sub(row.CreatedAt) > 30*time.Minute {"),
    # ---------------- G9 transfers / handoffs ----------------
    dict(id="M22", group="G9", file="internal/cutover/cutover.go",
         desc="sign-to can skip the required sign-from step",
         old='\tif row.Status != "pending_to" {\n\t\tcore.Fail(w, core.Err(http.StatusConflict, "invalid_transition", "sign-to requires pending_to (sign-from first), got "+row.Status))',
         new='\tif false {\n\t\tcore.Fail(w, core.Err(http.StatusConflict, "invalid_transition", "sign-to requires pending_to (sign-from first), got "+row.Status))'),
    dict(id="M23", group="G9", file="internal/cutover/cutover.go",
         desc="receiving signature may reuse the source signer (same-actor guard weakened)",
         old="if row.RequestedBy == actor || (row.FromSignedBy != nil && *row.FromSignedBy == actor) {",
         new="if row.RequestedBy == actor {"),
    dict(id="M24", group="G9", file="internal/core/core.go",
         desc="records may be written to a non-current zone (old-zone read-only check disabled)",
         old='\tif zone != current {\n\t\treturn Err(http.StatusConflict, "zone_readonly", "records may only be written in the current zone")\n\t}',
         new='\tif false {\n\t\treturn Err(http.StatusConflict, "zone_readonly", "records may only be written in the current zone")\n\t}'),
    # ---------------- G10 disclosure ----------------
    dict(id="M25", group="G10", file="internal/cutover/cutover.go",
         desc="billing role is also allowed the treatment purpose",
         old='"billing":    {"billing": true},',
         new='"billing":    {"billing": true, "treatment": true},'),
    dict(id="M26", group="G10", file="internal/cutover/cutover.go",
         desc="treatment disclosure stops returning blood type",
         old='"mrn": mrn, "blood_type": blood.String, "encounters": encs, "allergies": allergies}',
         new='"mrn": mrn, "encounters": encs, "allergies": allergies}'),
    # ---------------- G11 audit chain ----------------
    dict(id="M27", group="G11", file="internal/core/core.go",
         desc="audit verification no longer recomputes the event hash",
         old="if auditHash(prev, ev) != hash {",
         new="if false && auditHash(prev, ev) != hash {"),
    dict(id="M28", group="G11", file="internal/core/core.go",
         desc="audit verification no longer detects a gap in the sequence",
         old="if seq != want {",
         new="if false {"),
    # ---------------- G12 legacy migration / cutover ----------------
    dict(id="M29", group="G12", file="internal/cutover/migration.go",
         desc="patient cursor uses >= so the last migrated key is re-read on resume",
         old="SELECT patient_id, name, dob, sex, mrn, revision FROM patients_legacy WHERE patient_id > ? ORDER BY patient_id LIMIT ?",
         new="SELECT patient_id, name, dob, sex, mrn, revision FROM patients_legacy WHERE patient_id >= ? ORDER BY patient_id LIMIT ?"),
    dict(id="M30", group="G12", file="internal/cutover/migration.go",
         desc="encounter completion is declared when a full batch is returned (<= instead of <)",
         old="encDone := len(encs) < in.Batch",
         new="encDone := len(encs) <= in.Batch"),
    dict(id="M31", group="G12", file="internal/cutover/migration.go",
         desc="cutover proceeds even when per-key reconciliation failed",
         old='\tif !res.OK {\n\t\tcore.WriteJSON(w, http.StatusConflict, map[string]any{"error": "reconcile_failed"',
         new='\tif false {\n\t\tcore.WriteJSON(w, http.StatusConflict, map[string]any{"error": "reconcile_failed"'),
    dict(id="M32", group="G12", file="internal/cutover/migration.go",
         desc="cutover leaves super_read_only off so root can still write the legacy tables",
         old='"SET GLOBAL super_read_only=ON"',
         new='"SET GLOBAL super_read_only=OFF"'),
]

BY_ID = {d["id"]: d for d in DEFS}


def ref_path(file_rel):
    p = os.path.join(ROOT, "solution", "reference-src", file_rel)
    if os.path.exists(p):
        return p
    return os.path.join(ROOT, "environment", "services", file_rel)


def apply_mutation(text, d):
    count = text.count(d["old"])
    if count != 1:
        raise SystemExit("mutant %s: old string occurs %d times in %s" % (d["id"], count, d["file"]))
    return text.replace(d["old"], d["new"])


def render():
    patches = os.path.join(ROOT, "mutants", "patches")
    os.makedirs(patches, exist_ok=True)
    manifest = []
    index = []
    for d in DEFS:
        ref = open(ref_path(d["file"]), encoding="utf-8").read()
        mutated = apply_mutation(ref, d)
        diff = list(difflib.unified_diff(
            ref.splitlines(keepends=True), mutated.splitlines(keepends=True),
            fromfile="a/" + d["file"], tofile="b/" + d["file"], n=3))
        patch_text = "".join(diff)
        if not patch_text:
            raise SystemExit("mutant %s produced an empty diff" % d["id"])
        ppath = os.path.join(patches, d["id"] + ".patch")
        with open(ppath, "w", encoding="utf-8", newline="\n") as f:
            f.write(patch_text)
        manifest.append({
            "id": d["id"], "group": d["group"], "file": d["file"], "description": d["desc"],
            "patch": "mutants/patches/%s.patch" % d["id"],
            "patch_sha256": hashlib.sha256(patch_text.encode()).hexdigest(),
        })
        index.append("%s\t%s\t%s\t%s" % (d["id"], d["group"], d["file"], d["desc"]))
    with open(os.path.join(ROOT, "mutants", "manifest.json"), "w", encoding="utf-8") as f:
        json.dump({"count": len(manifest), "mutants": manifest}, f, indent=2)
    with open(os.path.join(ROOT, "mutants", "index.tsv"), "w", encoding="utf-8", newline="\n") as f:
        f.write("\n".join(index) + "\n")
    print("rendered %d mutants" % len(manifest))


def cmd_apply(argv):
    mid, services = argv[0], argv[1]
    d = BY_ID[mid]
    path = os.path.join(services, d["file"].replace("/", os.sep))
    text = open(path, encoding="utf-8").read()
    mutated = apply_mutation(text, d)
    with open(path, "w", encoding="utf-8", newline="\n") as f:
        f.write(mutated)
    print("applied %s to %s" % (mid, d["file"]))


def summarize():
    path = os.path.join(ROOT, "evidence", "ac3", "kill-matrix.jsonl")
    rows = []
    if os.path.exists(path):
        for line in open(path, encoding="utf-8"):
            if line.strip():
                rows.append(json.loads(line))
    dedup = {}
    for r in rows:
        dedup[r.get("id")] = r
    rows = list(dedup.values())
    valid = [r for r in rows if r.get("valid")]
    killed = [r for r in valid if r.get("status") == "killed"]
    survived = [r for r in valid if r.get("status") == "survived"]
    timeout = [r for r in valid if r.get("status") == "timeout"]
    invalid = [r for r in rows if not r.get("valid")]
    summary = {
        "total": len(rows), "valid": len(valid), "killed": len(killed),
        "survived": len(survived), "timeout": len(timeout), "invalid": len(invalid),
        "survivors": [r["id"] for r in survived], "invalid_ids": [r["id"] for r in invalid],
        "timeouts": [r["id"] for r in timeout],
        "ok": len(rows) == 32 and len(valid) == 32 and len(killed) == 32 and not survived and not timeout,
    }
    os.makedirs(os.path.join(ROOT, "evidence", "ac3"), exist_ok=True)
    with open(os.path.join(ROOT, "evidence", "ac3", "summary.json"), "w", encoding="utf-8") as f:
        json.dump(summary, f, indent=2)
    print("MUTANTS valid=%d killed=%d survived=%d timeout=%d" % (len(valid), len(killed), len(survived), len(timeout)))
    return 0 if summary["ok"] else 1


def main():
    if len(sys.argv) < 2:
        print(__doc__)
        return 2
    cmd = sys.argv[1]
    if cmd == "render":
        render()
        return 0
    if cmd == "apply":
        cmd_apply(sys.argv[2:])
        return 0
    if cmd == "field":
        d = BY_ID[sys.argv[2]]
        print(d["file"] if sys.argv[3] == "file" else d[sys.argv[3]])
        return 0
    if cmd == "summarize":
        return summarize()
    print("unknown command")
    return 2


if __name__ == "__main__":
    sys.exit(main())