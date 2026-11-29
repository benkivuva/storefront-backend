DROP INDEX IF EXISTS refunds_order_idx;
DROP INDEX IF EXISTS refunds_payment_status_idx;
DROP INDEX IF EXISTS refunds_payment_idempotency;

ALTER TABLE refunds DROP CONSTRAINT IF EXISTS refunds_status_check;

ALTER TABLE refunds
  DROP COLUMN IF EXISTS updated_at,
  DROP COLUMN IF EXISTS failure_reason,
  DROP COLUMN IF EXISTS requested_by,
  DROP COLUMN IF EXISTS idempotency_key,
  DROP COLUMN IF EXISTS currency,
  DROP COLUMN IF EXISTS order_id;
