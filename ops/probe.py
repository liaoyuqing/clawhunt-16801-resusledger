#!/usr/bin/env python3
"""Environment probe run from inside the compose network. Prints one JSON object."""
import json
import socket
import urllib.request

import pg8000.dbapi
import pymysql
from kafka import KafkaProducer

out = {"checks": {}, "ok": False}


def check(name, cond, detail=""):
    out["checks"][name] = {"ok": bool(cond), "detail": str(detail)[:300]}
    return bool(cond)


for svc, url in (
    ("triaged", "http://triaged:8081/health"),
    ("medsd", "http://medsd:8082/health"),
    ("cutoverd", "http://cutoverd:8083/health"),
):
    try:
        with urllib.request.urlopen(url, timeout=5) as r:
            body = r.read().decode()
            check("http_" + svc, r.status == 200 and '"ok":true' in body.replace(" ", ""), body[:120])
    except Exception as e:
        check("http_" + svc, False, repr(e))

try:
    conn = pg8000.dbapi.connect(host="postgres", port=5432, user="resus", password="resus", database="resusledger", timeout=10)
    cur = conn.cursor()
    cur.execute("SELECT version()")
    v = cur.fetchone()[0]
    cur.execute("SELECT count(*) FROM patients")
    p = cur.fetchone()[0]
    cur.execute("SELECT count(*) FROM encounters")
    e = cur.fetchone()[0]
    cur.execute("SELECT count(*) FROM audit_head WHERE seq=0")
    h = cur.fetchone()[0]
    conn.close()
    check("postgres18", "PostgreSQL 18" in v, v)
    check("pg_seed", p == 6 and e == 6 and h == 1, "patients=%s encounters=%s audit_head=%s" % (p, e, h))
except Exception as e:
    check("postgres18", False, repr(e))
    check("pg_seed", False, repr(e))

try:
    conn = pymysql.connect(host="mysql", port=3306, user="root", password="", database="legacy_resus", connect_timeout=10)
    cur = conn.cursor()
    cur.execute("SELECT VERSION()")
    v = cur.fetchone()[0]
    cur.execute("SELECT count(*) FROM patients_legacy")
    p = cur.fetchone()[0]
    cur.execute("SELECT count(*) FROM encounters_legacy")
    e = cur.fetchone()[0]
    cur.execute("SELECT @@read_only, @@super_read_only")
    ro = cur.fetchone()
    conn.close()
    check("mysql57", str(v).startswith("5.7"), v)
    check("legacy_seed", p == 8 and e == 12, "patients_legacy=%s encounters_legacy=%s" % (p, e))
    check("legacy_writable", str(ro[0]) == "0" and str(ro[1]) == "0", "read_only=%s super_read_only=%s" % (ro[0], ro[1]))
except Exception as e:
    check("mysql57", False, repr(e))
    check("legacy_seed", False, repr(e))
    check("legacy_writable", False, repr(e))

try:
    producer = KafkaProducer(bootstrap_servers="kafka:9092", request_timeout_ms=10000)
    meta = producer.send("resus.probe", b"probe").get(timeout=15)
    producer.close()
    check("kafka_produce", meta is not None and meta.offset >= 0, "offset=%s" % getattr(meta, "offset", None))
except Exception as e:
    check("kafka_produce", False, repr(e))

egress = False
try:
    with urllib.request.urlopen("http://example.com", timeout=4) as r:
        egress = True
except Exception:
    egress = False
check("egress_blocked", not egress, "external HTTP reachable" if egress else "external HTTP blocked")

out["ok"] = all(v["ok"] for v in out["checks"].values())
print(json.dumps(out, ensure_ascii=False))
raise SystemExit(0 if out["ok"] else 1)
