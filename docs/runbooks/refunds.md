# Refunds

## Signals

- `refund_total{provider,outcome}` — success, failed, rejected.
- `RefundFailureSpike` fires after more than two failed/rejected refunds in ten
  minutes.
- `refunds` table: `PENDING`, `SUCCEEDED`, `FAILED`.
- `RefundIssued` / `RefundFailed` outbox events.

## Semantics

- Refunds are admin-initiated. A full refund moves the order
  `PAID → REFUND_PENDING → REFUNDED`; a partial refund leaves the order `PAID`
  or `FULFILLING`.
- The refund amount is reserved under a row lock. Concurrent partial refunds can
  never exceed the captured amount; the provider is called once per successful
  reservation.
- `Idempotency-Key` is required. Replaying the same key returns the original
  refund and does not call the provider twice.
- Restocking is **not** automatic.

## Triage: failed refund

1. Read the refund row's `failure_reason`. Retryable provider errors (429/5xx/
   timeout) are recorded as `FAILED` with the cause preserved.
2. Confirm the provider is healthy (`docs/runbooks/provider-outage.md`).
3. Retry with a **new** idempotency key. The original failed row remains for the
   audit trail.
4. If the provider says the refund already happened (for example a timeout after
   the provider accepted it), reconcile manually against the provider dashboard
   before retrying. Do not issue a second refund for the same amount.

## Triage: rejected refund

- `409 REFUND_EXCEEDS_PAYMENT` means the requested amount plus prior successful
  refunds is above the captured amount. No provider call was made.
- `409 REFUND_NOT_ALLOWED` means the order or payment is not in a refundable
  state.
- `422 REFUND_UNSUPPORTED` means the provider (Daraja without an initiator) does
  not support refunds. Use the provider dashboard and record the manual refund.

## Verify

- `refund_total{outcome="success"}` increments once per refund.
- The order/payment status matches the refund size.
- A duplicate request with the same `Idempotency-Key` returns the same refund id.
