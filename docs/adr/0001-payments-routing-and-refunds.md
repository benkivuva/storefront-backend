# ADR 0001: Method-based payment routing and refund semantics

- Status: Accepted
- Date: 2026-11-28
- Sprint: 7

## Context

Before Sprint 7 the API had one mock payment provider selected by
`PAYMENT_PROVIDER`. Real checkout needs Paystack for cards and Airtel Money and
Safaricom Daraja for M-Pesa STK. Refunds and reconciliation did not exist.

## Decision

1. **Route by payment method.** `card` and `airtel_money` use `paystack`;
   `mpesa` uses `mpesa_daraja`. The registry exposes `ForMethod`,
   `ForWebhook`, `ForName`, and `EnabledMethods`. A method a provider cannot
   serve returns `409 PAYMENT_METHOD_UNAVAILABLE`; it never silently falls
   through to another provider.
2. **Keep an explicit override.** `PAYMENT_PROVIDER=paystack|mpesa_daraja|mock`
   is supported for tests and single-provider deployments. `auto` is the
   recommended deployment value; the compiled default stays `mock` so local
   processes and tests start without credentials.
3. **Mode is per provider.** `PAYSTACK_MODE` and `DARAJA_MODE` accept
   `mock|sandbox|live`, with `PAYMENT_MODE` as the fallback. `live` refuses to
   start without credentials. `live` + `mock` is fatal.
4. **Webhooks verify raw bytes.** The body is read once, capped at 64 KiB, and
   passed unchanged to the adapter. Paystack uses HMAC-SHA512. Daraja uses a
   secret path token, an IP allowlist, `CheckoutRequestID` and amount checks,
   and an STK Query confirmation.
5. **One state machine.** Webhooks and the reconciler both call
   `ApplyProviderEvent`. The reconciler queries every `INITIATED`/`PENDING`
   payment past the threshold with no order-status filter and lets the state
   machine decide `PAID`, `ORPHANED`, or pending.
6. **Refunds are admin-initiated and idempotent.** A required
   `Idempotency-Key` makes retries safe. The refund amount is reserved under a
   row lock, so concurrent partial refunds can never exceed the captured
   amount. The provider is called once per successful reservation.
7. **Full vs partial refunds.** A full refund moves the order
   `PAID → REFUND_PENDING → REFUNDED`. A partial refund leaves the order `PAID`
   or `FULFILLING`. Restocking is not automatic.
8. **Conservative defaults.** Orphan auto-refund is off by default. Unknown
   provider errors during `Initiate` are treated as retryable and leave the
   payment `INITIATED`, not `FAILED`. Ambiguous refunds go to manual review.

## Consequences

- A provider outage affects only its methods.
- Operators must configure two sets of credentials and two webhook endpoints.
- Reconciliation drift is visible and alertable; orphans are never silently
  ignored.
- Sandbox validation of real provider behaviour remains EXTERNAL until
  credentials and app approvals arrive.

## Alternatives considered

- **Single global provider.** Rejected: Paystack cannot serve M-Pesa STK and
  Daraja cannot serve cards.
- **Auto-fallback between providers.** Rejected: a card payment silently sent
  to Daraja would fail late and confuse reconciliation.
- **Automatic restock on refund.** Rejected for this sprint: restock policy
  depends on whether goods shipped, and an automatic restock would be wrong for
  damaged or returned items.
