# Provider onboarding (sandbox)

Both sandboxes are free. This pack is the exact set of fields, URLs and
variables the account holder needs. The environment here cannot create accounts
or accept provider terms, so registration is EXTERNAL.

## Paystack

1. Create a free account at <https://paystack.com> and switch the dashboard to
   **Test mode**.
2. Open **Settings → API Keys & Webhooks**.
3. Copy the **test secret key**.
4. Set the webhook URL to:

   ```text
   https://<public-host>/api/v1/webhooks/paystack
   ```

   The local stack can use a tunnel; the host must be public HTTPS.

Variables:

```bash
PAYSTACK_MODE=sandbox
PAYSTACK_SECRET_KEY=sk_test_...
```

Optional: `PAYSTACK_BASE_URL` defaults to `https://api.paystack.co`.

Verify:

```bash
set -a; . .local/provider.env; set +a
CONTRACT_SANDBOX=1 PROVIDER=paystack go test ./test/contract/ -run TestPaystackSandbox -count=1 -v
```

Expected log: `EXTERNAL PASS: Paystack sandbox reference ...`.

## Daraja (M-Pesa)

1. Create an app at <https://developer.safaricom.co.ke>.
2. Add the **Lipa na M-Pesa Online** (STK push) API to the app.
3. Copy the consumer key and consumer secret.
4. Use the sandbox shortcode `174379` and its passkey.
5. Generate the security credential with the sandbox initiator name/password
   (the portal documents the current values).
6. Set the callback base URL to a public HTTPS host, for example a Cloudflare
   tunnel:

   ```text
   DARAJA_CALLBACK_BASE_URL=https://<random>.trycloudflare.com
   ```

   The adapter appends `/api/v1/webhooks/daraja/<token>/stk`, so the path token
   must be a secret segment, not a fixed public value.

Variables:

```bash
DARAJA_MODE=sandbox
DARAJA_CONSUMER_KEY=...
DARAJA_CONSUMER_SECRET=...
DARAJA_PASSKEY=...
DARAJA_SHORTCODE=174379
DARAJA_INITIATOR_NAME=...
DARAJA_SECURITY_CREDENTIAL=...
DARAJA_CALLBACK_BASE_URL=https://<host>
DARAJA_CALLBACK_PATH_TOKEN=<random-secret>
CONTRACT_MPESA_PHONE=254708374149
```

`DARAJA_BASE_URL` defaults to `https://sandbox.safaricom.co.ke`.

Verify:

```bash
CONTRACT_SANDBOX=1 PROVIDER=daraja CONTRACT_MPESA_PHONE=254708374149 \
  go test ./test/contract/ -run TestDarajaSandbox -count=1 -v
```

Expected log: `EXTERNAL PASS: Daraja sandbox CheckoutRequestID ...`.

## Safety

- Keep `.local/provider.env` mode 0600 and never commit it.
- Sandbox charges are not real, but the keys are still secrets.
- A sandbox pass proves request/response shape and credentials, not a
  production charge, settlement or reconciliation.
