# GD-6 — provider outage

**Fault:** the payment provider returns 429, 500 or a timeout.

**Script:** `scripts/game-days/gd6-provider-outage.sh`

**Proof:** `test/gameday/provider_outage_test.go`,
`TestGD6_ProviderOutageClassification`.

The mock provider is in-process and the HTTP API does not expose `Simulate`, so
this game day drives the adapter and service layer directly. It asserts that
every retryable mode (`rate_limited`, `server_error`, `timeout`) is classified
retryable and that terminal modes (`rejected`, `[mock:fail]`) are terminal. A
misclassification would either drop a recoverable payment or retry a terminal
one.

**Invariants**

- Retryable provider failures are retryable.
- Terminal provider failures are terminal.
- The same classification applies to initiate, webhook, status and refund.
- No order is corrupted by an outage.

**Production analogue:** a real Paystack/Daraja outage. The API-level outage and
the sandbox recovery path are EXTERNAL until credentials and a staging provider
endpoint exist.
