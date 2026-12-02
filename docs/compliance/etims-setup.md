# eTIMS setup and operations

This document covers KRA eTIMS onboarding, configuration, invoice generation,
and the sandbox checklist. The adapter is isolated in
`internal/adapter/etims`; the transport and field mapping live in
`oscu/transport.go` and `oscu/mapper.go` so a KRA specification change does not
touch the domain or service.

## Modes

| `ETIMS_MODE` | Behaviour | Credentials |
|---|---|---|
| `mock` | No network. Scripted local provider used by tests and local development. | none |
| `sandbox` | Calls `ETIMS_BASE_URL`; refuses to start without credentials. | required |
| `live` | Same as sandbox but `CreateDisposition`/business rules are production. | required |

`ENV=production` refuses `ETIMS_MODE=mock`. There is no silent mock fallback in
sandbox: a staging deploy without credentials fails fast instead of producing a
queue of doomed invoices.

## Required configuration

| Variable | Secret | Notes |
|---|---|---|
| `ETIMS_BASE_URL` | no | Per KRA onboarding. |
| `ETIMS_TIN` | **yes** | Taxpayer PIN. |
| `ETIMS_BRANCH_ID` | no | Branch ID. |
| `ETIMS_DEVICE_SERIAL` | **yes** | Registered device serial. |
| `ETIMS_COMM_KEY` | **yes** | Communication key. |
| `ETIMS_CLIENT_ID` / `ETIMS_CLIENT_SECRET` | **yes** | Optional VSCU-style auth. |
| `ETIMS_TIMEOUT` | no | HTTP timeout, default `10s`. |
| `ETIMS_MAX_ATTEMPTS` | no | Attempt cap before `FAILED`, default `8`. |
| `ETIMS_RETRY_BASE` / `ETIMS_RETRY_MAX` | no | Exponential backoff bounds. |
| `ETIMS_RETRY_INTERVAL` / `ETIMS_BATCH` | no | Retry worker tick and batch. |
| `ETIMS_ISSUE_FOR_ALL` | no | Issue for zero-rated and exempt sales too. Default `true`. |
| `ETIMS_CREDIT_WAIT` | no | How long a credit note waits for its sale invoice. |
| `ETIMS_DELIVERY_ITEM_CODE` | no | Fallback code for the delivery-fee line. |
| `ETIMS_DELIVERY_TAX_CLASS` / `ETIMS_DELIVERY_TAX_RATE_BP` | no | Delivery tax treatment. |

Tax-code mapping (`ETIMS_TAX_CODE_STANDARD`, `ETIMS_TAX_CODE_ZERO`,
`ETIMS_TAX_CODE_EXEMPT`) is provisional until Finance signs off. It is
configuration, not code.

## Invoice lifecycle

1. Checkout writes `OrderPaid` to the outbox. Checkout never calls KRA.
2. The `consumer-etims` worker reads `events:order` and calls
   `EnsureSaleInvoice`. It inserts one `PENDING` row and makes the first
   attempt.
3. Transient failures (`429`, `5xx`, timeout, network) leave the row `PENDING`
   and set `next_attempt_at`. The message is acknowledged.
4. `etims-retry` owns the backoff and attempt cap. At the cap the row becomes
   `FAILED` with the last error.
5. A permanent failure (validation, auth, missing email/phone in the request
   builder) marks `FAILED` immediately. An admin fixes the data and calls the
   retry endpoint.
6. `RefundIssued` creates at most one `CREDIT_NOTE` per refund. A credit note
   waits for its sale invoice to be `ISSUED`. A full refund sets the order to
   `CREDIT_NOTED`; a partial refund leaves it `ISSUED`.

`ISSUED` is terminal. Duplicate `OrderPaid` or `RefundIssued` deliveries are
no-ops. The invoice number is allocated once and reused across every retry, so a
timeout cannot create a second invoice. If KRA reports a duplicate, the service
calls `Status` and adopts the already-issued invoice.

## Item codes

`order_items.etims_item_code` snapshots the product code at checkout. A missing
code is a permanent, actionable failure whose `last_error` contains
`ITEM_CODE_MISSING` and the SKU. Fix `products.etims_item_code`, then use the
admin retry endpoint. Existing orders can be backfilled explicitly:

```sh
go run ./cmd/backfill-etims -item-codes -dry-run=false
```

This is a separate, Finance-approved operation because a product code can
change over time.

## Sandbox checklist

Mark each item EXTERNAL until credentials and the KRA sandbox arrive.

- [ ] KRA taxpayer PIN, branch, device serial, and communication key issued.
- [ ] `ETIMS_MODE=sandbox` starts and logs the sandbox banner.
- [ ] One paid order produces exactly one sale invoice.
- [ ] A 429/500 leaves `PENDING`; the retry worker issues it.
- [ ] A validation error marks `FAILED`; admin retry succeeds after the fix.
- [ ] A full refund produces one credit note and `CREDIT_NOTED`.
- [ ] A partial refund produces a proportional credit note; line sum equals the
      refund exactly.
- [ ] The stored receipt signature and QR payload verify in the KRA portal.
- [ ] A duplicate submission adopts the existing invoice via `Status`.

**EXTERNAL:** none of the sandbox items above are verified in this repository
until credentials arrive. The mock and fixture suites prove the state machine,
not KRA acceptance.
