CREATE INDEX payments_status_updated_idx ON payments (status, updated_at);

CREATE TABLE reconciliation_runs (
  id UUID PRIMARY KEY,
  provider TEXT NOT NULL,
  window_start TIMESTAMPTZ NOT NULL,
  window_end TIMESTAMPTZ NOT NULL,
  matched_count INT NOT NULL,
  missing_count INT NOT NULL,
  drift_minor BIGINT NOT NULL,
  details JSONB,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX reconciliation_runs_provider_created_idx
  ON reconciliation_runs (provider, created_at DESC);
