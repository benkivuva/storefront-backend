# Runbook: analytics API

## Symptoms

- `503 ANALYTICS_UNAVAILABLE` on `/api/v1/admin/analytics/*`.
- `analytics_circuit_state == 2`.
- `analytics_bytes_billed_total` rising faster than expected.
- `analytics_data_age_seconds` above 48 hours.

## 503 / circuit open

1. Read the handler log for the underlying BigQuery error.
2. `analytics_circuit_state{endpoint}` is `2` while open. The breaker opens
   after `ANALYTICS_CIRCUIT_FAILURES` consecutive failures and probes after
   `ANALYTICS_CIRCUIT_COOLDOWN`.
3. Check IAM: the API service account needs `dataViewer` on `marts` and
   `jobUser` on the project.
4. Check that the `marts` tables exist and that the query location matches
   `BIGQUERY_LOCATION`.
5. Do not disable the breaker or the byte cap as a fix. Fix the dependency.

In `ANALYTICS_MODE=mock`, a 503 means the mock reader was scripted to fail in a
test, not a production problem.

## Cost

- Every query sets `MaximumBytesBilled` (`BIGQUERY_MAX_BYTES_BILLED`).
- The range whitelist is `1d, 7d, 30d, 90d`; arbitrary ranges are rejected.
- Results are cached in Redis for `ANALYTICS_CACHE_TTL` (5 minutes).
- If cost spikes, check for a query that lost its date predicate or its cache
  key. The SQL-builder test enforces the predicate.
- Lower the cap or the allowed ranges only with Finance/SRE agreement; a lower
  cap makes queries fail rather than silently truncate.

## Stale data

`data_as_of` is `MAX(metric_date)` from `marts.metrics_daily`.

1. Check the last successful datasync load and the dbt run schedule.
2. If raw is current but marts are not, the dbt job is the problem.
3. If raw is behind, follow `docs/runbooks/datasync.md`.
4. Never substitute live Postgres data for a stale mart: the endpoint must
   report the warehouse watermark honestly.

## Cache

The cache fails open. If Redis is down, queries still reach BigQuery and the
response has `cached=false`. Monitor the latency and cost impact before
restarting Redis.

## Multi-currency

v1 filters every query by `ANALYTICS_CURRENCY` (default `KES`). A second
currency is a new feature, not a config change: the responses and dbt models
assume one currency per deployment.
