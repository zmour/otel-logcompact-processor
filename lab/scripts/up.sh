#!/usr/bin/env bash
# Packages the Splunk apps, starts Splunk and waits until it is healthy.
# APP_DIR: checkout of otel_log_compact_for_splunk (default: next to this repo).
source "$(dirname "$0")/common.sh"
APP_DIR="$(cd "${APP_DIR:-$LAB/../../otel_log_compact_for_splunk}" && pwd)"
mkdir -p build/apps
docker run --rm -v "$(dpath "$APP_DIR"):/app" -w /app python:3.12.8-slim python -I tools/package.py >/dev/null
cp "$APP_DIR"/dist/otel_log_compact_for_splunk-*.tgz build/apps/otel_log_compact_for_splunk.tgz
tar -C splunk/apps -czf build/apps/logcompact_lab.tgz logcompact_lab
dc up -d splunk
echo "waiting for Splunk to be healthy..."
for _ in $(seq 1 120); do
  cid="$(dc ps -q splunk)"
  [ -n "$cid" ] || { echo "splunk container is gone" >&2; exit 1; }
  st="$(docker inspect -f '{{.State.Health.Status}}' "$cid")"
  # Healthy is not enough: Ansible then installs the apps and restarts
  # splunkd. Wait for the end of the playbook and for the lab indexes.
  if [ "$st" = healthy ] && docker logs "$cid" 2>&1 | grep -q "Ansible playbook complete"; then
    ok=1
    for idx in raw compact logcompact_dict; do
      code="$(curl -sk -w '\n%{http_code}' -u "admin:$SPLUNK_PASSWORD" "https://127.0.0.1:8089/servicesNS/nobody/-/data/indexes/$idx" | tail -n 1)"
      [ "$code" = 200 ] || ok=0
    done
    [ "$ok" = 1 ] && { echo "Splunk is up with indexes raw, compact, logcompact_dict: https://127.0.0.1:8089 (admin password in lab/.env)"; exit 0; }
  fi
  [ "$st" = unhealthy ] && { docker logs --tail 50 "$cid" >&2; exit 1; }
  sleep 10
done
echo "Splunk did not become healthy in 20 minutes" >&2; exit 1
