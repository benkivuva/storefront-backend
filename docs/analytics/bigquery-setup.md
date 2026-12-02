# BigQuery setup and data contract

The API reads `marts`; the datasync worker writes `raw`. They use separate
service accounts. The API must never write raw, and the worker must never read
marts.

## Datasets and IAM

| Principal | Dataset | Role |
|---|---|---|
| API service account | `marts` | `roles/bigquery.dataViewer` |
| API service account | project | `roles/bigquery.jobUser` |
| `worker-datasync` service account | `raw` | `roles/bigquery.dataEditor` |
| `worker-datasync` service account | project | `roles/bigquery.jobUser` |

Use Workload Identity in production. `GOOGLE_APPLICATION_CREDENTIALS` is for
local development only.

## Configuration

| Variable | Default | Notes |
|---|---|---|
| `ANALYTICS_MODE` | `mock` | `mock`, `sandbox`, or `live`. |
| `BIGQUERY_PROJECT` | | Required outside mock. |
| `BIGQUERY_MARTS_DATASET` | `marts` | Read-only. |
| `BIGQUERY_LOCATION` | `EU` | Job location. |
| `BIGQUERY_MAX_BYTES_BILLED` | `1073741824` | Per-query cap, 1 GiB. |
| `ANALYTICS_TIMEOUT` | `5s` | Query context timeout. |
| `ANALYTICS_CACHE_TTL` | `5m` | Redis result cache. |
| `ANALYTICS_CURRENCY` | `KES` | Single-currency v1. |
| `ANALYTICS_CIRCUIT_FAILURES` | `5` | Consecutive failures to open. |
| `ANALYTICS_CIRCUIT_COOLDOWN` | `30s` | Open duration. |
| `DATASYNC_MODE` | `mock` | `mock`, `sandbox`, or `live`. |
| `BIGQUERY_RAW_DATASET` | `raw` | Write-only. |
| `DATASYNC_BATCH_SIZE` | `500` | Rows per load job. |
| `DATASYNC_FLUSH_INTERVAL` | `2m` | Micro-batch interval. |
| `DATASYNC_MAX_ATTEMPTS` | `5` | Dead-letter cap. |
| `DATASYNC_RETENTION` | `720h` | Loaded-row retention. |
| `DATASYNC_STREAMS` | `order,product,payment,refund` | Streams consumed. |

In `sandbox`, a missing ADC does not crash the worker: the loader fails each
attempt and the spool retains rows, so the backlog alert fires. In `live`,
missing configuration is fatal.

## `raw.storefront_events`

| Column | Type | Notes |
|---|---|---|
| `event_id` | STRING | Idempotency key. |
| `event_type` | STRING | Additive. |
| `schema_version` | INT64 | Starts at 1. |
| `aggregate_type` | STRING | order, product, payment, refund. |
| `aggregate_id` | STRING | |
| `occurred_at` | TIMESTAMP | Outbox `created_at`. |
| `payload` | JSON | PII-minimised projection. |
| `loaded_at` | TIMESTAMP | Load job time. |

Partition by `DATE(occurred_at)`, cluster by `event_type`. The loader writes
NDJSON with `WriteAppend`; `CreateNever` is used in live, `CreateIfNeeded` in
sandbox.

## dbt contract

Every model dedupes on `event_id`:

```sql
ROW_NUMBER() OVER (PARTITION BY event_id ORDER BY occurred_at) = 1
```

| Model | Required columns |
|---|---|
| `marts.fct_orders` | `order_id`, `user_id`, `status`, `subtotal_minor`, `tax_minor`, `total_minor`, `currency`, `created_at`, `paid_at`, `updated_at` |
| `marts.fct_order_items` | `order_id`, `product_id`, `sku`, `quantity`, `unit_price_minor`, `line_gross_minor`, `line_vat_minor`, `tax_class` |
| `marts.fct_refunds` | `refund_id`, `order_id`, `amount_minor`, `currency`, `issued_at` |
| `marts.dim_products` | `product_id`, `sku`, `name`, `category_id`, `price_minor`, `tax_class`, `is_active` |
| `marts.metrics_daily` | `metric_date`, `orders_count`, `gross_minor`, `tax_minor`, `refunds_minor`, `net_minor`, `currency`, `updated_at` |

`data_as_of` is `MAX(metric_date)` from `metrics_daily`.

The API queries include a date predicate, a currency predicate, a parameterised
`LIMIT`, a 5 s timeout, and `MaximumBytesBilled`. Changing a query without those
rails is a review blocker.

## Verification

```sh
# Local/CI: deterministic mock, no GCP project.
ANALYTICS_MODE=mock DATASYNC_MODE=mock go test ./test/integration/...

# Contract only.
PROVIDER=bigquery go test ./test/contract/ -run TestBigQuery

# Real sandbox: gated, EXTERNAL until the project and datasets exist.
BIGQUERY_SANDBOX=1 go test ./test/contract/ -run TestBigQuerySandbox
```
