#!/usr/bin/env python3
# Copyright The OpenTelemetry Authors
# SPDX-License-Identifier: Apache-2.0
"""Lab checks against the local Splunk REST API (https://127.0.0.1:8089).

    check.py wait-count N         wait until raw and compact both hold N events
    check.py compare OUT.json     per sourcetype: counts and SHA-256 of every
                                  decoded event, compact vs raw
    check.py dispatch NAME        run a saved search and wait for it
    check.py kv-clear             empty the logcompact_templates collection
    check.py kv-count             number of templates in the collection
    check.py license OUT.json     bytes per index and sourcetype from license_usage.log
    check.py macro WORD           `logcompact_search(WORD)` finds as many events as a raw search
    check.py dashboard < VIEW.xml every dashboard query runs without error (idx=compact)

Credentials come from SPLUNK_PASSWORD. Uses only the standard library.
"""
import base64
import collections
import json
import os
import ssl
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

BASE = os.environ.get("SPLUNK_MGMT", "https://127.0.0.1:8089")
APP = "otel_log_compact_for_splunk"
CTX = ssl.create_default_context()
CTX.check_hostname = False
CTX.verify_mode = ssl.CERT_NONE  # lab container uses a self-signed certificate


def call(method, path, data=None, raw=False):
    auth = base64.b64encode(f"admin:{os.environ['SPLUNK_PASSWORD']}".encode()).decode()
    body = urllib.parse.urlencode(data).encode() if data is not None else None
    req = urllib.request.Request(BASE + path, data=body, method=method, headers={"Authorization": "Basic " + auth})
    with urllib.request.urlopen(req, context=CTX, timeout=600) as r:
        out = r.read()
    return out if raw else (json.loads(out) if out else None)


def search(spl):
    """Run a blocking export search and return result rows."""
    out = call("POST", f"/servicesNS/admin/{APP}/search/v2/jobs/export",
               {"search": spl, "output_mode": "json", "earliest_time": "0", "latest_time": "now"}, raw=True)
    rows = []
    for line in out.decode("utf-8").splitlines():
        if not line.strip():
            continue
        obj = json.loads(line)
        if obj.get("messages"):
            for m in obj["messages"]:
                if m.get("type") in ("ERROR", "FATAL"):
                    raise RuntimeError(f"search error: {m.get('text')}  [{spl}]")
        # Export streams preview result sets before the final one: keep only final rows.
        if "result" in obj and not obj.get("preview", False):
            rows.append(obj["result"])
    return rows


def count(index):
    rows = search(f"| tstats count where index={index}")
    return int(rows[0]["count"]) if rows else 0


def wait_count(expected, timeout=1800):
    deadline = time.time() + timeout
    last = None
    while time.time() < deadline:
        cur = (count("raw"), count("compact"))
        if cur != last:
            print(f"raw={cur[0]} compact={cur[1]} expected={expected}", flush=True)
            last = cur
        if cur[0] >= expected and cur[1] >= expected:
            time.sleep(10)  # let late events land, then report the final count
            cur = (count("raw"), count("compact"))
            print(f"final raw={cur[0]} compact={cur[1]}", flush=True)
            return 0 if cur == (expected, expected) else 1
        time.sleep(10)
    print("timeout", file=sys.stderr)
    return 1


def compare(out_path):
    raw = search("search index=raw | eval h=sha256(_raw) | stats count by sourcetype h")
    comp = search("search index=compact | logcompact | eval h=sha256(_raw) "
                  "| stats count by sourcetype h logcompact_status")
    raw_c = collections.Counter()
    comp_c = collections.Counter()
    status = collections.Counter()
    for r in raw:
        raw_c[(r["sourcetype"], r["h"])] += int(r["count"])
    for r in comp:
        comp_c[(r["sourcetype"], r["h"])] += int(r["count"])
        status[(r["sourcetype"], r["logcompact_status"])] += int(r["count"])
    report = {"sourcetypes": {}, "ok": True}
    for st in sorted({k[0] for k in raw_c} | {k[0] for k in comp_c}):
        r_items = {k: v for k, v in raw_c.items() if k[0] == st}
        c_items = {k: v for k, v in comp_c.items() if k[0] == st}
        n_raw, n_comp = sum(r_items.values()), sum(c_items.values())
        diff = sum(((collections.Counter(r_items) - collections.Counter(c_items))
                    + (collections.Counter(c_items) - collections.Counter(r_items))).values())
        st_status = {s: n for (t, s), n in status.items() if t == st}
        ok = n_raw == n_comp and diff == 0 and n_raw > 0
        report["sourcetypes"][st] = {"raw_events": n_raw, "compact_events": n_comp,
                                     "hash_mismatches": diff, "status": st_status, "ok": ok}
        report["ok"] = report["ok"] and ok
        print(f"{st}: raw={n_raw} compact={n_comp} sha256_mismatches={diff} status={st_status} -> {'OK' if ok else 'FAIL'}")
    with open(out_path, "w", encoding="utf-8") as f:
        json.dump(report, f, indent=2)
    print("COMPARE", "OK" if report["ok"] else "FAIL")
    return 0 if report["ok"] else 1


def dispatch(name):
    path = f"/servicesNS/nobody/{APP}/saved/searches/{urllib.parse.quote(name, safe='')}/dispatch"
    sid = call("POST", path, {"output_mode": "json", "trigger_actions": "0"})["sid"]
    while True:
        job = call("GET", f"/services/search/jobs/{sid}?output_mode=json")["entry"][0]["content"]
        if job["isDone"]:
            print(f"{name}: done, {job.get('resultCount')} results, failed={job.get('isFailed')}")
            return 1 if job.get("isFailed") else 0
        time.sleep(2)


def kv_clear():
    call("DELETE", f"/servicesNS/nobody/{APP}/storage/collections/data/logcompact_templates")
    print("kv cleared, templates now:", kv_count())
    return 0


def kv_count():
    rows = call("GET", f"/servicesNS/nobody/{APP}/storage/collections/data/logcompact_templates?output_mode=json&fields=_key")
    return len(rows)


def license_bytes(out_path, timeout=900):
    """Poll license_usage.log until the byte counts are stable twice in a row."""
    spl = ("search index=_internal source=*license_usage.log* type=Usage "
           "(idx=raw OR idx=compact OR idx=logcompact_dict) | stats sum(b) as bytes by idx st")
    deadline, prev, stable = time.time() + timeout, None, 0
    rows = []
    while time.time() < deadline:
        rows = search(spl)
        cur = sorted((r["idx"], r["st"], int(r["bytes"])) for r in rows)
        stable = stable + 1 if cur == prev and cur else 0
        if stable >= 2:
            break
        prev = cur
        time.sleep(60)
    data = collections.defaultdict(dict)
    for r in rows:
        data[r["st"]][r["idx"]] = int(r["bytes"])
    report = {}
    for st, v in sorted(data.items()):
        raw_b = v.get("raw", 0)
        comp_b = v.get("compact", 0)
        dict_b = v.get("logcompact_dict", 0)
        gain = round(100.0 * (1 - (comp_b + dict_b) / raw_b), 1) if raw_b else None
        report[st] = {"raw_bytes": raw_b, "compact_bytes": comp_b, "dictionary_bytes": dict_b, "gain_pct": gain}
        print(f"{st}: raw={raw_b} compact={comp_b} dictionary={dict_b} gain={gain}%")
    tot = {k: sum(v.get(k, 0) for v in data.values()) for k in ("raw", "compact", "logcompact_dict")}
    if tot["raw"]:
        report["_total"] = {"raw_bytes": tot["raw"], "compact_bytes": tot["compact"],
                            "dictionary_bytes": tot["logcompact_dict"],
                            "gain_pct": round(100.0 * (1 - (tot["compact"] + tot["logcompact_dict"]) / tot["raw"]), 1)}
        print("total:", report["_total"])
    report["_stable"] = stable >= 2
    with open(out_path, "w", encoding="utf-8") as f:
        json.dump(report, f, indent=2)
    return 0 if stable >= 2 else 1


def macro(word):
    raw = search(f"search index=raw {word} | stats count")
    plain = search(f"search index=compact {word} | stats count")
    via = search(f"search index=compact `logcompact_search({word})` | logcompact | search {word} | stats count")
    n_raw, n_plain, n_via = (int(r[0]["count"]) if r else 0 for r in (raw, plain, via))
    ok = n_raw > 0 and n_via == n_raw
    print(f"macro {word}: raw={n_raw} compact_plain_search={n_plain} compact_with_macro={n_via} -> {'OK' if ok else 'FAIL'}")
    return 0 if ok else 1


def dashboard(xml):
    import html
    import re
    ok = True
    for i, q in enumerate(re.findall(r"<query>(.*?)</query>", xml, re.S), 1):
        q = html.unescape(q).replace("$idx$", "compact").replace("\n", " ")
        try:
            rows = search("search " + q)
            print(f"panel {i}: {len(rows)} rows {rows[:5]}")
        except RuntimeError as e:
            ok = False
            print(f"panel {i}: FAIL {e}")
    return 0 if ok else 1


def main(argv):
    cmd = argv[1]
    try:
        if cmd == "wait-count":
            return wait_count(int(argv[2]))
        if cmd == "compare":
            return compare(argv[2])
        if cmd == "dispatch":
            return dispatch(argv[2])
        if cmd == "kv-clear":
            return kv_clear()
        if cmd == "kv-count":
            print(kv_count())
            return 0
        if cmd == "license":
            return license_bytes(argv[2])
        if cmd == "macro":
            return macro(argv[2])
        if cmd == "dashboard":
            return dashboard(sys.stdin.read())
    except urllib.error.HTTPError as e:
        print(f"HTTP {e.code}: {e.read()[:500]!r}", file=sys.stderr)
        return 2
    print(__doc__)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
