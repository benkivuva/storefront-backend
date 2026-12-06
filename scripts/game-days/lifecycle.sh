#!/usr/bin/env bash
# Lifecycle proofs: retention cleanup, the expired-order reaper, fifty-way
# refund concurrency, outbox replay idempotency and the end-to-end eventing
# pipeline. Run against a stack started by scripts/local-stack.sh up.
GD_ID=lifecycle
# shellcheck disable=SC1091
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

# 1. Retention cleanup. Plant one published row and one pending row far past
# the outbox window; only the published row is eligible for deletion.
note "planting outbox rows past the retention window"
psql_query "
INSERT INTO outbox_events (event_id, aggregate_type, aggregate_id, event_type, payload, status, created_at, published_at)
VALUES
  (gen_random_uuid(), 'lifecycle', gen_random_uuid(), 'LifecycleRetentionOld', '{}'::jsonb, 'published', now() - interval '200 hours', now() - interval '200 hours'),
  (gen_random_uuid(), 'lifecycle', gen_random_uuid(), 'LifecycleRetentionPending', '{}'::jsonb, 'pending', now() - interval '200 hours', NULL);
" >/dev/null

note "running the retention cleanup role once"
scripts/local-stack.sh cleanup >/dev/null 2>&1

OLD="$(psql_query "SELECT count(*) FROM outbox_events WHERE event_type = 'LifecycleRetentionOld';")"
KEPT="$(psql_query "SELECT count(*) FROM outbox_events WHERE event_type = 'LifecycleRetentionPending';")"
check_eq "published rows past the window are deleted" "0" "$OLD"
check_eq "pending rows are kept for replay" "1" "$KEPT"
psql_query "DELETE FROM outbox_events WHERE event_type LIKE 'LifecycleRetention%';" >/dev/null

# 2. Reaper. Place an order, expire its payment window and wait for the
# 30-second reaper tick. The order must be CANCELLED and its stock released.
note "placing an order and expiring its payment window"
STOCK_BEFORE="$(psql_query "SELECT available FROM inventory WHERE product_id = '$PRODUCT_ID';")"
if ! place_order; then
  CHECKS+=("FAIL could not place the order for the reaper proof")
else
  ORDER_ID="$(psql_query "SELECT id FROM orders ORDER BY created_at DESC, id DESC LIMIT 1;")"
  psql_query "UPDATE orders SET payment_expires_at = now() - interval '1 minute' WHERE id = '$ORDER_ID';" >/dev/null

  if wait_until "reaper cancelled the order" 90 \
    "[[ \"\$(psql_query \"SELECT status FROM orders WHERE id = '$ORDER_ID';\")\" == 'CANCELLED' ]]"; then
    CHECKS+=("PASS reaper cancelled the expired order")
  else
    CHECKS+=("FAIL reaper did not cancel the expired order")
  fi
  STATUS="$(psql_query "SELECT status FROM orders WHERE id = '$ORDER_ID';")"
  check_eq "expired order status" "CANCELLED" "$STATUS"
  STOCK_AFTER="$(psql_query "SELECT available FROM inventory WHERE product_id = '$PRODUCT_ID';")"
  check_eq "reaper released the reserved stock" "$STOCK_BEFORE" "$STOCK_AFTER"
fi

# 3. Fifty concurrent full-amount refunds create exactly one success. The test
# owns its database and provider, so it does not depend on the compose data.
note "running the fifty-way refund concurrency proof"
if go test ./test/integration/api -run TestSprint10_Refund_ConcurrentFiftyRequests \
  -count=1 -v >"$EVIDENCE/refund-concurrency.txt" 2>&1; then
  CHECKS+=("PASS fifty concurrent refunds produced exactly one refund")
else
  CHECKS+=("FAIL fifty-way refund concurrency")
  tail -20 "$EVIDENCE/refund-concurrency.txt" >&2
fi

# 4. Outbox replay over a recent window must not duplicate side effects.
note "replaying the last ten minutes"
EVENTS_BEFORE="$(psql_query "SELECT count(*) FROM processed_events;")"
FROM="$(date -u -d '10 minutes ago' +%Y-%m-%dT%H:%M:%SZ)"
TO="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
scripts/local-stack.sh replay "$FROM" "$TO" >/dev/null 2>&1
sleep 3
EVENTS_AFTER="$(psql_query "SELECT count(*) FROM processed_events;")"
check_eq "replay did not duplicate side effects" "$EVENTS_BEFORE" "$EVENTS_AFTER"
check_eq "dead-letter queue stayed empty" "0" "$(redis_streams XLEN events:dlq)"

# 5. End-to-end eventing pipeline.
note "running the end-to-end eventing pipeline"
if go test ./test/integration/api -run TestE2E_EventingPipeline \
  -count=1 -v >"$EVIDENCE/e2e-eventing.txt" 2>&1; then
  CHECKS+=("PASS end-to-end eventing pipeline")
else
  CHECKS+=("FAIL end-to-end eventing pipeline")
  tail -20 "$EVIDENCE/e2e-eventing.txt" >&2
fi

finish
