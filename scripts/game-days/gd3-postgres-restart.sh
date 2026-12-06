#!/usr/bin/env bash
# GD-3: restart Postgres and prove committed state survives and the pool
# reconnects. This is a restart/reconnect proof, not a Cloud SQL HA failover.
GD_ID=gd3-postgres-restart
# shellcheck disable=SC1091
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

BEFORE_ORDERS="$(psql_query 'SELECT count(*) FROM orders;')"
BEFORE_OUTBOX="$(psql_query 'SELECT count(*) FROM outbox_events;')"
BEFORE_STOCK="$(psql_query "SELECT available FROM inventory WHERE product_id = '$PRODUCT_ID';")"

note "placing one order before the restart"
place_order
BEFORE_ORDERS="$(psql_query 'SELECT count(*) FROM orders;')"

note "restarting postgres"
"${COMPOSE[@]}" restart postgres >/dev/null
wait_db 90
wait_http "$INTERNAL/readyz" 90

AFTER_ORDERS="$(psql_query 'SELECT count(*) FROM orders;')"
AFTER_OUTBOX="$(psql_query 'SELECT count(*) FROM outbox_events;')"
AFTER_STOCK="$(psql_query "SELECT available FROM inventory WHERE product_id = '$PRODUCT_ID';")"

check_eq "committed orders survived" "$BEFORE_ORDERS" "$AFTER_ORDERS"
check_ge "outbox rows survived" "$AFTER_OUTBOX" "$BEFORE_OUTBOX"
check_eq "stock ledger is consistent" "$((BEFORE_STOCK - 1))" "$AFTER_STOCK"

# The API reaches Postgres through PgBouncer. Its pooled server connections are
# stale for a moment after the restart, so the first checkout can fail while the
# pool reconnects. Retry for a bounded window; a failed attempt must not commit
# an order, so the "+1 order" assertion below still holds.
note "placing one order after the restart (retry while the pool reconnects)"
RECOVERED=0
for attempt in $(seq 1 30); do
  if place_order; then
    RECOVERED=1
    CHECKS+=("PASS checkout after restart: 201 (attempt $attempt)")
    break
  fi
  sleep 2
done
if [[ "$RECOVERED" == "0" ]]; then
  CHECKS+=("FAIL checkout after restart")
fi
FINAL_ORDERS="$(psql_query 'SELECT count(*) FROM orders;')"
check_eq "one new order after restart" "$((AFTER_ORDERS + 1))" "$FINAL_ORDERS"

finish
