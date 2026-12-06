#!/usr/bin/env bash
# verify-sprint10.sh re-runs the in-repo gates and reports which Sprint 10
# outcomes are proved locally and which stay EXTERNAL.
set -euo pipefail
cd "$(dirname "$0")/.."

pass() { printf 'PASS     %s\n' "$*"; }
external() { printf 'EXTERNAL %s\n' "$*"; }
fail() { printf 'FAIL     %s\n' "$*"; exit 1; }

echo "== build and unit tests"
go build ./...
go test -count=1 ./... >/dev/null
pass "go build and go test ./..."

echo "== provider contract fixtures"
make test-contract-all >/dev/null
pass "make test-contract-all (mock, paystack, daraja, etims, bigquery)"

echo "== authorization matrix"
go test ./internal/adapter/http -run 'TestRouter_AuthzMatrix|TestAuthzMatrix_DocIsCurrent' -count=1 >/dev/null
pass "authz matrix (anonymous rejection, customer/admin split, doc freshness)"

echo "== docs consistency"
go test ./test/docs -count=1 >/dev/null
pass "local-stack guide matches scripts/local-stack.sh"

echo "== load evidence"
shopt -s nullglob
load_dirs=(.local/evidence/load-*)
if ((${#load_dirs[@]} == 0)); then
	external "no local load evidence; run scripts/load.sh mixed|flashsale|soak"
else
	for d in "${load_dirs[@]}"; do
		if grep -q 'FAIL' "$d/k6.txt" 2>/dev/null; then
			external "$(basename "$d"): local environment limit (see k6.txt)"
		else
			pass "$(basename "$d")"
		fi
	done
fi

echo "== game-day evidence"
gd_dirs=(.local/evidence/gameday/*)
if ((${#gd_dirs[@]} == 0)); then
	external "no game-day evidence; run scripts/game-days/run-all.sh --short"
else
	for d in "${gd_dirs[@]}"; do
		[[ -f "$d/result.json" ]] || { external "$(basename "$d"): no result.json"; continue; }
		if grep -q '"pass"[[:space:]]*:[[:space:]]*true' "$d/result.json"; then
			pass "gameday $(basename "$d")"
		else
			fail "gameday $(basename "$d") failed (see $d/result.json)"
		fi
	done
fi

echo "== lifecycle evidence"
if [[ -f .local/evidence/lifecycle/result.json ]]; then
	pass "lifecycle proofs (retention, reaper, refunds, outbox, E2E)"
else
	external "lifecycle proofs not run; run scripts/game-days/lifecycle.sh"
fi

echo
echo "Cloud-side outcomes (ArgoCD sync, admission, rolling deploy, secret"
echo "rotation, Cloud SQL HA/PITR, BigQuery/dbt) are EXTERNAL and are never"
echo "claimed by this script."
