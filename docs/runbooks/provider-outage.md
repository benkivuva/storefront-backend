# Payment provider outage

## Signals

- `PaymentProviderOutage`: retryable initiations exceed 20% for 10 minutes.
- `payment_webhooks_total{outcome="rejected"}` rising.
- `payment_reconciled_total{outcome="retryable"}` rising.
- Customer reports of checkout redirects that never load, or STK prompts that
  never arrive.

## Triage

1. Identify the provider from the alert label (`paystack` or `mpesa_daraja`).
2. Check the provider status page and the adapter logs for HTTP status codes.
   429/5xx/timeouts are retryable; a 4xx with a business message is terminal.
3. Confirm credentials have not expired or been rotated:
   - Paystack: secret key still valid in the dashboard.
   - Daraja: OAuth token endpoint reachable; consumer key/secret valid;
     shortcode and passkey unchanged.
4. If only one provider is down, method routing isolates the blast radius:
   card/airtel use Paystack, M-Pesa uses Daraja. Do **not** switch
   `PAYMENT_PROVIDER` to force traffic through a provider that cannot serve the
   method; disabled methods must return `409 PAYMENT_METHOD_UNAVAILABLE`.
5. If the outage is prolonged, announce degraded M-Pesa or card checkout. The
   reconciler will recover payments when the provider returns; no manual
   marking of payments is required.

## Retry semantics

- Initiate failures that are retryable leave the payment `INITIATED`; the
  customer can retry.
- Refund failures are recorded as `FAILED` and can be retried with a new
  idempotency key after the provider recovers.
- Webhook processing is transactional. A 5xx from the provider causes it to
  retry; duplicate deliveries are idempotent.

## Verify

- `PaymentProviderOutage` clears.
- A manual sandbox initiation succeeds for each affected method.
- `make test-contract PROVIDER=paystack` and
  `make test-contract PROVIDER=daraja` still pass on fixtures.
