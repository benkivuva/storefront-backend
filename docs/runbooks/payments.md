# Payments

## Signals

- `payment_initiated_total{provider,method,outcome}` — initiation funnel.
- `payment_webhooks_total{provider,outcome}` — accepted, duplicate, ignored,
  unmatched, rejected.
- `payment_webhook_signature_failures_total{provider}` — forged or
  misconfigured webhooks.
- `payment_webhook_duration_seconds` — processing latency.
- `payment_reconciliation_stuck_total{provider}` — payments still open after
  the sweep.
- Dashboard: `docs/dashboards/payments.json`.

Alerts: `PaymentSignatureFailureSpike`, `PaymentsStuck`.

## Triage: signature failures

1. Confirm the alert is not a deploy that changed `PAYSTACK_SECRET_KEY` or
   `DARAJA_CALLBACK_PATH_TOKEN`. A rotated secret without rotating the provider
   dashboard produces 100% failures.
2. Check `payment_webhook_events` for `signature_valid = false` and the
   `raw_body_text`. A forged body is expected occasionally; a sustained spike
   means either an attacker or a misconfigured provider.
3. If the secret is wrong, rotate it in Secret Manager, redeploy, and replay the
   provider's webhook deliveries. Do not edit `payment_webhook_events` rows.
4. If the token is wrong for Daraja, the provider receives 404/403 and retries.
   Fix `DARAJA_CALLBACK_PATH_TOKEN`, then confirm `STK Query` recovers the
   payment on the next reconciler sweep.

## Triage: stuck payments

1. Inspect `GET /api/v1/admin/payments/orphaned` and the `payments` table for
   `INITIATED`/`PENDING` rows older than `RECONCILE_AFTER`.
2. Run the reconciler manually (worker role `reconciler`, or the admin
   reconciliation endpoint) and watch `payment_reconciled_total`.
3. If the provider `Status` call is failing, follow
   `docs/runbooks/provider-outage.md`. A provider 5xx never marks a payment
   failed; it stays open.
4. If the payment is confirmed paid but the order was cancelled, it becomes
   `ORPHANED`. Refund it from the admin queue (auto-refund is off by default).

## Verify

- `payment_reconciliation_stuck_total` returns to zero or the expected manual
  queue depth.
- A replay of the same webhook returns 200 and does not create a second
  `OrderPaid` outbox event.
