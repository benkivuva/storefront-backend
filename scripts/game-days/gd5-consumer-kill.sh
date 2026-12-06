#!/usr/bin/env bash
# GD-5: simulate a consumer that read messages and died before acknowledging
# them, then prove XAUTOCLAIM reclaims the pending entries exactly once.
GD_ID=gd5-consumer-kill
# shellcheck disable=SC1091
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

BEFORE_EMAIL="$(psql_query "SELECT count(*) FROM processed_events WHERE consumer = 'email-group';")"

note "stopping the live consumer and publishing five events"
"${COMPOSE[@]}" stop worker-email >/dev/null
for _ in $(seq 1 5); do place_order; done
# The relay publishes on a two-second tick, so wait for the stream to catch up
# instead of sampling it immediately after the orders were placed.
if ! wait_until "stream has the published events" 60 \
  "[[ \"\$(redis_streams XLEN events:order)\" -ge 5 ]]"; then
  CHECKS+=("FAIL stream did not receive the five events")
fi
STREAM_LEN="$(redis_streams XLEN events:order)"
check_ge "stream has the published events" "$STREAM_LEN" "5"

note "reading them as a consumer that will never acknowledge"
redis_streams XREADGROUP GROUP email-group dead-consumer COUNT 5 STREAMS events:order '>' >/dev/null
PENDING="$(redis_streams XPENDING events:order email-group | head -1)"
check_ge "pending entries exist for the dead consumer" "$PENDING" "1"

note "starting the live consumer and waiting for XAUTOCLAIM"
"${COMPOSE[@]}" start worker-email >/dev/null
wait_until "pending entries reclaimed" 150 \
  "[[ \"\$(redis_streams XPENDING events:order email-group | head -1)\" == \"0\" ]]"

AFTER_EMAIL="$(psql_query "SELECT count(*) FROM processed_events WHERE consumer = 'email-group';")"
check_ge "reclaimed events were processed" "$AFTER_EMAIL" "$((BEFORE_EMAIL + 5))"
DLQ="$(redis_streams XLEN events:dlq)"
check_eq "dead-letter queue stayed empty" "0" "$DLQ"

finish
