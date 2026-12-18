#!/usr/bin/env python3
# Copyright The OpenTelemetry Authors
# SPDX-License-Identifier: Apache-2.0
"""Deterministic synthetic log generator for the logcompact lab.

Writes five data sets, each split in two parts so a test can restart the
collector between them. Every value is synthetic: no real log, host or name.

    gen.py --out /data --part 1 --count 20000
"""
import argparse
import json
import os
import random
import string
from datetime import datetime, timedelta, timezone

BASE = datetime(2026, 12, 1, tzinfo=timezone.utc)
USERS = [f"user{n:03d}" for n in range(400)]
HOSTS = [f"host-{n:02d}" for n in range(40)]
SERVICES = ["orders", "billing", "catalog", "auth", "search", "cart"]


def ip(r):
    return f"10.{r.randrange(256)}.{r.randrange(256)}.{r.randrange(1, 255)}"


def ts(i, fmt):
    t = BASE + timedelta(milliseconds=137 * i)
    if fmt == "iso":
        return t.strftime("%Y-%m-%dT%H:%M:%S.") + f"{t.microsecond // 1000:03d}Z"
    if fmt == "syslog":
        return f"{t:%b} {t.day:2d} {t:%H:%M:%S}"
    return t.strftime("%m/%d/%Y %I:%M:%S %p")


def app(r, i):
    t = ts(i, "iso")
    thread = f"http-nio-8080-exec-{r.randrange(1, 33)}"
    k = r.randrange(10)
    if k == 0:
        return f"{t} ERROR [{thread}] c.e.payment.PaymentGateway - Payment declined for order {r.randrange(10**6)}: code={r.choice(['51', '05', '14'])} retry={r.randrange(3)}"
    if k == 1:
        return f"{t} WARN  [{thread}] c.e.http.RateLimiter - Rate limit reached for client {ip(r)} on /api/v2/{r.choice(SERVICES)} ({r.randrange(100, 999)} req/min)"
    if k == 2:
        return f"{t} DEBUG [{thread}] c.e.cache.RedisCache - Cache miss for key session:{r.randrange(16**8):08x} in {r.randrange(1, 9)} ms"
    if k == 3:
        return f"{t} INFO  [{thread}] c.e.auth.LoginService - User {r.choice(USERS)} logged in from {ip(r)} using method {r.choice(['password', 'sso', 'mfa'])}"
    if k == 4:
        return f"{t} INFO  [scheduler-1] c.e.jobs.ReportJob - Job nightly-report finished: {r.randrange(1000)} rows exported in {r.randrange(10, 5000)} ms"
    return f"{t} INFO  [{thread}] c.e.orders.OrderService - Order {r.randrange(10**6)} created for customer {r.randrange(10**5)} with {r.randrange(1, 12)} items, total {r.randrange(100, 99999) / 100:.2f} EUR in {r.randrange(3, 400)} ms"


def syslog(r, i):
    t = ts(i, "syslog")
    h = r.choice(HOSTS)
    pid = r.randrange(300, 65000)
    k = r.randrange(6)
    if k == 0:
        return f"{t} {h} sshd[{pid}]: Accepted publickey for {r.choice(USERS)} from {ip(r)} port {r.randrange(1024, 65535)} ssh2: ED25519 SHA256:{''.join(r.choices(string.ascii_letters + string.digits, k=43))}"
    if k == 1:
        return f"{t} {h} sshd[{pid}]: Failed password for invalid user {r.choice(['admin', 'test', 'oracle', 'pi'])} from {ip(r)} port {r.randrange(1024, 65535)} ssh2"
    if k == 2:
        return f"{t} {h} CRON[{pid}]: (root) CMD (/usr/lib/sysstat/debian-sa1 1 1)"
    if k == 3:
        return f"{t} {h} systemd[1]: Started Session {r.randrange(1, 9999)} of User {r.choice(USERS)}."
    if k == 4:
        return f"{t} {h} sudo[{pid}]:   {r.choice(USERS)} : TTY=pts/{r.randrange(9)} ; PWD=/home/{r.choice(USERS)} ; USER=root ; COMMAND=/usr/bin/systemctl restart {r.choice(SERVICES)}"
    return f"{t} {h} kernel: [{r.randrange(10**6)}.{r.randrange(10**6):06d}] IN=eth0 OUT= SRC={ip(r)} DST={ip(r)} LEN={r.randrange(40, 1500)} PROTO=TCP SPT={r.randrange(1024, 65535)} DPT={r.choice([22, 80, 443, 3389])}"


def wineventlog(r, i):
    t = ts(i, "win")
    user = r.choice(USERS)
    code = r.choice([4624, 4624, 4634, 4625])
    msg = {
        4624: "An account was successfully logged on.",
        4634: "An account was logged off.",
        4625: "An account failed to log on.",
    }[code]
    return "\n".join([
        t,
        "LogName=Security",
        f"EventCode={code}",
        "EventType=0",
        f"ComputerName={r.choice(HOSTS)}.example.test",
        "SourceName=Microsoft Windows security auditing.",
        "Type=Information",
        f"RecordNumber={1000000 + i}",
        "Keywords=Audit Success" if code != 4625 else "Keywords=Audit Failure",
        "TaskCategory=Logon",
        "OpCode=Info",
        f"Message={msg}",
        "",
        "Subject:",
        "\tSecurity ID:\t\tS-1-5-18",
        "\tAccount Name:\t\t" + r.choice(HOSTS).upper() + "$",
        "\tAccount Domain:\t\tEXAMPLE",
        f"\tLogon ID:\t\t0x{r.randrange(16**6):X}",
        "",
        "New Logon:",
        f"\tSecurity ID:\t\tS-1-5-21-1000-2000-3000-{r.randrange(1000, 9999)}",
        f"\tAccount Name:\t\t{user}",
        "\tAccount Domain:\t\tEXAMPLE",
        f"\tLogon Type:\t\t{r.choice([2, 3, 10])}",
        f"\tSource Network Address:\t{ip(r)}",
        f"\tSource Port:\t\t{r.randrange(1024, 65535)}",
    ])


def jsonlog(r, i):
    k = r.randrange(4)
    rec = {"ts": ts(i, "iso"), "level": "INFO", "service": r.choice(SERVICES)}
    if k == 0:
        rec.update(msg="request completed", method=r.choice(["GET", "POST"]), path=f"/api/v1/items/{r.randrange(10**5)}", status=r.choice([200, 200, 201, 404]), duration_ms=r.randrange(1, 900))
    elif k == 1:
        rec.update(level="WARN", msg="slow query", table=r.choice(["orders", "users"]), rows=r.randrange(10**4), duration_ms=r.randrange(500, 9000))
    elif k == 2:
        rec.update(msg="user action", user=r.choice(USERS), action=r.choice(["view", "add_to_cart", "checkout"]), item=r.randrange(10**5))
    else:
        rec.update(level="ERROR", msg="upstream error", upstream=f"http://{r.choice(SERVICES)}.svc:8080", error="connection reset by peer", attempt=r.randrange(1, 4))
    return json.dumps(rec)


def highcard(r, i):
    words = ["".join(r.choices(string.ascii_lowercase + string.digits, k=r.randrange(3, 12))) for _ in range(r.randrange(4, 10))]
    return f"{ts(i, 'iso')} trace={r.randrange(16**16):016x} " + " ".join(words)


SETS = {"app": app, "syslog": syslog, "wineventlog": wineventlog, "json": jsonlog, "highcard": highcard}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default="/data")
    ap.add_argument("--part", type=int, choices=[1, 2], required=True)
    ap.add_argument("--count", type=int, default=20000, help="events per data set, both parts")
    a = ap.parse_args()
    half = a.count // 2
    lo, hi = (0, half) if a.part == 1 else (half, a.count)
    for name, fn in SETS.items():
        d = os.path.join(a.out, name)
        os.makedirs(d, exist_ok=True)
        r = random.Random(f"{name}-seed")
        lines = [fn(r, i) for i in range(a.count)][lo:hi]
        with open(os.path.join(d, f"{name}.log"), "a", encoding="utf-8", newline="\n") as f:
            for line in lines:
                f.write(line + "\n")
        print(f"{name}: wrote events {lo}..{hi - 1}")


if __name__ == "__main__":
    main()
