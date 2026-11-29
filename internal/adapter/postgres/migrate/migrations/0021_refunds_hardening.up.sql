ALTER TABLE refunds
  ADD COLUMN order_id UUID REFERENCES orders(id),
  ADD COLUMN currency CHAR(3) NOT NULL DEFAULT 'KES',
  ADD COLUMN idempotency_key TEXT,
  ADD COLUMN requested_by UUID REFERENCES users(id),
  ADD COLUMN failure_reason TEXT,
  ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE refunds
  ADD CONSTRAINT refunds_status_check
  CHECK (status IN ('REQUESTED','PENDING','SUCCEEDED','FAILED'));

CREATE UNIQUE INDEX refunds_payment_idempotency
  ON refunds (payment_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;

CREATE INDEX refunds_payment_status_idx ON refunds (payment_id, status);
CREATE INDEX refunds_order_idx ON refunds (order_id);
