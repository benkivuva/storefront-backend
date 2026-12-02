# storefront-backend

Go OLTP backend for the Retail Platform storefront (Postgres, Redis Streams,
transactional outbox).


## Layout rule

Dependencies point inward: `adapter -> service -> domain`.

- `internal/domain` imports the **standard library only**.
- `internal/service` never imports `internal/adapter`.

Both rules are enforced twice: by `depguard` in `.golangci.yml`, and by
`test/arch` (runs under `go test ./...`, no linter required).

## Commands

    make test   # go test -race -cover ./...
    make vet
    make lint   # golangci-lint
    make fmt    # gofmt -w

    make test-contract PROVIDER=paystack   # fixture contract suite
    make test-contract PROVIDER=daraja
    make test-contract PROVIDER=mock
    make test-contract PROVIDER=etims
    make test-contract PROVIDER=bigquery

Requires Go 1.26+ (see `go.mod`).

## Payments

Method routing is `card`/`airtel_money → paystack` and `mpesa → mpesa_daraja`.
`PAYMENT_PROVIDER=auto` enables every provider whose credentials are present;
`mock` remains the contract-test harness. Per-provider modes are
`PAYSTACK_MODE` / `DARAJA_MODE` (`mock|sandbox|live`), with `PAYMENT_MODE` as the
fallback. `live` refuses to start without credentials.

See `docs/payments/provider-setup.md` for callback URLs, key rotation, sandbox
onboarding, and the full environment matrix. Staging defaults live in
`deploy/staging/payments.env.example`.

Payment, webhook, refund, and reconciliation signals are documented in
`docs/runbooks/payments.md`, `docs/runbooks/refunds.md`, and
`docs/runbooks/reconciliation.md`; the dashboard is
`docs/dashboards/payments.json` and the alerts are in
`docs/alerts/storefront.rules.yml`.

## Tax compliance (eTIMS)

A paid order produces exactly one KRA eTIMS sale invoice and a refund produces
exactly one credit note. The work is asynchronous: checkout writes `OrderPaid`
to the outbox, `worker consumer-etims` creates a `PENDING` `tax_invoices` row,
and `worker etims-retry` owns backoff and the attempt cap. A KRA outage leaves
rows `PENDING`; it never blocks checkout, payment confirmation, or refunds.

`ETIMS_MODE` is `mock|sandbox|live`. `mock` never calls the network;
`sandbox`/`live` require credentials and refuse to start without them. The admin
surface is `GET /api/v1/admin/orders/{id}/tax-invoice`,
`POST /api/v1/admin/orders/{id}/tax-invoice/retry`, and the
`/api/v1/admin/tax-invoices` queue.

See `docs/compliance/etims-setup.md` and `docs/runbooks/etims.md`. Historical
orders can be backfilled idempotently with `go run ./cmd/backfill-etims`
(`-dry-run` is the default).

## Analytics

Outbox events are projected through a PII allowlist into the durable
`analytics_events` spool, loaded into `raw.storefront_events` by
`worker datasync-loader`, and exposed to admins by three read-only endpoints:

- `GET /api/v1/admin/analytics/sales?range=7d`
- `GET /api/v1/admin/analytics/customers/top?range=30d&limit=10`
- `GET /api/v1/admin/analytics/products/top?range=30d&limit=10`

Queries read `marts` only. They are bounded by a range whitelist, a limit cap, a
partition predicate, `MaximumBytesBilled`, a 5 s timeout, a 5 minute Redis cache,
and a per-endpoint circuit breaker. `ANALYTICS_MODE` and `DATASYNC_MODE` are
`mock|sandbox|live`; production refuses `mock`.

See `docs/analytics/bigquery-setup.md`, `docs/events/outbox-contract.md`,
`docs/runbooks/datasync.md`, `docs/runbooks/analytics.md`, and
`deploy/staging/compliance.env.example`. The dashboard is
`docs/dashboards/compliance-analytics.json`.
