#!/usr/bin/env bash
# Complete a demo order locally by driving the mock payment provider:
#   1. log in as the seeded demo user (or use ACCESS_TOKEN)
#   2. initiate a card payment for the order
#   3. deliver the mock provider's success webhook
#
# Usage: scripts/mock-pay.sh <order-id>
#    or: ACCESS_TOKEN=... scripts/mock-pay.sh <order-id>
set -euo pipefail

BASE_URL="${BASE_URL:-${API_BASE_URL:-http://localhost:8080}}"
ORDER_ID="${1:-}"
if [[ -z "$ORDER_ID" ]]; then
  echo "usage: $0 <order-id>" >&2
  exit 1
fi
if ! command -v jq >/dev/null 2>&1; then
  echo "jq is required" >&2
  exit 1
fi

EMAIL="${DEMO_EMAIL:-demo@example.test}"
PASSWORD="${DEMO_PASSWORD:-Demo-Password-123!}"

if [[ -z "${ACCESS_TOKEN:-}" ]]; then
  ACCESS_TOKEN="$(curl -fsS -X POST "$BASE_URL/api/v1/auth/login" \
    -H 'Content-Type: application/json' \
    -d "{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\"}" | jq -r '.access_token')"
fi
if [[ -z "$ACCESS_TOKEN" || "$ACCESS_TOKEN" == "null" ]]; then
  echo "login failed; is the stack running and the demo user seeded?" >&2
  exit 1
fi

ORDER="$(curl -fsS "$BASE_URL/api/v1/orders/$ORDER_ID" \
  -H "Authorization: Bearer $ACCESS_TOKEN")"
AMOUNT="$(jq -r '.total_minor' <<<"$ORDER")"
if [[ -z "$AMOUNT" || "$AMOUNT" == "null" ]]; then
  echo "order $ORDER_ID not found or not owned by $EMAIL" >&2
  exit 1
fi

PAYMENT="$(curl -fsS -X POST "$BASE_URL/api/v1/orders/$ORDER_ID/payments" \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $ACCESS_TOKEN" \
  -H "Idempotency-Key: mock-pay-$(date +%s%N)" \
  -d '{"method":"card"}')"
REF="$(jq -r '.provider_reference' <<<"$PAYMENT")"
if [[ -z "$REF" || "$REF" == "null" ]]; then
  echo "payment initiation failed: $PAYMENT" >&2
  exit 1
fi

EVENT_ID="mock-event-$(date +%s%N)"
curl -fsS -o /dev/null -X POST "$BASE_URL/api/v1/webhooks/mock" \
  -H 'Content-Type: application/json' \
  -d "{\"event_id\":\"$EVENT_ID\",\"reference\":\"$REF\",\"status\":\"SUCCEEDED\",\"amount_minor\":$AMOUNT,\"currency\":\"KES\",\"transaction_id\":\"mock-txn-$(date +%s%N)\"}"

echo "order $ORDER_ID marked paid (reference $REF, amount $AMOUNT KES minor)"
