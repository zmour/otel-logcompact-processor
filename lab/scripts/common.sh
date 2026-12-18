#!/usr/bin/env bash
# Shared helpers for the lab scripts. Secrets are generated locally into
# lab/.env (git-ignored) and never committed.
set -euo pipefail
LAB="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$LAB"
if [ ! -f .env ]; then
  rnd() { od -An -N24 -tx1 /dev/urandom | tr -d ' \n'; }
  { echo "SPLUNK_PASSWORD=Lab-$(rnd)"; echo "HEC_TOKEN=$(rnd | sed -E 's/(.{8})(.{4})(.{4})(.{4})(.{12}).*/\1-\2-\3-\4-\5/')"; } > .env
fi
set -a; . ./.env; set +a
COUNT="${COUNT:-20000}"
APP_DIR="$(cd "${APP_DIR:-$LAB/../../otel_log_compact_for_splunk}" && pwd)"
PY="$(command -v python3 2>/dev/null || command -v python)"
# Windows' python3 alias may be the Store stub: prefer a working interpreter.
"$PY" -c 'import sys' 2>/dev/null || PY="$(command -v python)"
check() { "$PY" -I scripts/check.py "$@"; }
dc() { docker compose -f docker-compose.yaml "$@"; }
mkdir -p results
# Host path as Docker expects it (Windows path under Git Bash, as is elsewhere).
dpath() { if command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else echo "$1"; fi; }
command -v cygpath >/dev/null 2>&1 && export MSYS_NO_PATHCONV=1
