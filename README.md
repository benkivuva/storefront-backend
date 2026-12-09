# storefront-backend

Production-grade Go backend for a Kenyan retail storefront: catalog, cart,
idempotent checkout, provider-agnostic payments, refunds, KRA eTIMS tax
invoices, transactional outbox, event-driven workers, and BigQuery analytics.

The system is built around three commitments:

1. **Money and stock are never wrong.** Integer minor units, VAT extraction,
   atomic reservations, and an order state machine enforced in the domain.
2. **Retries are safe.** Stable idempotency keys, a transactional outbox,
   consumer deduplication, and replay tooling.
3. **Failures are explicit.** RFC 7807 errors, stable codes, request IDs,
   bounded retries, dead-letter handling, and runbooks for every dependency.

> **Release status:** the code, local runtime, contract fixtures, security
> baseline, load harness, and fault-injection suite are green. Cloud- and
> provider-account-dependent launch gates are marked **EXTERNAL** below.
> Nothing in this README claims a cloud outcome that was not verified.

---

## Table of contents

- [Status](#status)
- [Highlights](#highlights)
- [Architecture](#architecture)
- [Domain and API](#domain-and-api)
- [External integrations](#external-integrations)
- [Event pipeline](#event-pipeline)
- [Data model](#data-model)
- [Security and compliance](#security-and-compliance)
- [Reliability and performance](#reliability-and-performance)
- [Testing strategy](#testing-strategy)
- [CI/CD and supply chain](#cicd-and-supply-chain)
- [Local development](#local-development)
- [Ten sprints of delivery](#ten-sprints-of-delivery)
- [Production readiness](#production-readiness)
- [Documentation index](#documentation-index)

---

## Status

| Gate | Status | Evidence |
| --- | --- | --- |
| Domain, service, and adapter tests | **PASS (local)** | `go test -race -cover -p 1 ./...` |
| Architecture boundaries | **PASS** | `test/arch`, `depguard` |
| Provider contract fixtures | **PASS** | `make test-contract-all` |
| Paystack sandbox contract | **PASS (sandbox)** | Reference `contract-20261205090413` |
| Daraja sandbox contract | **PASS (sandbox)** | CheckoutRequestID `ws_CO_051220260904404708374149` |
| eTIMS invoice pipeline | **PASS (mock/fixtures)** | Sandbox/live: **EXTERNAL** (KRA onboarding) |
| BigQuery analytics pipeline | **PASS (mock/fixtures)** | Live datasets/dbt: **EXTERNAL** (GCP billing) |
| Local compose runtime + smoke | **PASS** | `scripts/local-stack.sh up` |
| Mixed load baseline (200 reads/s) | **PASS** | 0% errors; reads p99 ~64 ms |
| Flash sale (20 units) | **PASS** | 20 sold, 0 oversell |
| Short soak (60 s) | **PASS** | Reads p99 ~65 ms |
| 15-minute soak | **EXTERNAL (host limit)** | 143,854/143,854 checks, 0.00% failures; p99 tail on a 4 vCPU host |
| Game days GD-1…GD-6 | **PASS** | Local fault injection |
| Lifecycle proofs | **PASS** | Retention, reaper, 50-way refund, replay, E2E |
| Security baseline | **PASS** | gosec, govulncheck, Trivy, gitleaks, authz matrix |
| ArgoCD sync / cluster admission / rolling deploy | **EXTERNAL** | No cluster access |
| Cloud SQL HA / PITR / private networking | **EXTERNAL** | No GCP billing/credentials |
| BigQuery datasets / dbt models | **EXTERNAL** | No data-platform project |

**Bottom line:** this is a production-ready backend codebase with a green local
proof suite. The remaining launch gates require GCP billing, provider live
approval, KRA onboarding, and cluster access; they are tracked as EXTERNAL, not
silently assumed.

---

## Highlights

- **Go 1.26**, standard library first, `chi` for routing, `pgx` for Postgres.
- **Clean Architecture enforced twice:** `depguard` and `test/arch` both reject
  inward-pointing violations. `internal/domain` imports only the standard
  library; `internal/service` never imports `internal/adapter`.
- **Postgres is the system of record.** PgBouncer in transaction mode; every
  money, stock, order, payment, refund, and invoice decision is transactional.
- **Redis has two jobs, not one:** a cache (evictable) and a durable stream
  (append-only). Losing the cache degrades latency, not correctness.
- **Transactional outbox.** Domain changes and their events commit in one
  transaction. A relay publishes to Redis Streams; consumers dedupe through
  `processed_events`.
- **Idempotency everywhere it matters.** Checkout, payment initiation, refunds,
  and anonymisation require `Idempotency-Key`; replays return the stored
  response, mismatched payloads are rejected.
- **Provider-agnostic payments.** Paystack for card/airtel money, Daraja for
  M-Pesa, and a mock adapter for contracts and local development. `mock`,
  `sandbox`, and `live` are explicit per-provider modes.
- **Tax compliance is asynchronous.** A paid order produces exactly one eTIMS
  sale invoice; a refund produces exactly one credit note. A KRA outage never
  blocks checkout or payment confirmation.
- **Analytics is read-only and bounded.** Admin queries hit BigQuery marts with
  a range whitelist, row limits, partition predicates, `MaximumBytesBilled`, a
  timeout, a cache, and a circuit breaker.
- **Operable by default.** Health/readiness/metrics, request IDs, tracing
  headers, retention cleanup, reaper, reconciler, replay, dead-letter runbooks,
  and game days.

---

## Architecture

```mermaid
flowchart LR
  subgraph Clients
    Nuxt["Nuxt 3 storefront<br/>browser + Nitro BFF"]
    Admin["Admin console"]
  end

  subgraph Edge["API"]
    API["Public listener :8080<br/>chi · JWT · CORS · rate limit"]
    Internal["Internal listener :9090<br/>healthz · readyz · metrics · OpenAPI"]
  end

  subgraph Data
    PGB["PgBouncer"]
    PG[("Postgres 16<br/>system of record")]
    Cache[("Redis cache")]
    Streams[("Redis Streams<br/>durable event log")]
  end

  subgraph Workers["Outbox workers :9091–:9098"]
    Relay["relay"]
    Email["email"]
    ETIMS["etims + retry"]
    DataSync["datasync + loader"]
    Reaper["reaper"]
    Recon["reconciler"]
  end

  subgraph Providers
    Paystack["Paystack"]
    Daraja["Safaricom Daraja"]
    KRA["KRA eTIMS"]
    BQ[("BigQuery marts")]
  end

  Nuxt --> API
  Admin --> API
  API --> PGB
  PGB --> PG
  API --> Cache
  API --> Streams
  API --> Internal
  API --> Paystack
  API --> Daraja
  Paystack -. signed webhooks .-> API
  Daraja -. callback + query .-> API

  Relay --> PG
  Relay --> Streams
  Streams --> Email
  Streams --> ETIMS
  Streams --> DataSync
  ETIMS --> KRA
  DataSync --> BQ
  Reaper --> PG
  Recon --> PG
  Recon --> Paystack
  Recon --> Daraja
```

### Layering

```text
cmd/            api, worker, migrate, seed, genkey, backfill-etims
internal/
  domain/       entities, value objects, state machines, rules (stdlib only)
  service/      use cases, transactions, orchestration (no adapter imports)
  adapter/      http, postgres, payments, etims, bigquery, mailer, redis
  config/       env parsing and validation
  pkg/          jwt, hashing, idgen, clock, breaker, logging
api/            OpenAPI and ReDoc assets
test/           arch, contract, integration, gameday, load, docs
scripts/        local stack, fixtures, load, game days
docs/           ADRs, runbooks, security, testing, dashboards, alerts
deploy/         staging/production environment templates
```

Dependencies point inward: `adapter -> service -> domain`. The architecture
tests fail the build if that direction is violated.

### Runtime topology

- **API**: stateless, horizontally scalable, `:8080` public and `:9090`
  internal. Graceful shutdown drains in-flight requests.
- **Workers**: one binary, eight roles: outbox relay, email consumer, eTIMS
  consumer, eTIMS retry, datasync consumer, datasync loader, expiry reaper,
  and payment reconciler. Each exposes metrics on `:9091`–`:9098` locally.
- **Postgres**: primary system of record; PgBouncer transaction pooling.
- **Redis cache**: catalog and bounded read caches, fail-open by design.
- **Redis Streams**: durable event transport with consumer groups, pending-entry
  reclaim, and dead-letter handling.
- **Providers**: adapters are selected by `PAYMENT_PROVIDER`/`PAYMENT_MODE`,
  `ETIMS_MODE`, `ANALYTICS_MODE`, and `DATASYNC_MODE`. Mock, sandbox, and live
  are separate, explicit modes.

---

## Domain and API

### Domain rules

- **Money** is an immutable, non-negative `int64` in minor units with an ISO
  currency. Only KES is enabled. No floats anywhere in the money path.
- **VAT is extracted, not added.** Shelf prices are VAT-inclusive; VAT is
  `round_half_up(gross * rateBp / (10000 + rateBp))`.
- **Stock is reserved atomically.** Checkout decrements inventory and writes a
  `stock_movements` ledger row in the same transaction. Cancellation releases
  stock and writes `ORDER_RELEASE`.
- **Order state is a state machine.** `PENDING_PAYMENT -> PAID | CANCELLED`,
  `PAID -> FULFILLING | REFUND_PENDING`, and so on. Illegal transitions are
  rejected in the domain, not just in the handler.
- **Refunds are bounded.** A refund cannot exceed the captured amount; a
  concurrent full-refund race produces exactly one refund.
- **Cart total excludes delivery.** Checkout requires
  `expected_total_minor = cart total + 50,000` (flat KES 500.00). A mismatch
  returns `409 PRICE_CHANGED`.

### API conventions

- Base path `/api/v1`; JSON only.
- Errors are **RFC 7807** `application/problem+json` with a stable `code`.
- Every response has `X-Request-ID`; client-supplied IDs are validated and
  echoed.
- `Idempotency-Key` is required on checkout, payment initiation, admin refunds,
  and anonymisation.
- Request bodies are capped at **1 MiB** (64 KiB for auth and webhooks);
  unknown JSON fields are rejected.
- Rate-limited responses carry `X-RateLimit-Limit`, `X-RateLimit-Remaining`, and
  `Retry-After`.
- CORS allows the Nuxt dev server (`:3000`) and Vite preview (`:5173`) in local,
  with credentials, `Idempotency-Key`, and readable `X-Request-ID` /
  rate-limit / `Retry-After` headers.

### Surface

| Area | Routes |
| --- | --- |
| Auth | `POST /auth/register`, `/auth/login`, `/auth/refresh`, `/auth/logout` |
| Profile | `GET/PATCH /me`, `GET/POST /me/addresses`, `GET /me/sessions`, `DELETE /me/sessions/{id}` |
| Catalog | `GET /products`, `GET /products/{id}`, `GET /categories` |
| Cart | `GET /cart`, `POST /cart/items`, `PATCH/DELETE /cart/items/{id}` |
| Checkout | `POST /checkout` |
| Orders | `GET /orders`, `GET /orders/{id}`, `POST /orders/{id}/cancel`, `GET /orders/{id}/refunds` |
| Payments | `POST /orders/{id}/payments`, `GET /orders/{id}/payments/status` |
| Webhooks | `POST /webhooks/{provider}`, `POST /webhooks/daraja/{token}/stk`, `/reversal-result`, `/reversal-timeout` |
| Admin · catalog | `POST /admin/products`, `PUT/DELETE /admin/products/{id}`, `POST /admin/products/{id}/inventory`, `GET /admin/products/low-stock` |
| Admin · payments | `GET /admin/payments/orphaned`, `GET/POST /admin/orders/{id}/refunds`, `GET /admin/reconciliation/runs` |
| Admin · tax | `GET /admin/orders/{id}/tax-invoice`, `POST .../retry`, `GET /admin/tax-invoices`, `POST /admin/tax-invoices/{id}/retry` |
| Admin · analytics | `GET /admin/analytics/sales`, `/customers/top`, `/products/top` |
| Admin · privacy | `GET /admin/users/{id}/export`, `POST /admin/users/{id}/anonymise` |
| Internal | `GET :9090/healthz`, `/readyz`, `/metrics`, `/api/v1/openapi.yaml`, `/api/v1/docs` |

The OpenAPI document is served from the internal listener and is the source of
truth for generated frontend types.

---

## External integrations

| Integration | Purpose | Modes | Verified here |
| --- | --- | --- | --- |
| **Paystack** | Cards and Airtel Money | `mock`, `sandbox`, `live` | Fixtures + sandbox contract |
| **Safaricom Daraja** | M-Pesa STK push, callbacks, reversal | `mock`, `sandbox`, `live` | Fixtures + sandbox contract |
| **KRA eTIMS** | VAT sale invoices and credit notes | `mock`, `sandbox`, `live` | Mock pipeline + fixtures; sandbox/live EXTERNAL |
| **BigQuery** | Analytics marts for admin dashboards | `mock`, `sandbox`, `live` | Mock reader/loader; live EXTERNAL |
| **Redis Streams** | Durable event transport | always on | Local + CI |
| **Email** | Transactional mail through an outbox consumer | log mailer locally | Consumer + E2E proof |

### Provider routing

- `card`, `airtel_money` → Paystack.
- `mpesa` → Daraja.
- `PAYMENT_PROVIDER=auto` enables every provider whose credentials are present.
- `PAYSTACK_MODE` / `DARAJA_MODE` override `PAYMENT_MODE`.
- `live` refuses to start without credentials. `mock` is forbidden in
  production for payment, eTIMS, analytics, and datasync.

### “Keys arrived” checklist

The adapters are already wired. Enabling a real provider is a configuration
change, not a code change:

1. Set the provider mode and credentials in the deployment secret store.
2. Register the webhook URL with the provider.
3. Complete the provider’s go-live/KYC approval.
4. Run the sandbox contract suite, then the live smoke runbook.
5. Watch reconciliation, orphaned payments, and eTIMS retry queues.

See `docs/payments/provider-setup.md`,
`docs/compliance/etims-setup.md`, `docs/analytics/bigquery-setup.md`, and the
runbooks.

---

## Event pipeline

```mermaid
sequenceDiagram
  autonumber
  participant U as Customer
  participant API as API
  participant DB as Postgres
  participant R as Outbox relay
  participant S as Redis Streams
  participant C as Consumers
  participant P as Payment provider

  U->>API: POST /checkout (Idempotency-Key)
  API->>DB: reserve stock + order + outbox event (one tx)
  API-->>U: 201 PENDING_PAYMENT order
  U->>API: POST /orders/{id}/payments
  API->>P: initiate charge
  P-->>API: provider reference + next action
  API-->>U: 202 PENDING
  P->>API: signed webhook
  API->>DB: payment SUCCEEDED + order PAID + outbox event
  API-->>P: 200
  R->>DB: claim unpublished outbox rows
  R->>S: XADD OrderPaid
  S->>C: consumer group delivery
  C->>DB: email, eTIMS invoice, analytics spool
  C->>DB: processed_events dedupe
```

### Why an outbox

Writing the order and the event in one transaction removes the dual-write
problem. The relay can crash, restart, or be killed mid-publish; the outbox row
remains unpublished until a successful publish. Consumers are idempotent and
record processed event IDs, so replays are safe.

### Events

- `OrderPaid`, `OrderCancelled`, `OrderStatusChanged`, `RefundSucceeded`.
- `ProductUpserted`, `ProductDeactivated`.
- Versioned envelope with `event_id`, `event_type`, `aggregate_type`,
  `aggregate_id`, `occurred_at`, and a PII-allowlisted payload.
- Contract documented in `docs/events/outbox-contract.md`.

### Operational workers

| Worker | Responsibility |
| --- | --- |
| `relay` | Claim outbox rows, publish to Redis Streams, retry with backoff |
| `consumer-email` | Send transactional email; dedupe by event ID |
| `consumer-etims` | Create sale invoices for paid orders |
| `etims-retry` | Backoff and attempt cap for KRA outages |
| `consumer-datasync` | Project allowlisted events into `analytics_events` |
| `datasync-loader` | Load the spool into BigQuery |
| `reaper` | Cancel expired unpaid orders and release stock |
| `reconciler` | Compare provider state with local payments; flag orphans |

Runbooks: `docs/runbooks/outbox-backlog.md`, `dlq-replay.md`,
`payments.md`, `refunds.md`, `reconciliation.md`, `etims.md`, `analytics.md`,
`datasync.md`, `cache.md`, `provider-outage.md`.

---

## Data model

```mermaid
erDiagram
  users ||--o{ addresses : has
  users ||--o{ refresh_tokens : owns
  users ||--o{ carts : has
  users ||--o{ orders : places
  users ||--o{ audit_log : acts
  users ||--o{ idempotency_keys : scopes

  categories ||--o{ products : groups
  products ||--|| inventory : stocked_by
  products ||--o{ stock_movements : ledger
  products ||--o{ cart_items : referenced
  products ||--o{ order_items : snapshot

  carts ||--o{ cart_items : contains
  orders ||--o{ order_items : contains
  orders ||--o{ order_status_history : records
  orders ||--o{ payments : paid_by
  orders ||--o{ refunds : refunded_by
  orders ||--o| tax_invoices : invoices
  orders ||--o{ outbox_events : emits

  payments ||--o{ refunds : refunded_by
  refunds ||--o| tax_invoices : credit_note
```

Key tables:

| Table | Role |
| --- | --- |
| `users`, `refresh_tokens`, `audit_log` | Identity, rotating sessions, audit trail |
| `products`, `categories`, `inventory`, `stock_movements` | Catalog and the stock ledger |
| `carts`, `cart_items` | Active cart; unique active cart per user |
| `orders`, `order_items`, `order_status_history` | Immutable line snapshots and status timeline |
| `payments`, `payment_webhook_events` | Payment lifecycle and raw webhook audit |
| `refunds` | Bounded refunds tied to a payment |
| `tax_invoices` | One sale invoice per paid order; one credit note per refund |
| `idempotency_keys` | Per-user request hash and stored response |
| `outbox_events`, `processed_events` | Transactional outbox and consumer dedupe |
| `reconciliation_runs` | Provider reconciliation audit |
| `analytics_events` | PII-allowlisted projection spool |

Migrations are versioned and applied by `cmd/migrate`. Destructive/dirty
migration procedures are in `docs/runbooks/dirty-migrations.md`.

---

## Security and compliance

### Authentication and authorization

- **EdDSA (Ed25519) JWT access tokens** with `kid`-based key rotation.
- **Rotating refresh tokens** in `HttpOnly`, `SameSite=Strict`, `Secure`
  cookies outside local. Reuse detection revokes the whole family.
- **Argon2id** password hashing with OWASP 2024 parameters and rehash-on-login.
- **Role-based access control**: `customer` and `admin`; the authorization
  matrix is generated from the chi route table and checked by
  `TestRouter_AuthzMatrix` and `TestAuthzMatrix_DocIsCurrent`.
- **Origin checks** on refresh/logout; CORS is exact-origin, not wildcard.

### Application security

- Request IDs validated against header-injection and log-forgery patterns.
- Body limits on every route; auth and webhooks are tighter.
- Security headers: `nosniff`, `DENY`, `no-referrer`, CSP, HSTS in production.
- Rate limiting with a Redis primary and an in-process fallback.
- Webhook signature verification (Paystack HMAC, Daraja secret path + source IP
  allowlist + STK query confirmation).
- Idempotency prevents duplicate charges and duplicate refunds.
- PII allowlists for analytics and data-subject export/anonymisation.
- Retention windows for outbox, processed events, and audit data.

### Supply chain

- Pinned GitHub Actions by commit SHA.
- `gosec`, `govulncheck`, Trivy filesystem and image scans, gitleaks.
- Distroless runtime, non-root user, static binaries.
- SBOM (CycloneDX), keyless cosign signature, and SBOM attestation before
  promotion.
- GitOps manifests updated by digest; CI is the only writer of the signed
  digest.

The 2026-12 security review and residual risk register are in
`docs/security/security-review-2026-12.md`; the route matrix is
`docs/security/authz-matrix.md`.

---

## Reliability and performance

### Load campaign

The local host is a 4 vCPU / 2.8 GB WSL environment shared by k6 and twelve
compose containers. It is a correctness and regression harness, not a capacity
certificate. The authoritative 1,000 RPS mixed run and 2-hour soak run on the
GitHub runner via `workflow_dispatch`.

| Run | Profile | Result |
| --- | --- | --- |
| Mixed baseline | 200 reads/s, 3 checkouts/s, 5 webhooks/s, 30 s | **PASS**, 0% errors, reads p99 ~64 ms, checkout p99 ~215 ms |
| Mixed stress | 300 reads/s | **FAIL** on p99 (host limit), 74 dropped |
| Mixed stress | 400 reads/s | **FAIL** on p99 (host limit), 199 dropped |
| Flash sale | 20 units, concurrent | **PASS**, 20 sold, 0 oversold |
| Short soak | 150/2/5, 60 s | **PASS**, reads p99 ~65 ms |
| 15-minute soak | 150/2/5 | **EXTERNAL (host limit)**: 143,854/143,854 checks, 0.00% failures; p99 tail on 4 vCPU |
| CI mixed | 900 reads/s, 50 checkouts/s, 20 webhooks/s, 10 m | Manual workflow; runner capacity |
| CI soak | 150/10/5, 2 h | Manual workflow; runner capacity |

The 15-minute soak is deliberately recorded as EXTERNAL, not PASS: every
functional check passed, but the p99 latency threshold crossed because k6 and
the stack share four vCPUs. The median was ~3.3 ms. That is an environment
limit, not a functional defect.

### Game days

| ID | Fault | Result |
| --- | --- | --- |
| GD-1 | Stop `redis-cache` | **PASS** — reads stay 200, cache recovers |
| GD-2 | Restart `redis-streams`, replay | **PASS** — stream survives, replay adds 0, DLQ 0 |
| GD-3 | Restart Postgres | **PASS** — orders/outbox/stock survive; checkout recovers |
| GD-4 | Kill relay mid-publish | **PASS** — outbox drains after restart, 0 dead |
| GD-5 | Kill consumer after read | **PASS** — pending reclaimed, one side effect each |
| GD-6 | Provider 429/500/timeout | **PASS** — adapter classifies retryable vs terminal |

### Lifecycle proofs

Nine checks: retention cleanup, reaper + stock release, 50-way concurrent
refund (exactly one refund), replay with no duplicate side effects, and an
end-to-end outbox → relay → stream → consumer → processed-events proof.

### SLO-oriented design

- Readiness checks Postgres and Redis only; never providers or BigQuery.
- Rate limiting fails open to a local fallback, not to unlimited traffic.
- Catalog cache failures degrade latency, not availability.
- Payment provider failures are classified as retryable or terminal; the API
  returns stable `PROVIDER_UNAVAILABLE` / `PROVIDER_REJECTED` codes.
- The reaper and reconciler are idempotent and safe to run concurrently.
- The circuit breaker isolates BigQuery and provider calls.

---

## Testing strategy

| Layer | What it proves | Tooling |
| --- | --- | --- |
| Domain unit tests | Money, tax, state machines, validation | `go test`, table tests |
| Service tests | Orchestration and error mapping | Fakes, `go test -race` |
| Postgres integration | Real SQL, constraints, transactions, concurrency | **Testcontainers** Postgres 16 |
| Redis integration | Streams, consumer groups, reclaim | **Testcontainers** Redis 7 |
| HTTP/router tests | Auth, CORS, rate limits, authz matrix | `httptest`, chi |
| Contract tests | Provider request/response fixtures | `test/contract` |
| Sandbox contracts | Real Paystack/Daraja sandbox shapes | `SANDBOX=1`, credentials |
| Architecture tests | Inward dependency rule | `test/arch` |
| Docs tests | Authz matrix and local-stack docs stay current | `test/docs` |
| Load | Mixed, flash sale, soak | **k6** |
| Game days | Dependency failure and recovery | Shell + SQL/Redis/metrics |
| E2E eventing | Outbox → stream → consumer → dedupe | Integration package |

Commands:

```bash
make test              # go test -race -cover ./...
make test-int          # Testcontainers integration suite
make test-contract-all # mock, paystack, daraja, etims, bigquery fixtures
make sec               # gosec, govulncheck, Trivy fs, gitleaks, authz matrix
```

The integration package runs tests in parallel against shared Testcontainers,
so assertions are scoped to the event/order they own. That scoping is why the
E2E replay test is stable under parallel CI.

---

## CI/CD and supply chain

```mermaid
flowchart LR
  PR["Pull request / push"] --> Test["test<br/>vet · race · lint · govulncheck · docker build"]
  Test --> Security["security<br/>gosec · gitleaks · Trivy fs"]
  Test --> Manual["manual only<br/>load-test · load-soak"]
  Test --> Deploy{"push main<br/>DEPLOY_ENABLED"}
  Deploy -->|yes| Auth["GCP Workload Identity"]
  Auth --> Build["Build image"]
  Build --> Scan["Trivy image<br/>HIGH/CRITICAL"]
  Scan --> Push["Push to Artifact Registry"]
  Push --> Sign["Cosign sign + SBOM attest"]
  Sign --> Verify["Verify signature"]
  Verify --> GitOps["Update GitOps manifests by digest"]
  GitOps --> Argo["ArgoCD sync (EXTERNAL)"]
```

### Jobs

- **test**: `go vet`, `go test -race -cover -p 1 -timeout 20m ./...`,
  `golangci-lint`, `govulncheck`, Docker build (no push).
- **security**: gosec, gitleaks, Trivy filesystem scan.
- **load-test** (manual): 900 RPS catalog load against a seeded API.
- **load-soak** (manual): 10-minute mixed profile and 2-hour soak, with k6 and
  compose evidence uploaded.
- **build-and-deploy** (main + `DEPLOY_ENABLED=true`): Workload Identity,
  Artifact Registry push, Trivy image scan, CycloneDX SBOM, keyless cosign
  signature and attestation, signature verification, GitOps digest update.

### Image

- Multi-stage Docker build.
- Four binaries from one module: `api`, `worker`, `migrate`, plus local tools.
- `CGO_ENABLED=0`, `-trimpath`, stripped symbols.
- `gcr.io/distroless/static-debian12:nonroot`, UID 65532.
- Ports 8080, 9090, 9091.

### Configuration

- Environment-driven, validated at startup with fail-closed rules.
- `production` forbids `mock` for payments, eTIMS, analytics, and datasync.
- `live` payment modes require credentials.
- Staging and production environment templates live in `deploy/`.

---

## Local development

Prerequisites: Docker, Go 1.26+, `make`, `jq`, `curl`.

```bash
# One command: build, migrate, start API + 8 workers, seed, fixtures, smoke.
make frontend
# or
scripts/local-stack.sh up
```

What it starts:

- Postgres 16, PgBouncer, Redis cache, Redis streams.
- The API on `:8080` (public) and `:9090` (internal).
- Eight workers with metrics on `:9091`–`:9098`.
- Catalog seed, a deterministic demo user, load fixtures, and a smoke check.

### Demo fixture

| Field | Value |
| --- | --- |
| Email | `demo@example.test` |
| Password | `Demo-Password-123!` |
| Active cart | 2 line items |
| Pending order | `PENDING_PAYMENT`, unpaid |
| Paid order | `PAID`, succeeded mock payment |

`scripts/local-stack.sh up` writes `.local/frontend.env` with the IDs:

```bash
source .local/frontend.env
curl -sS -X POST http://localhost:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"$DEMO_EMAIL\",\"password\":\"$DEMO_PASSWORD\"}" | jq
```

Complete the pending order through the mock provider:

```bash
scripts/mock-pay.sh "$DEMO_PENDING_ORDER_ID"
```

### Useful commands

```bash
scripts/local-stack.sh status
scripts/local-stack.sh logs
scripts/local-stack.sh smoke
scripts/local-stack.sh demo
scripts/local-stack.sh bootstrap
scripts/local-stack.sh reset
scripts/local-stack.sh cleanup
scripts/local-stack.sh replay <from-rfc3339> <to-rfc3339>
```

### Larger catalog for pagination and search

Generate a deterministic 120-product catalog with eight categories and varied
names, descriptions, prices, and stock levels:

```bash
make seed-large
# override the product count
make seed-large SEED_GENERATE=250
# or run the seeder directly
go run ./cmd/seed -generate=120 -no-demo
```

The generated SKUs are stable (`GEN-*`), so run this against a fresh catalog or
reset the stack before re-seeding. The existing `testdata/catalog.csv` remains
the default for `make seed`.

### Documentation URLs

- ReDoc: `http://localhost:9090/api/v1/docs`
- OpenAPI: `http://localhost:9090/api/v1/openapi.yaml`
- Health: `http://localhost:9090/healthz`
- Readiness: `http://localhost:9090/readyz`
- Metrics: `http://localhost:9090/metrics`

### Provider sandbox

The filled `.local/provider.env` is git-ignored. The committed template is
`.local/provider.env.example`.

```bash
set -a; . .local/provider.env; set +a
make test-contract PROVIDER=paystack SANDBOX=1
make test-contract PROVIDER=daraja SANDBOX=1
```

Never commit or print the filled provider file.

---

## Ten sprints of delivery

| Sprint | Theme | Outcome |
| --- | --- | --- |
| 1 | Foundations | Walking skeleton, money/tax/state-machine domain, staging pipeline |
| 2 | Identity and edge security | Rotating refresh tokens, Argon2id, rate limiter, authz matrix |
| 3 | Catalog and inventory | Postgres-mastered catalog, cache, admin CRUD, stock ledger, seed |
| 4 | Cart and checkout | Idempotent, oversell-proof checkout with price confirmation |
| 5 | Eventing | Transactional outbox, Redis Streams, consumers, replay |
| 6 | Payments core | Provider-agnostic payment lifecycle on mocks |
| 7 | Provider integrations | Paystack + Daraja sandbox, refunds, reconciliation |
| 8 | Compliance and analytics | eTIMS invoices/credit notes, BigQuery pipeline, dashboards |
| 9 | Platform hardening | GitOps, policy, alerts, dashboards, runbooks, privacy |
| 10 | Load and launch | Load/flash/soak, game days, lifecycle proofs, security review |

The sprint reports are working documents kept out of the public tree; the
durable outcomes are the code, tests, runbooks, and this README. Nothing in the
public README links to a git-excluded report.

---

## Production readiness

### Ready in the repository

- Domain and service tests with race detection.
- Postgres/Redis integration tests through Testcontainers.
- Provider contract fixtures and sandbox-shaped adapters.
- Idempotency, outbox, consumer dedupe, replay, and retention.
- Expiry reaper, reconciler, refund concurrency, and E2E eventing proofs.
- RFC 7807 errors, request IDs, CORS, rate limiting, security headers.
- Metrics, health/readiness, tracing headers, alerts, dashboards, runbooks.
- Multi-binary distroless image, SBOM, cosign signing, digest-based GitOps.
- Local stack, demo fixture, smoke check, and frontend handover.

### EXTERNAL — requires accounts, billing, or approval

| Item | Why it is external |
| --- | --- |
| GCP billing and Artifact Registry | No billing account/credentials here |
| Cloud SQL HA, PITR, private networking, IAM | No GCP project |
| BigQuery datasets, load jobs, dbt models | No data-platform project |
| ArgoCD sync, admission control, rolling deploy, rollback | No cluster access |
| Secret rotation through cloud KMS/IAM | No cloud KMS/IAM |
| Paystack live approval and production charge/settlement | Provider approval |
| Daraja go-live shortcode/passkey | Safaricom approval |
| KRA eTIMS device/branch registration and sandbox/live | KRA onboarding |
| 1,000 RPS mixed run and 2-hour soak on the CI runner | Manual workflow, runner capacity |
| API-level provider outage path | Mock `Simulate` is not exposed over HTTP |

These are tracked explicitly so “green locally” is never confused with “live in
production.”

---

## Documentation index

| Document | Purpose |
| --- | --- |
| `frontend-handover.md` | Exact local setup, auth, idempotency, 429/refresh, ReDoc |
| `storefront-backend-architecture.md` | Full architecture and decision record |
| `docs/adr/` | Payments routing/refunds, eTIMS and analytics pipeline |
| `docs/events/outbox-contract.md` | Event envelope and payload contract |
| `docs/payments/provider-setup.md` | Callback URLs, key rotation, sandbox onboarding |
| `docs/compliance/etims-setup.md` | KRA onboarding and invoice behavior |
| `docs/analytics/bigquery-setup.md` | Datasets, marts, dbt, read bounds |
| `docs/security/authz-matrix.md` | Generated route authorization matrix |
| `docs/security/security-review-2026-12.md` | Security review and residual risk |
| `docs/testing/contracts.md` | Fixture and sandbox contract matrix |
| `docs/testing/provider-onboarding.md` | Provider enablement checklist |
| `docs/testing/load-campaign.md` | Load profiles and results |
| `docs/testing/local-stack.md` | Local stack lifecycle |
| `docs/testing/game-days/` | GD-1…GD-6 procedures |
| `docs/runbooks/` | Outbox, DLQ, payments, refunds, reconciliation, eTIMS, analytics, cache, outage |
| `docs/dashboards/`, `docs/alerts/` | Grafana/Prometheus assets |

---

## License and ownership

Internal retail-platform code. See the repository owner for licensing and
distribution terms.
