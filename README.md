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
