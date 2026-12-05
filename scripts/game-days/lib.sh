#!/usr/bin/env bash
# Shared helpers for the executable game days.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

: "${GD_ID:?set GD_ID before sourcing lib.sh}"
if [[ ! -f .local/load.env ]]; then
  echo "missing .local/load.env; run scripts/local-stack.sh up" >&2
  exit 1
fi
# shellcheck disable=SC1091
source .local/load.env

COMPOSE=(docker compose --env-file .local/stack.env --profile local)
INTERNAL="${INTERNAL:-http://localhost:9090}"
EVIDENCE=".local/evidence/gameday/$GD_ID"
rm -rf "$EVIDENCE"
mkdir -p "$EVIDENCE"
CHECKS=()

note() { printf '[%s] %s\n' "$GD_ID" "$*" >&2; }

psql_query() {
  "${COMPOSE[@]}" exec -T postgres \
    psql -U storefront -d storefront -tAc "$1"
}

redis_streams() { "${COMPOSE[@]}" exec -T redis-streams redis-cli "$@"; }
redis_cache() { "${COMPOSE[@]}" exec -T redis-cache redis-cli "$@"; }

api_code() {
  local method="$1" path="$2" token="${3:-}" body="${4:-}" extra="${5:-}"
  local args=(-sS -o /dev/null -w '%{http_code}' -X "$method" "$BASE_URL$path" -H 'Content-Type: application/json')
  [[ -n "$token" ]] && args+=(-H "Authorization: Bearer $token")
  [[ -n "$body" ]] && args+=(-d "$body")
  [[ -n "$extra" ]] && args+=(-H "$extra")
  curl "${args[@]}"
}

wait_db() {
  local tries="${1:-60}"
  for _ in $(seq 1 "$tries"); do
    if psql_query 'SELECT 1;' >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  note "postgres did not become ready"
  return 1
}

wait_http() {
  local url="$1" tries="${2:-60}"
  for _ in $(seq 1 "$tries"); do
    if curl -fsS -o /dev/null --max-time 2 "$url"; then return 0; fi
    sleep 1
  done
  note "timed out waiting for $url"
  return 1
}

wait_redis_streams() {
  for _ in $(seq 1 60); do
    if redis_streams PING 2>/dev/null | grep -q PONG; then return 0; fi
    sleep 1
  done
  note "redis-streams did not become ready"
  return 1
}

wait_redis_cache() {
  for _ in $(seq 1 60); do
    if redis_cache PING 2>/dev/null | grep -q PONG; then return 0; fi
    sleep 1
  done
  note "redis-cache did not become ready"
  return 1
}

wait_until() {
  local name="$1" tries="$2" command="$3"
  for _ in $(seq 1 "$tries"); do
    if eval "$command" >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  note "timed out waiting for $name"
  return 1
}

place_order() {
  local key="gd-${GD_ID}-$(date +%s%N)-$RANDOM"
  local add code cart total
  add="$(api_code POST /api/v1/cart/items "$ACCESS_TOKEN" \
    "{\"product_id\":\"$PRODUCT_ID\",\"quantity\":1}")"
  if [[ "$add" != "204" ]]; then
    note "cart add returned $add"
    return 1
  fi
  cart="$(curl -fsS "$BASE_URL/api/v1/cart" -H "Authorization: Bearer $ACCESS_TOKEN")"
  total=$(( $(jq -r '.total_minor' <<<"$cart") + 50000 ))
  code="$(api_code POST /api/v1/checkout "$ACCESS_TOKEN" \
    "{\"address_id\":\"$ADDRESS_ID\",\"expected_total_minor\":$total}" "Idempotency-Key: $key")"
  if [[ "$code" != "201" ]]; then
    note "checkout returned $code"
    return 1
  fi
}

check_eq() {
  local name="$1" expected="$2" actual="$3"
  if [[ "$expected" == "$actual" ]]; then
    CHECKS+=("PASS $name: $actual")
  else
    CHECKS+=("FAIL $name: expected $expected, got $actual")
  fi
}

check_ge() {
  local name="$1" actual="$2" minimum="$3"
  if [[ "$actual" =~ ^[0-9]+$ && "$minimum" =~ ^[0-9]+$ ]] && (( actual >= minimum )); then
    CHECKS+=("PASS $name: $actual >= $minimum")
  else
    CHECKS+=("FAIL $name: expected >= $minimum, got $actual")
  fi
}

finish() {
  local verdict=PASS check checks='[]'
  for check in "${CHECKS[@]}"; do
    checks="$(jq -c --arg c "$check" '. + [$c]' <<<"$checks")"
    [[ "$check" == FAIL* ]] && verdict=FAIL
  done
  jq -n --arg id "$GD_ID" --arg verdict "$verdict" --argjson checks "$checks" \
    '{id:$id, verdict:$verdict, checks:$checks}' > "$EVIDENCE/result.json"
  cat "$EVIDENCE/result.json"
  [[ "$verdict" == "PASS" ]]
}
