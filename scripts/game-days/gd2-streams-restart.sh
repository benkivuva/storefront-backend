#!/usr/bin/env bash
# GD-2: restart Redis streams and prove AOF persistence, pending reclaim and
# replay deduplication.
GD_ID=gd2-streams-restart
# shellcheck disable=SC1091
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

BEFORE_EMAIL="$(psql_query "SELECT count(*) FROM processed_events WHERE consumer = 'email-group';")"

note "stopping the relay and creating five pending outbox events"
"${COMPOSE[@]}" stop worker-relay >/dev/null
for _ in $(seq 1 5); do place_order; done
PENDING="$(psql_query "SELECT count(*) FROM outbox_events WHERE status = 'pending';")"
check_ge "outbox has pending events" "$PENDING" "5"

note "starting the relay and draining the outbox"
"${COMPOSE[@]}" start worker-relay >/dev/null
wait_until "outbox drained" 90 \
  "[[ \"\$(psql_query \"SELECT count(*) FROM outbox_events WHERE status = 'pending';\")\" == \"0\" ]]"

note "stopping the email consumer and restarting redis-streams"
"${COMPOSE[@]}" stop worker-email >/dev/null
sleep 2
"${COMPOSE[@]}" restart redis-streams >/dev/null
wait_redis_streams
STREAM_LEN="$(redis_streams XLEN events:order)"
check_ge "stream survived the restart" "$STREAM_LEN" "5"

note "starting the email consumer and waiting for the backlog"
"${COMPOSE[@]}" start worker-email >/dev/null
wait_until "email consumer caught up" 120 \
  "[[ \"\$(psql_query \"SELECT count(*) FROM processed_events WHERE consumer = 'email-group';\")\" -ge \"$((BEFORE_EMAIL + 5))\" ]]"
AFTER_EMAIL="$(psql_query "SELECT count(*) FROM processed_events WHERE consumer = 'email-group';")"
check_ge "events processed after restart" "$AFTER_EMAIL" "$((BEFORE_EMAIL + 5))"

note "replaying the last ten minutes"
FROM="$(date -u -d '10 minutes ago' +%Y-%m-%dT%H:%M:%SZ)"
TO="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
"${COMPOSE[@]}" run --rm --no-deps worker-relay /worker replay --from="$FROM" --to="$TO" >/dev/null
sleep 3
REPLAY_EMAIL="$(psql_query "SELECT count(*) FROM processed_events WHERE consumer = 'email-group';")"
check_eq "replay did not duplicate side effects" "$AFTER_EMAIL" "$REPLAY_EMAIL"

DLQ="$(redis_streams XLEN events:dlq)"
check_eq "dead-letter queue stayed empty" "0" "$DLQ"
PENDING_AFTER="$(redis_streams XPENDING events:order email-group | head -1)"
check_eq "no entries left pending" "0" "$PENDING_AFTER"

finish
