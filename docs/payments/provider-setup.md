# Payment provider setup

Sprint 7 adds real Paystack and Safaricom Daraja adapters. Method routing is:

| Method | Provider |
| --- | --- |
| `card` | `paystack` |
| `airtel_money` | `paystack` |
| `mpesa` | `mpesa_daraja` |

`PAYMENT_PROVIDER=auto` is the recommended deployment setting and enables every
provider whose credentials are present. The compiled default stays `mock` so
local development and tests run without secrets. `PAYMENT_PROVIDER=paystack` or
`mpesa_daraja` is a single-provider override for tests and narrow deployments;
methods that provider cannot serve return `409 PAYMENT_METHOD_UNAVAILABLE`
rather than falling through.

## Modes

- `mock` — in-process contract harness. Never allowed in `live` mode.
- `sandbox` — provider test environment. Logs a loud startup banner.
- `live` — real money. Startup fails if credentials are missing.

`PAYSTACK_MODE` / `DARAJA_MODE` override `PAYMENT_MODE` per provider.

## Paystack

### Sandbox onboarding

1. Create a Paystack test account and copy the **secret** test key.
2. Set:
   ```dotenv
   PAYMENT_PROVIDER=auto
   PAYSTACK_MODE=sandbox
   PAYSTACK_SECRET_KEY=sk_test_...
   PAYSTACK_PUBLIC_KEY=pk_test_...
   PAYSTACK_CALLBACK_URL=https://staging.example.com/checkout/complete
   ```
3. Add the webhook URL in the Paystack dashboard:
   `https://staging.example.com/api/v1/webhooks/paystack`.
4. Paystack signs the raw request body with HMAC-SHA512 using the secret key.
   The adapter verifies the exact bytes; never put a body-rewriting proxy in
   front of the webhook.

### Key rotation

1. Add the new key in Secret Manager as `PAYSTACK_SECRET_KEY`.
2. Roll the deployment. The adapter reads the key once at startup.
3. Replay recent webhook deliveries if the rotation overlapped a payment.
4. Delete the old key after `PAYSTACK_MODE` reports healthy on `/readyz`.

### Kenya Airtel Money

Airtel Money on Paystack must be enabled per merchant account. Apply before
go-live; approval is external and can take days. Until enabled, Airtel requests
return `PAYMENT_METHOD_UNAVAILABLE` if the account cannot serve them.

## Daraja (M-Pesa)

### Sandbox onboarding

1. Create a Safaricom developer account and request a sandbox app. Approval is
   external (typically 1–3 weeks); apply on day one.
2. Set:
   ```dotenv
   PAYMENT_PROVIDER=auto
   DARAJA_MODE=sandbox
   DARAJA_CONSUMER_KEY=...
   DARAJA_CONSUMER_SECRET=...
   DARAJA_SHORTCODE=174379
   DARAJA_PASSKEY=...
   DARAJA_CALLBACK_BASE_URL=https://staging.example.com
   DARAJA_CALLBACK_PATH_TOKEN=<at least 32 random bytes>
   DARAJA_ALLOWED_IPS=196.201.214.0/24,196.201.212.0/24
   DARAJA_INITIATOR_NAME=...
   DARAJA_SECURITY_CREDENTIAL=...
   ```
3. The callback URL is
   `https://staging.example.com/api/v1/webhooks/daraja/<token>/stk`. The token
   is a secret path segment; rotate it like a credential.
4. Reversal callbacks use
   `/api/v1/webhooks/daraja/<token>/reversal-result` and
   `/reversal-timeout`.
5. The adapter checks the source IP against `DARAJA_ALLOWED_IPS`, the callback
   token, `CheckoutRequestID`, and the amount, then confirms with STK Query
   before marking a payment successful.

### STK prompt behaviour

- `Initiate` returns `await_prompt`; the customer approves on the phone.
- User cancel (`1032`), timeout (`1037`), and insufficient funds (`1`) map to
  `FAILED`.
- A missing callback is recovered by the reconciler through STK Query.

## Staging

Staging runs both providers in `sandbox` with `PAYMENT_PROVIDER=auto`. Mock stays
available for tests via `PAYMENT_PROVIDER=mock` on ephemeral environments.

Required ingress:

- Public HTTPS for `/api/v1/webhooks/*`.
- No request-body transformation (signatures cover raw bytes).
- Daraja IP allowlist must include the staging NAT egress if you call sandbox
  APIs from a fixed IP; inbound callbacks come from Safaricom ranges.

## Verification before go-live

```sh
make test-contract PROVIDER=paystack
make test-contract PROVIDER=daraja
make test-contract PROVIDER=mock
```

With credentials present:

```sh
SANDBOX=1 make test-contract PROVIDER=paystack
SANDBOX=1 make test-contract PROVIDER=daraja
```

Until the sandbox layer runs with real credentials, sandbox validation is
reported as **EXTERNAL**, never as verified.
