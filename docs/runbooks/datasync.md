# Runbook: datasync

## Symptoms

- `datasync_lag_seconds` above 10 minutes.
- `datasync_unloaded_events` above 10,000 or oldest row older than 30 minutes.
- `datasync_load_failures_total` rising.

## Triage

1. **Is the consumer keeping up?** Compare the Redis stream length with the
   spool:

   ```sh
   redis-cli XLEN events:order
   ```

   ```sql
   SELECT count(*) FROM analytics_events WHERE loaded_at IS NULL AND dead_at IS NULL;
   ```

   A growing stream but a flat spool means the consumer is down or its group is
   not being read.

2. **Is BigQuery rejecting loads?** Read the loader logs. Common causes:
   - Missing `dataEditor` on `raw` (IAM).
   - The `raw.storefront_events` table does not exist in `live` mode
     (`CreateNever` is intentional).
   - A schema mismatch after a contract change.
   - Quota or billing disabled on the project.

3. **Are rows dead?** Dead rows have `dead_at` set and are not retried
   automatically:

   ```sql
   SELECT event_type, count(*), min(dead_at), max(last_error)
   FROM analytics_events
   WHERE dead_at IS NOT NULL
   GROUP BY event_type;
   ```

## Recovery

### Loader backlog

Fix the cause (IAM, quota, schema), then let the loader drain. Do not delete
unloaded rows.

### Dead rows

Reset a bounded window after the cause is fixed:

```sh
go run ./cmd/worker datasync-retry \
  --from=2026-12-01T00:00:00Z --to=2026-12-01T06:00:00Z
```

The command clears `dead_at`, resets attempts, and makes the rows due now.

### Consumer is down

Restart `worker consumer-datasync`. The consumer group resumes from its last
acknowledged message. Duplicate delivery is safe: `Enqueue` is idempotent on
`event_id`.

### Lost Redis stream

Replay the outbox for the window:

```sh
go run ./cmd/worker replay --from=... --to=...
```

Replayed events re-spool without duplicating, because the spool is keyed by
`event_id`.

## Retention

`worker cleanup` runs five bounded retention jobs plus the analytics spool
cleanup. Every job deletes in `RETENTION_BATCH_SIZE` (default 1000) batches and
stops after `RETENTION_MAX_BATCHES` (default 100), so a large backlog is drained
over several nights instead of one long transaction.

| Variable | Default | Table / predicate |
| --- | --- | --- |
| `RETENTION_OUTBOX` | `168h` | `outbox_events`, published only |
| `RETENTION_PROCESSED_EVENTS` | `336h` | `processed_events` |
| `RETENTION_WEBHOOK_EVENTS` | `2160h` | `payment_webhook_events`, processed only |
| `RETENTION_IDEMPOTENCY` | `48h` | `idempotency_keys` |
| `RETENTION_REFRESH_TOKENS` | `720h` | `refresh_tokens`, expired or revoked only |
| `RETENTION_BATCH_SIZE` | `1000` | Rows per delete |
| `RETENTION_MAX_BATCHES` | `100` | Per-run cap per table |

The analytics spool still uses `DATASYNC_RETENTION` (default 30 days) and
deletes loaded rows only. Unpublished outbox rows, unloaded/dead spool rows,
and open tax invoices are never deleted. Alert on a stale
`retention_last_success_timestamp` or rising `retention_failures_total`.

If the spool grows unexpectedly, check the loader before changing retention.

## Schema drift

The raw contract is additive. A new field in a projection is safe for BigQuery
JSON; a changed type is not. Update
`docs/analytics/bigquery-setup.md`, the contract test, and the dbt models in the
same change. Never rename or remove a raw column without a migration plan.
