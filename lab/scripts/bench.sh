#!/usr/bin/env bash
# Volume measurement from license_usage.log (dictionary included), per data
# set. Runs after `make e2e` on the same lab; starts it if it has no data.
source "$(dirname "$0")/common.sh"
if ! dc ps --status running -q splunk | grep -q .; then bash scripts/e2e.sh; fi
check license results/license-usage.json
curl -s http://127.0.0.1:8888/metrics | grep '^otelcol_processor_logcompact' > results/collector-metrics.txt || true
cat results/collector-metrics.txt
