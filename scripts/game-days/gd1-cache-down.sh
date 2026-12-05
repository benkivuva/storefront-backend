#!/usr/bin/env bash
# GD-1: stop the cache, prove Postgres fallback and recovery.
GD_ID=gd1-cache-down
# shellcheck disable=SC1091
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

note "warming the cache"
for _ in $(seq 1 20); do
  curl -fsS -o /dev/null "$BASE_URL/api/v1/products?limit=20"
done
BEFORE_HITS="$(curl -fsS "$BASE_URL/metrics" | awk '/^cache_hits_total/ {print $2; exit}')"
BEFORE_HITS="${BEFORE_HITS:-0}"

note "stopping redis-cache"
"${COMPOSE[@]}" stop redis-cache >/dev/null

FAILURES=0
for _ in $(seq 1 100); do
  code="$(api_code GET '/api/v1/products?limit=20')"
  [[ "$code" == "200" ]] || FAILURES=$((FAILURES + 1))
done

note "starting redis-cache"
"${COMPOSE[@]}" start redis-cache >/dev/null
wait_redis_cache

for _ in $(seq 1 50); do
  curl -fsS -o /dev/null "$BASE_URL/api/v1/products?limit=20"
done
AFTER_HITS="$(curl -fsS "$BASE_URL/metrics" | awk '/^cache_hits_total/ {print $2; exit}')"
AFTER_HITS="${AFTER_HITS:-0}"

check_eq "catalog stayed 200 with the cache down" "0" "$FAILURES"
check_ge "cache hits resume after restart" "$AFTER_HITS" "$((BEFORE_HITS + 20))"
finish
