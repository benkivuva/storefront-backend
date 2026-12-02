# Outbox event contract

Every domain change that another process needs is written to `outbox_events`
inside the same transaction as the change. The relay publishes each row to the
Redis stream `events:<aggregate_type>`.

## Envelope

| Field | Type | Notes |
|---|---|---|
| `event_id` | UUID | Idempotency key. Consumers dedupe on it. |
| `event_type` | string | Additive. Consumers must ignore unknown values. |
| `schema_version` | int | Starts at `1`. Missing means `1`. |
| `aggregate_type` | string | `order`, `product`, `payment`, or `refund`. |
| `aggregate_id` | UUID | Aggregate the event belongs to. |
| `occurred_at` | RFC 3339 timestamp | The outbox row's `created_at`. |
| `payload` | JSON object | Per-event projection; see below. |
| `trace_context` | JSON | Internal tracing only. Never exported to the warehouse. |

The relay publishes the envelope as Redis stream fields. `schema_version` was
added in Sprint 8; old consumers that do not read it continue to work because
the field is additive and defaults to `1`.

## Event types

| Event | Producer | Required payload fields |
|---|---|---|
| `OrderCreated` | checkout | `id`, `user_id`, `status`, `subtotal_minor`, `delivery_fee_minor`, `tax_minor`, `total_minor`, `currency`, `item_count`, `created_at` |
| `OrderPaid` | payment confirmation | `order_id`, `payment_id`, `total_minor` |
| `OrderStatusChanged` | cancel, reaper, payment transitions | `order_id`, `from`, `to`, `actor`, `reason`, `occurred_at` |
| `PaymentOrphaned` | reconciler | `payment_id`, `order_id`, `amount` |
| `RefundIssued` | refund completion | `refund_id`, `order_id`, `payment_id`, `amount_minor`, `currency`, `full` |
| `RefundFailed` | refund failure | `refund_id`, `order_id`, `payment_id`, `reason` |
| `ProductUpserted` | catalog | `id`, `sku`, `name`, `category_id`, `price`, `tax_class`, `etims_item_code`, `is_active`, `version`, `created_at`, `updated_at` |
| `ProductDeactivated` | catalog | none; the consumer reads `aggregate_id` as `product_id` |

## Compatibility rules

1. Fields are only ever added. A field is never removed, renamed, or retyped in
   place. Breaking changes require a new `event_type` and a schema version.
2. `order_id`, `refund_id`, and `payment_id` are opaque UUID strings. Consumers
   must fetch the aggregate for anything else; they must not assume the payload
   is a full snapshot.
3. New statuses in `OrderStatusChanged` are allowed without a schema change.
4. `trace_context` and any provider raw body are internal. They are never part
   of the warehouse projection.

## Datasync projection

The datasync consumer copies only the allowlisted fields into
`analytics_events`. Customer email, phone, names, addresses, tokens, passwords,
authorization headers, and provider raw bodies are dropped. `user_id` is kept
as a pseudonymous key.
