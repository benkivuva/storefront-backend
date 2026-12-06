#!/usr/bin/env bash
# GD-4: kill the relay while it has work, then prove the backlog drains with
# no lost events and no dead letters.
GD_ID=gd4-relay-kill
# shellcheck disable=SC1091
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

note "stopping the relay and creating a backlog"
"${COMPOSE[@]}" stop worker-relay >/dev/null
for _ in $(seq 1 5); do place_order; done
PENDING="$(psql_query "SELECT count(*) FROM outbox_events WHERE status = 'pending';")"
check_ge "backlog exists before the kill" "$PENDING" "5"

note "starting the relay and killing it mid-publish"
"${COMPOSE[@]}" start worker-relay >/dev/null
sleep 1
RELAY_ID="$("${COMPOSE[@]}" ps -q worker-relay)"
if [[ -n "$RELAY_ID" ]]; then
  docker kill "$RELAY_ID" >/dev/null
  CHECKS+=("PASS relay killed: ${RELAY_ID:0:12}")
else
  CHECKS+=("FAIL could not find the relay container")
fi

# Wait for the kill to take effect, then start the relay explicitly. Relying on
# Docker's exponential restart backoff makes the timing non-deterministic; the
# explicit start is the local analogue of the orchestrator replacing the pod.
for _ in $(seq 1 30); do
  state="$("${COMPOSE[@]}" ps --format '{{.State}}' worker-relay)"
  [[ "$state" != "running" ]] && break
  sleep 1
done
"${COMPOSE[@]}" start worker-relay >/dev/null

for _ in $(seq 1 60); do
  RELAY_ID="$("${COMPOSE[@]}" ps -q worker-relay)"
  [[ -n "$RELAY_ID" ]] && break
  sleep 1
done
check_ge "relay container is running again" "$("${COMPOSE[@]}" ps -q worker-relay | wc -l)" "1"
if ! wait_until "outbox drained after restart" 120 \
  "[[ \"\$(psql_query \"SELECT count(*) FROM outbox_events WHERE status = 'pending';\")\" == \"0\" ]]"; then
  CHECKS+=("FAIL outbox did not drain after the relay restart")
fi

DEAD="$(psql_query "SELECT count(*) FROM outbox_events WHERE status = 'dead';")"
check_eq "no events were marked dead" "0" "$DEAD"
PUBLISHED="$(psql_query "SELECT count(*) FROM outbox_events WHERE status = 'published';")"
check_ge "events were published" "$PUBLISHED" "5"

finish
