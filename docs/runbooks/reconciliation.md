# Reconciliation

## Signals

- `payment_reconciliation_lag_seconds{provider}` — age of the window swept.
- `payment_reconciliation_stuck_total{provider}` — open payments still pending.
- `payment_reconciliation_drift_minor{provider}` — captured funds not attached
  to an order.
- `payment_reconciliation_last_success_timestamp{provider}` — last completed
  sweep.
- `payment_reconciled_total{provider,outcome}` — processed, retryable,
  rejected.
- `reconciliation_runs` table: matched, missing, drift per window.

Alerts: `PaymentReconciliationStale`, `PaymentReconciliationDrift`.

## What the reconciler does

Every `RECONCILE_INTERVAL` (default 5m) the worker queries **every**
`INITIATED`/`PENDING` payment older than `RECONCILE_AFTER` (default 10m) with
**no order-status filter**. Each result goes through the same
`ApplyProviderEvent` state machine as a webhook:

- provider says paid and the order is open → payment `SUCCEEDED`, order `PAID`;
- provider says paid and the order is cancelled/expired → payment `ORPHANED`,
  drift recorded, admin queue entry;
- provider says pending → payment untouched;
- provider 5xx/timeout → payment untouched, retry next sweep.

A dropped callback is therefore recovered without operator action.

## Triage: stale sweep

1. Confirm the `reconciler` worker role is running and has no crash loop.
2. Check `payment_reconciliation_last_success_timestamp`. If it is older than
   `RECONCILE_INTERVAL` plus jitter, restart the worker.
3. Check for a provider-wide outage (`docs/runbooks/provider-outage.md`); a
   hanging provider call can slow the sweep but must not mark payments failed.

## Triage: drift

1. List orphans: `GET /api/v1/admin/payments/orphaned`.
2. Match each orphan to the provider dashboard using `provider_ref` /
   `provider_txn_id`.
3. Refund the orphan from the admin refund endpoint (auto-refund is off by
   default). Record the decision in the reconciliation run notes.
4. If the order was cancelled but the customer still wants the goods, do not
   resurrect the order; create a new order and refund the orphan.

## Daraja limitation

Daraja does not always expose a machine-readable settlement report. The
reconciler uses STK Query per transaction and records the limitation in
`reconciliation_runs`. A human must compare the M-Pesa statement for the day
when drift is non-zero.

## Verify

- `payment_reconciliation_last_success_timestamp` is fresh.
- A repeated sweep is a no-op (no second `OrderPaid` event).
- Drift returns to zero after orphans are refunded or attached.
