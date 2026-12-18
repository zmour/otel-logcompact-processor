#!/usr/bin/env bash
# End-to-end test. From a clean lab:
#  1. part 1 of every data set -> raw and compact indexes
#  2. collector restart, part 2
#  3. dictionary synced to the KV Store, every compact event decoded and
#     compared (count and SHA-256) with the raw index
#  4. KV Store emptied, rebuilt from the index, compared again
source "$(dirname "$0")/common.sh"
TOTAL=$((COUNT * 5))
HALF=$((TOTAL / 2))
dc down -v --remove-orphans
bash scripts/up.sh
dc --profile tools run --rm loggen --part 1 --count "$COUNT"
dc up -d collector
check wait-count "$HALF"
echo "== restarting the collector"
dc restart collector
dc --profile tools run --rm loggen --part 2 --count "$COUNT"
check wait-count "$TOTAL"
echo "== dictionary -> KV Store (scheduled search, run now)"
check dispatch "LogCompact - Sync dictionary to KV Store"
check compare results/e2e-after-restart.json
echo "== KV Store emptied"
check kv-clear
echo "== KV Store rebuilt from the index"
check dispatch "LogCompact - Rebuild KV Store from index"
echo "templates in KV Store: $(check kv-count)"
check compare results/e2e-after-rebuild.json
echo "== keyword macro and dashboard"
check macro declined
check dashboard < "$APP_DIR/default/data/ui/views/logcompact_overview.xml"
echo "E2E OK"
