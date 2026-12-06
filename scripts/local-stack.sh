#!/usr/bin/env bash
# Local stack lifecycle for the load and game-day campaigns.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

LOCAL_DIR="$ROOT/.local"
ENV_FILE="$LOCAL_DIR/stack.env"
COMPOSE=(docker compose --env-file "$ENV_FILE" --profile local)
API="http://localhost:8080"
INTERNAL="http://localhost:9090"
WORKER_PORTS=(9091 9092 9093 9094 9095 9096 9097 9098)

log() { printf '[local-stack] %s\n' "$*" >&2; }

require_env() {
  if [[ ! -f "$ENV_FILE" ]]; then
    log "missing $ENV_FILE; run '$0 up' first"
    exit 1
  fi
}

generate_key() {
  mkdir -p "$LOCAL_DIR"
  if [[ ! -f "$LOCAL_DIR/jwt.env" ]]; then
    log "generating a fixed dev signing key"
    go run ./cmd/genkey -f "$LOCAL_DIR/jwt.env" >/dev/null
  fi
  # cmd/genkey writes a shell export; compose wants a plain KEY=value file.
  grep '^export JWT_PRIVATE_KEY_B64=' "$LOCAL_DIR/jwt.env" \
    | sed 's/^export //' > "$ENV_FILE"
  chmod 600 "$ENV_FILE"
}

wait_http() {
  local url="$1" tries="${2:-120}"
  for _ in $(seq 1 "$tries"); do
    if curl -fsS -o /dev/null --max-time 2 "$url"; then
      return 0
    fi
    sleep 1
  done
  log "timed out waiting for $url"
  return 1
}

psql_query() {
  "${COMPOSE[@]}" exec -T postgres \
    psql -U storefront -d storefront -tAc "$1"
}

seed_if_empty() {
  local count
  count="$(psql_query 'SELECT count(*) FROM products;')"
  if [[ "$count" == "0" ]]; then
    log "seeding the catalog"
    DATABASE_URL="postgres://storefront:storefront@localhost:5432/storefront?sslmode=disable" \
      go run ./cmd/seed -file testdata/catalog.csv
  else
    log "catalog already has $count products; skipping seed"
  fi
}

cmd_up() {
  generate_key
  log "building storefront-backend:local"
  docker build -q -t storefront-backend:local .
  log "starting the local profile"
  "${COMPOSE[@]}" up -d
  wait_http "$INTERNAL/healthz"
  seed_if_empty
  cmd_demo
  "$ROOT/scripts/bootstrap-fixtures.sh"
  cmd_smoke
}

cmd_down() {
  require_env
  "${COMPOSE[@]}" down --remove-orphans
}

cmd_reset() {
  require_env
  "${COMPOSE[@]}" down -v --remove-orphans
  rm -f "$LOCAL_DIR/load.env" "$LOCAL_DIR/users.json" "$LOCAL_DIR/frontend.env"
  log "volumes and fixtures removed"
}

cmd_seed() {
  require_env
  seed_if_empty
}

cmd_demo() {
  require_env
  DATABASE_URL="postgres://storefront:storefront@localhost:5432/storefront?sslmode=disable" \
    go run ./cmd/seed -demo-only
  local demo_id pending paid
  demo_id="$(psql_query "SELECT id FROM users WHERE email = 'demo@example.test';")"
  pending="$(psql_query "SELECT id FROM orders WHERE user_id = '$demo_id' AND status = 'PENDING_PAYMENT' ORDER BY created_at DESC LIMIT 1;")"
  paid="$(psql_query "SELECT id FROM orders WHERE user_id = '$demo_id' AND status = 'PAID' ORDER BY created_at DESC LIMIT 1;")"
  cat > "$LOCAL_DIR/frontend.env" <<EOF
export API_BASE_URL=http://localhost:8080
export DEMO_EMAIL=demo@example.test
export DEMO_PASSWORD='Demo-Password-123!'
export DEMO_USER_ID=$demo_id
export DEMO_PENDING_ORDER_ID=$pending
export DEMO_PAID_ORDER_ID=$paid
EOF
  chmod 600 "$LOCAL_DIR/frontend.env"
  log "frontend demo fixture ready; source $LOCAL_DIR/frontend.env"
}

cmd_bootstrap() {
  require_env
  "$ROOT/scripts/bootstrap-fixtures.sh"
}

cmd_smoke() {
  require_env
  local failed=0
  for path in /healthz /readyz; do
    if curl -fsS -o /dev/null "$INTERNAL$path"; then
      log "api $path ok"
    else
      log "api $path FAILED"
      failed=1
    fi
  done
  if curl -fsS "$INTERNAL/metrics" | grep -q 'http_requests_total'; then
    log "api metrics ok"
  else
    log "api metrics FAILED"
    failed=1
  fi
  if curl -fsS "$API/api/v1/products?limit=5" | jq -e '.products | length > 0' >/dev/null; then
    log "catalog ok"
  else
    log "catalog FAILED"
    failed=1
  fi
  for port in "${WORKER_PORTS[@]}"; do
    if curl -fsS -o /dev/null "http://localhost:$port/healthz"; then
      log "worker :$port ok"
    else
      log "worker :$port FAILED"
      failed=1
    fi
  done
  if [[ "$failed" -ne 0 ]]; then
    log "smoke FAILED"
    return 1
  fi
  log "smoke passed"
}

cmd_status() {
  require_env
  "${COMPOSE[@]}" ps
}

cmd_logs() {
  require_env
  "${COMPOSE[@]}" logs -f --tail=100
}

cmd_cleanup() {
  require_env
  "${COMPOSE[@]}" run --rm --no-deps worker-relay /worker cleanup
}

cmd_replay() {
  require_env
  local from="${1:-}" to="${2:-}"
  if [[ -z "$from" || -z "$to" ]]; then
    log "usage: $0 replay <from-rfc3339> <to-rfc3339>"
    exit 1
  fi
  "${COMPOSE[@]}" run --rm --no-deps worker-relay /worker replay --from="$from" --to="$to"
}

case "${1:-}" in
  up) cmd_up ;;
  down) cmd_down ;;
  reset) cmd_reset ;;
  seed) cmd_seed ;;
  demo) cmd_demo ;;
  bootstrap) cmd_bootstrap ;;
  smoke) cmd_smoke ;;
  status) cmd_status ;;
  logs) cmd_logs ;;
  cleanup) cmd_cleanup ;;
  replay) shift; cmd_replay "$@" ;;
  *)
    cat >&2 <<'EOF'
usage: scripts/local-stack.sh <command>

  up         build, start the local profile, seed, bootstrap and smoke
  down       stop the stack, keep volumes
  reset      stop the stack and delete volumes and fixtures
  seed       seed the catalog if it is empty
  demo       seed the frontend demo user, cart, pending and paid order
  bootstrap  create the load users, addresses, order and admin
  smoke      check the API, metrics, catalog and every worker
  status     show compose status
  logs       follow logs
  cleanup    run the retention cleanup role once
  replay     replay outbox events: replay <from-rfc3339> <to-rfc3339>
EOF
    exit 1
    ;;
esac
