# Security review — 2026-12

Scope: the storefront API, workers, adapters, migrations and the local compose
profile. The review is deliberately code and configuration focused; cloud IAM,
Kubernetes admission, network policy and secret rotation are EXTERNAL.

## Toolchain

| Check | Version | Result |
| --- | --- | --- |
| gosec | v2.30.0 | 0 findings |
| govulncheck | v1.1.4 | no reachable vulnerabilities (CI `test` job) |
| Trivy fs (vuln, HIGH/CRITICAL, fixed) | v0.77.0 | 0 findings |
| gitleaks (tree + config) | v8.30.1 | 0 leaks |
| Authz matrix | `TestRouter_AuthzMatrix`, `TestAuthzMatrix_DocIsCurrent` | PASS |

`make sec` runs the same set. `TRIVY` and `GITLEAKS` can be overridden when the
binaries are not on `PATH`.

## Findings and fixes

### 1. Connection pool starvation (fixed)

`pgxpool.New` used the library default of `max(4, GOMAXPROCS)`. Under mixed
load, a few slow checkout or webhook transactions held all four connections and
catalog reads queued behind them. The 15-minute soak recorded an average
acquire wait near one second and a p99 near five seconds.

Fix: `DB_MAX_CONNS` / `DB_MIN_CONNS`, applied by
`internal/adapter/postgres.NewPool` with bounded lifetimes. Regression test:
`TestNewPool_AppliesConfiguredBounds`, `TestNewPool_RejectsInvalidBounds`.
Commit `4506523`.

### 2. Mock provider reported unpaid references as succeeded (fixed)

`mock.Status` returned `SUCCEEDED` for any reference it did not recognise. The
reaper therefore orphaned every expired unpaid order and wrote a
`PaymentOrphaned` event, inflating the local soak with work a real provider
would never confirm.

Fix: unconfirmed references return `PENDING`; an explicit `success` reference
keeps the existing fixture behaviour. Regression test:
`TestMockProvider_SimulateOutcomes/unconfirmed_reference_stays_pending`.
Commit `526cf0e`.

## Reviewed areas

- **Authn/session:** Ed25519 access tokens, short TTLs, refresh-token rotation
  and family revocation; `OriginCheck` on refresh/logout.
- **Authz:** every protected route rejects anonymous callers and customer tokens
  cannot reach admin routes. The matrix is generated from the chi route table
  and checked by a test.
- **Input handling:** JSON decoding is bounded by body limits; IDs are parsed
  through `domain.ParseID`; errors are RFC 7807 problems.
- **SSRF:** provider calls use fixed adapter base URLs; no user-controlled URL
  is fetched.
- **Webhook verification:** Paystack HMAC, Daraja callback token and mock
  signature modes are classified; invalid signatures are recorded and rejected.
- **Idempotency:** checkout, payment initiation, refunds and anonymise use the
  idempotency middleware. A replay with a different payload is rejected.
- **PII/logging:** structured logs avoid secrets and raw provider payloads;
  webhook bodies are stored for audit with signature validity.
- **Dependencies/image:** Trivy fs and the CI image scan report no fixed
  HIGH/CRITICAL. SBOM and cosign signing remain in the build job.

## Residual risk (EXTERNAL)

- Cloud SQL HA, PITR, private networking and IAM.
- Kubernetes admission, NetworkPolicy, secret rotation and rolling deploys.
- Paystack/Daraja sandbox recovery and the production provider outage path.
- BigQuery/dbt data-platform controls.

These require cloud credentials and are not claimed as verified here.
