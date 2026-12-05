#!/usr/bin/env bash
# Create deterministic load fixtures against a running local stack.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

BASE_URL="${BASE_URL:-http://localhost:8080}"
LOCAL_DIR="$ROOT/.local"
COMPOSE=(docker compose --env-file "$LOCAL_DIR/stack.env" --profile local)
PASSWORD="${LOAD_PASSWORD:-LoadTest-Password-123!}"
CUSTOMER_EMAIL="${LOAD_CUSTOMER_EMAIL:-load-customer@example.test}"
ADMIN_EMAIL="${LOAD_ADMIN_EMAIL:-load-admin@example.test}"
USER_COUNT="${LOAD_USERS:-25}"

log() { printf '[bootstrap] %s\n' "$*" >&2; }

psql_query() {
  "${COMPOSE[@]}" exec -T postgres \
    psql -U storefront -d storefront -tAc "$1"
}

# api METHOD PATH TOKEN BODY -> prints body; fails on non-2xx unless ACCEPT_CODES
api() {
  local method="$1" path="$2" token="${3:-}" body="${4:-}" accept="${5:-200 201 202 204 400 401 403 404 409}"
  local args=(-sS -X "$method" "$BASE_URL$path" -H 'Content-Type: application/json')
  [[ -n "$token" ]] && args+=(-H "Authorization: Bearer $token")
  [[ -n "$body" ]] && args+=(-d "$body")
  local out code
  out="$(curl "${args[@]}" -w $'\n%{http_code}')"
  code="${out##*$'\n'}"
  body="${out%$'\n'*}"
  if ! grep -qw "$code" <<<"$accept"; then
    log "HTTP $method $path -> $code: $body"
    return 1
  fi
  printf '%s' "$body"
}

json_field() { jq -r "$1" <<<"$2"; }

login() {
  local email="$1"
  local body
  body="$(api POST /api/v1/auth/login '' "{\"email\":\"$email\",\"password\":\"$PASSWORD\"}" '200')"
  json_field '.access_token' "$body"
}

ensure_user() {
  local email="$1" name="$2"
  local body
  body="$(api POST /api/v1/auth/register '' \
    "{\"email\":\"$email\",\"password\":\"$PASSWORD\",\"name\":\"$name\"}" '201 409')"
  login "$email"
}

create_address() {
  local token="$1" suffix="$2"
  local phone="+2547$(printf '%08d' $((70000000 + 10#$suffix)))"
  local body
  body="$(api POST /api/v1/me/addresses "$token" \
    "{\"recipient\":\"Load $suffix\",\"phone\":\"$phone\",\"line1\":\"1 Test Street\",\"town\":\"Nairobi\",\"county\":\"Nairobi\"}" '201')"
  json_field '.id' "$body"
}

add_and_checkout() {
  local token="$1" address="$2" product="$3" key="$4"
  api POST /api/v1/cart/items "$token" \
    "{\"product_id\":\"$product\",\"quantity\":1}" '204' >/dev/null
  local cart total code
  cart="$(api GET /api/v1/cart "$token" '' '200')"
  total=$(( $(json_field '.total_minor' "$cart") + 50000 ))
  code="$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$BASE_URL/api/v1/checkout" \
    -H 'Content-Type: application/json' \
    -H "Authorization: Bearer $token" \
    -H "Idempotency-Key: $key" \
    -d "{\"address_id\":\"$address\",\"expected_total_minor\":$total}")"
  if [[ "$code" != "201" ]]; then
    log "bootstrap checkout -> $code"
    return 1
  fi
}

mkdir -p "$LOCAL_DIR"

log "waiting for the API"
for _ in $(seq 1 60); do
  if curl -fsS -o /dev/null "$BASE_URL/api/v1/products?limit=1"; then break; fi
  sleep 1
done

# Pick one product for the mixed profile and one for the flash sale, then give
# the mixed product enough stock for a 60-second run at 50 checkouts/second.
read -r PRODUCT_ID PRODUCT_SKU < <(psql_query \
  "SELECT p.id, p.sku FROM products p JOIN inventory i ON i.product_id = p.id
   WHERE p.deleted_at IS NULL AND p.is_active AND i.available > 0
   ORDER BY p.sku LIMIT 1;" | tr '|' ' ')
read -r FLASH_PRODUCT_ID FLASH_SKU < <(psql_query \
  "SELECT p.id, p.sku FROM products p JOIN inventory i ON i.product_id = p.id
   WHERE p.deleted_at IS NULL AND p.is_active AND p.id <> '$PRODUCT_ID'
   ORDER BY p.sku LIMIT 1;" | tr '|' ' ')

if [[ -z "${PRODUCT_ID:-}" || -z "${FLASH_PRODUCT_ID:-}" ]]; then
  log "need at least two seeded products"
  exit 1
fi

psql_query "UPDATE inventory SET available = 1000000 WHERE product_id = '$PRODUCT_ID';" >/dev/null
psql_query "UPDATE inventory SET available = 20 WHERE product_id = '$FLASH_PRODUCT_ID';" >/dev/null

CUSTOMER_TOKEN="$(ensure_user "$CUSTOMER_EMAIL" 'Load Customer')"
CUSTOMER_ID="$(psql_query "SELECT id FROM users WHERE email = '$CUSTOMER_EMAIL';")"
CUSTOMER_ADDRESS="$(create_address "$CUSTOMER_TOKEN" 1)"

# Create a small pool of independent users so the flash sale has real
# concurrent carts rather than one contended cart.
USERS_TMP="$LOCAL_DIR/users.tmp.jsonl"
: > "$USERS_TMP"
for i in $(seq 0 $((USER_COUNT - 1))); do
  email="load-$i@example.test"
  token="$(ensure_user "$email" "Load $i")"
  address="$(create_address "$token" "$(printf '%03d' $((i + 2)))")"
  jq -nc --arg token "$token" --arg address "$address" \
    '{token:$token, address_id:$address}' >> "$USERS_TMP"
done
jq -s '.' "$USERS_TMP" > "$LOCAL_DIR/users.json"
rm -f "$USERS_TMP"

ADMIN_TOKEN="$(ensure_user "$ADMIN_EMAIL" 'Load Admin')"
psql_query "UPDATE users SET role = 'admin' WHERE email = '$ADMIN_EMAIL';" >/dev/null
ADMIN_TOKEN="$(login "$ADMIN_EMAIL")"

# One known-good order and payment for the webhook and replay proofs.
BOOTSTRAP_KEY="bootstrap-order-$(date +%s%N)"
add_and_checkout "$CUSTOMER_TOKEN" "$CUSTOMER_ADDRESS" "$PRODUCT_ID" "$BOOTSTRAP_KEY"
ORDER_ID="$(psql_query "SELECT id FROM orders WHERE user_id = '$CUSTOMER_ID' ORDER BY created_at DESC LIMIT 1;")"
ORDER_TOTAL="$(psql_query "SELECT total_minor FROM orders WHERE id = '$ORDER_ID';")"
PAYMENT_RESP="$(curl -sS -X POST "$BASE_URL/api/v1/orders/$ORDER_ID/payments" \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $CUSTOMER_TOKEN" \
  -H "Idempotency-Key: bootstrap-pay-$(date +%s%N)" \
  -d '{"method":"card"}' -w $'\n%{http_code}')"
PAYMENT_CODE="${PAYMENT_RESP##*$'\n'}"
PAYMENT_JSON="${PAYMENT_RESP%$'\n'*}"
if [[ "$PAYMENT_CODE" != "202" ]]; then
  log "bootstrap payment -> $PAYMENT_CODE: $PAYMENT_JSON"
  exit 1
fi
PAYMENT_REF="$(json_field '.provider_reference' "$PAYMENT_JSON")"
if [[ -z "$PAYMENT_REF" || "$PAYMENT_REF" == "null" ]]; then
  log "could not initiate the bootstrap payment"
  exit 1
fi

cat > "$LOCAL_DIR/load.env" <<EOF
export BASE_URL=$BASE_URL
export ACCESS_TOKEN=$CUSTOMER_TOKEN
export ADMIN_TOKEN=$ADMIN_TOKEN
export CUSTOMER_ID=$CUSTOMER_ID
export ADDRESS_ID=$CUSTOMER_ADDRESS
export PRODUCT_ID=$PRODUCT_ID
export PRODUCT_SKU=$PRODUCT_SKU
export ORDER_ID=$ORDER_ID
export PAYMENT_REF=$PAYMENT_REF
export PAYMENT_AMOUNT_MINOR=$ORDER_TOTAL
export FLASH_PRODUCT_ID=$FLASH_PRODUCT_ID
export FLASH_SKU=$FLASH_SKU
export LOAD_USERS_FILE=$LOCAL_DIR/users.json
EOF
chmod 600 "$LOCAL_DIR/load.env"

log "fixtures ready: product=$PRODUCT_SKU flash=$FLASH_SKU users=$USER_COUNT order=$ORDER_ID"
