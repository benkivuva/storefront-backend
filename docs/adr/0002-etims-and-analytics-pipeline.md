# ADR 0002: eTIMS and the analytics pipeline

- Status: Accepted
- Date: 2026-12-02
- Sprint: 8

## Context

Sprint 7 closed the money path. Two gaps remained: a paid order did not produce
a KRA eTIMS sale invoice or a credit note, and outbox events never reached the
warehouse. Both integrations are external, slow, and failure-prone. Neither may
sit on the checkout or payment path.

## Decision

1. **eTIMS is a port, not a checkout dependency.** Checkout writes `OrderPaid`
   to the outbox. A consumer reacts later. A KRA outage cannot fail checkout,
   payment confirmation, or refund completion.
2. **The tax invoice is a durable Postgres state machine.** The consumer inserts
   one `PENDING` row and attempts the provider. Transient failures schedule
   `next_attempt_at` and acknowledge the message. `etims-retry` owns backoff and
   the attempt cap. The DLQ is reserved for poison input, not provider downtime.
3. **One sale per order, one credit note per refund.** Partial unique indexes
   enforce it. Duplicate `OrderPaid`/`RefundIssued` deliveries are no-ops. The
   invoice number is allocated from a Postgres sequence once and reused on every
   retry.
4. **Credit notes mirror the order snapshot.** A full refund copies the original
   lines. A partial refund allocates the refund gross across lines
   proportionally using a deterministic largest-remainder method; the allocated
   line gross sums exactly to the refund. VAT is recomputed per line from the
   snapshot's rate. Finance/Tax must sign off before `ETIMS_MODE=live`. If KRA
   rejects proportional credit notes, the fallback is a single adjustment line;
   that is a deliberate change, not a silent one.
5. **Every paid order is reported.** `ETIMS_ISSUE_FOR_ALL=true` is the default.
   Zero-rated and exempt sales are reported with an explicit tax class.
   `NOT_REQUIRED` is retained only for legacy rows and explicit exclusions.
6. **The item code is snapshotted at checkout.** `order_items.etims_item_code`
   is populated from the product. A missing code is a permanent, actionable
   failure (`ITEM_CODE_MISSING` plus SKU), not an infinite retry. Historically
   missing codes are backfilled only through an explicit, Finance-approved
   command.
7. **The event contract is versioned and additive.** `schema_version` is carried
   end-to-end and defaults to `1`. Consumers ignore unknown event types. Fields
   are only added.
8. **Datasync uses a durable Postgres spool.** The consumer projects to a
   PII-minimised payload, inserts into `analytics_events` keyed by `event_id`,
   and acknowledges. The loader batches to BigQuery. Redis acknowledgement never
   waits on the warehouse. At-least-once delivery is accepted; dbt dedupes on
   `event_id`.
9. **PII minimisation is an allowlist.** Each event type has an explicit field
   projection. `user_id` is the pseudonymous key. Email, phone, names,
   addresses, tokens, and provider raw bodies are never exported. A unit test
   asserts forbidden keys are dropped.
10. **BigQuery is read-only for the API and write-only for the worker.** The API
    has `dataViewer` on `marts`; the worker has `dataEditor` on `raw`.
    Production uses Workload Identity, not JSON keys.
11. **Every analytics query has the same rails.** Allowed ranges are `1d`, `7d`,
    `30d`, `90d`; the limit is capped at 50; SQL is parameterised and always
    filters the partitioned date column; `MaximumBytesBilled` is set; the
    context timeout is 5 s; results are cached in Redis for 5 minutes; a
    per-endpoint circuit breaker opens after repeated failures. A request that
    cannot satisfy these rails is rejected before BigQuery.
12. **Conservative defaults.** Failed invoices are never deleted. Analytics
    returns `503 ANALYTICS_UNAVAILABLE` rather than stale or unbounded data.
    Datasync retries are capped and dead-lettered. There is no automatic
    credit-note deletion.

## Consequences

- A KRA or BigQuery outage creates a visible backlog, never a failed checkout.
- Operators have two new worker groups (`etims-*`, `datasync-*`) and an admin
  queue/retry surface.
- The dbt repository owns the mart models; this repository owns and tests the
  raw contract.
- Real sandbox acceptance remains EXTERNAL until KRA credentials, a GCP
  project, and the dbt deployment exist. No sandbox result is claimed verified
  without a recorded run.

## Alternatives considered

- **Call eTIMS from checkout.** Rejected: a KRA timeout would fail a paid order
  or require an unsafe synchronous retry.
- **Batch events in memory before BigQuery.** Rejected: a deploy or crash loses
  events and Redis acknowledgement becomes coupled to warehouse latency.
- **Convention-based PII filtering.** Rejected: a new payload field would leak
  by default. The allowlist fails closed.
- **Trust the caller's date range.** Rejected: unbounded scans are a cost and
  availability risk.
