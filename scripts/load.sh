#!/usr/bin/env bash
# Run a k6 load profile against the local stack and preserve the evidence.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

MODE="${1:-}"
if [[ ! "$MODE" =~ ^(mixed|flashsale|soak)$ ]]; then
  echo "usage: scripts/load.sh <mixed|flashsale|soak>" >&2
  exit 1
fi
if [[ ! -f .local/load.env ]]; then
  echo "missing .local/load.env; run scripts/local-stack.sh up" >&2
  exit 1
fi
if ! command -v k6 >/dev/null; then
  echo "k6 is not installed" >&2
  exit 1
fi

# shellcheck disable=SC1091
source .local/load.env

COMPOSE=(docker compose --env-file .local/stack.env --profile local)
psql_query() {
  "${COMPOSE[@]}" exec -T postgres \
    psql -U storefront -d storefront -tAc "$1"
}

EVIDENCE=".local/evidence/load-$MODE${LOAD_LABEL:+-$LOAD_LABEL}"
rm -rf "$EVIDENCE"
mkdir -p "$EVIDENCE"

export BASE_URL="${BASE_URL:-http://localhost:8080}"
export DURATION="${DURATION:-60s}"
export USERS_FILE="${USERS_FILE:-$LOAD_USERS_FILE}"

case "$MODE" in
  mixed)
    SCRIPT=test/load/mixed.js
    export READ_RATE="${READ_RATE:-900}"
    export CHECKOUT_RATE="${CHECKOUT_RATE:-50}"
    export WEBHOOK_RATE="${WEBHOOK_RATE:-20}"
    ;;
  soak)
    SCRIPT=test/load/soak.js
    export DURATION="${DURATION:-60m}"
    export READ_RATE="${READ_RATE:-150}"
    export CHECKOUT_RATE="${CHECKOUT_RATE:-10}"
    export WEBHOOK_RATE="${WEBHOOK_RATE:-5}"
    ;;
  flashsale)
    SCRIPT=test/load/flashsale.js
    export PRODUCT_ID="$FLASH_PRODUCT_ID"
    export USERS_FILE="$LOAD_USERS_FILE"
    FLASH_INITIAL_STOCK="${FLASH_INITIAL_STOCK:-20}"
    psql_query "UPDATE inventory SET available = $FLASH_INITIAL_STOCK WHERE product_id = '$FLASH_PRODUCT_ID';" >/dev/null
    psql_query "DELETE FROM cart_items WHERE cart_id IN (SELECT id FROM carts WHERE user_id IN (SELECT id FROM users WHERE email LIKE 'load-%@example.test'));" >/dev/null
    INITIAL_STOCK="$FLASH_INITIAL_STOCK"
    ;;
esac

echo "[load] $MODE: reads=${READ_RATE:-n/a} checkouts=${CHECKOUT_RATE:-n/a} webhooks=${WEBHOOK_RATE:-n/a} duration=$DURATION"

# Sample container memory for the duration of the run.
(
  while true; do
    docker stats --no-stream --format '{{.Name}} {{.MemUsage}} {{.CPUPerc}}' >> "$EVIDENCE/docker-stats.txt" 2>/dev/null || true
    sleep 30
  done
) &
SAMPLER=$!
trap 'kill "$SAMPLER" 2>/dev/null || true' EXIT

set +e
k6 run --summary-export "$EVIDENCE/summary.json" "$SCRIPT" 2>&1 | tee "$EVIDENCE/k6.txt"
K6_EXIT=${PIPESTATUS[0]}
set -e

kill "$SAMPLER" 2>/dev/null || true
wait "$SAMPLER" 2>/dev/null || true
trap - EXIT

VERDICT=PASS
if [[ "$K6_EXIT" -ne 0 ]]; then
  VERDICT=FAIL
fi

if [[ "$MODE" == "flashsale" ]]; then
  FINAL_STOCK="$(psql_query "SELECT available FROM inventory WHERE product_id = '$FLASH_PRODUCT_ID';")"
  SOLD="$(psql_query "SELECT COALESCE(SUM(oi.quantity),0) FROM order_items oi JOIN orders o ON o.id = oi.order_id WHERE oi.product_id = '$FLASH_PRODUCT_ID' AND o.status <> 'CANCELLED';")"
  EXPECTED=$((INITIAL_STOCK - FINAL_STOCK))
  if [[ "$FINAL_STOCK" -lt 0 || "$SOLD" -ne "$EXPECTED" || "$SOLD" -gt "$INITIAL_STOCK" ]]; then
    VERDICT=FAIL
  fi
  jq -n \
    --arg mode "$MODE" --arg verdict "$VERDICT" \
    --argjson initial "$INITIAL_STOCK" --argjson final "$FINAL_STOCK" \
    --argjson sold "$SOLD" --argjson k6_exit "$K6_EXIT" \
    '{mode:$mode, verdict:$verdict, initial_stock:$initial, final_stock:$final, sold:$sold, k6_exit:$k6_exit}' \
    > "$EVIDENCE/result.json"
else
  jq -n \
    --arg mode "$MODE" --arg verdict "$VERDICT" \
    --argjson reads "${READ_RATE:-0}" --argjson checkouts "${CHECKOUT_RATE:-0}" \
    --argjson webhooks "${WEBHOOK_RATE:-0}" --argjson k6_exit "$K6_EXIT" \
    '{mode:$mode, verdict:$verdict, reads:$reads, checkouts:$checkouts, webhooks:$webhooks, k6_exit:$k6_exit}' \
    > "$EVIDENCE/result.json"
fi

echo "[load] $MODE: $VERDICT (evidence: $EVIDENCE)"
[[ "$VERDICT" == "PASS" ]]
