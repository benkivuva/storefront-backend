# Contracts

The contract suite is executable and provider-shaped. Fixtures always run; the
sandbox layer runs when credentials exist.

```bash
make test-contract-all
make test-contract PROVIDER=paystack SANDBOX=1
make test-contract PROVIDER=daraja SANDBOX=1
```

## Matrix

| Provider | Fixture suite | Sandbox status | Credentials |
| --- | --- | --- | --- |
| mock | `mock_contract_test.go` | n/a | none |
| Paystack | `paystack_contract_test.go` | PASS 2026-12-05 (`contract-20261205090413`) | `PAYSTACK_SECRET_KEY` |
| Daraja | `daraja_contract_test.go` | PASS 2026-12-05 (`ws_CO_051220260904404708374149`) | `DARAJA_*`, `CONTRACT_MPESA_PHONE` |
| eTIMS | `etims_contract_test.go` | fixture only | `ETIMS_*` |
| BigQuery | `bigquery_contract_test.go` | EXTERNAL | GCP project + ADC |

The sandbox tests log `EXTERNAL PASS` and are skipped with an `EXTERNAL:` reason
when `SANDBOX=1` is not set. They never claim a real charge: the Paystack test
creates a reference and the Daraja test creates a CheckoutRequestID.

## Fixture coverage

- Initiate success, retryable failure and terminal failure.
- Webhook signature verification, amount/currency mismatch, unknown status and
  duplicate delivery.
- Status polling and refund success/failure.
- Provider-specific error mapping to `domain.ProviderError`.

## Environment

Copy `.local/provider.env.example` to `.local/provider.env`, fill it in, and
load it:

```bash
set -a; . .local/provider.env; set +a
CONTRACT_SANDBOX=1 PROVIDER=paystack go test ./test/contract/ -run TestPaystackSandbox -count=1 -v
CONTRACT_SANDBOX=1 PROVIDER=daraja CONTRACT_MPESA_PHONE=254708374149 \
  go test ./test/contract/ -run TestDarajaSandbox -count=1 -v
```

`CONTRACT_MPESA_PHONE` is the Safaricom sandbox test MSISDN. The Daraja callback
base URL must be public HTTPS; the local stack uses a Cloudflare tunnel.
