#!/usr/bin/env bash
# Run every local game day from a clean stack. Failures are recorded and the
# run continues so one broken game day does not hide the others.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

GAMES=(gd1-cache-down gd2-streams-restart gd3-postgres-restart gd4-relay-kill gd5-consumer-kill gd6-provider-outage)
FAILED=0

# --short is accepted for the plan's documented invocation; the local harness
# always runs the six P0 game days.
if [[ "${1:-}" == "--short" ]]; then
  shift
fi

for game in "${GAMES[@]}"; do
  printf '\n===== %s =====\n' "$game"
  scripts/local-stack.sh reset >/dev/null 2>&1 || true
  if ! scripts/local-stack.sh up >/dev/null 2>&1; then
    printf '[run-all] stack did not start for %s\n' "$game" >&2
    FAILED=1
    continue
  fi
  if ! "scripts/game-days/$game.sh"; then
    FAILED=1
  fi
done

printf '\n===== summary =====\n'
for game in "${GAMES[@]}"; do
  result=".local/evidence/gameday/$game/result.json"
  if [[ -f "$result" ]]; then
    jq -r '"\(.id): \(.verdict)"' "$result"
  else
    printf '%s: NO RESULT\n' "$game"
  fi
done

exit "$FAILED"
