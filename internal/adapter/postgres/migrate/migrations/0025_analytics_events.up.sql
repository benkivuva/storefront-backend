-- Sprint 8: durable analytics spool.
--
-- The Redis consumer writes here and acknowledges immediately; the loader
-- batches to BigQuery later. This keeps warehouse latency and outages out of
-- the consumer path. Loaded rows are retained for DATASYNC_RETENTION and then
-- deleted by the cleanup worker. Unloaded and dead rows are never deleted
-- automatically.

CREATE TABLE IF NOT EXISTS analytics_events (
  event_id UUID PRIMARY KEY,
  event_type TEXT NOT NULL,
  schema_version INT NOT NULL DEFAULT 1,
  aggregate_type TEXT NOT NULL,
  aggregate_id UUID NOT NULL,
  occurred_at TIMESTAMPTZ NOT NULL,
  payload JSONB NOT NULL,
  loaded_at TIMESTAMPTZ,
  dead_at TIMESTAMPTZ,
  load_batch_id UUID,
  attempts INT NOT NULL DEFAULT 0,
  next_attempt_at TIMESTAMPTZ,
  last_error TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT analytics_events_terminal_check CHECK (
    NOT (loaded_at IS NOT NULL AND dead_at IS NOT NULL)
  )
);

CREATE INDEX IF NOT EXISTS analytics_events_pending_idx
  ON analytics_events (next_attempt_at, occurred_at)
  WHERE loaded_at IS NULL AND dead_at IS NULL;

CREATE INDEX IF NOT EXISTS analytics_events_loaded_idx
  ON analytics_events (loaded_at)
  WHERE loaded_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS analytics_events_dead_idx
  ON analytics_events (dead_at)
  WHERE dead_at IS NOT NULL;
