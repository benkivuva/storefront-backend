-- Sprint 8: durable tax invoice state machine.
--
-- All changes are additive. The item-code column is added but intentionally
-- NOT backfilled here: products.etims_item_code has no history, so the code
-- valid at a historical sale time is unknowable. Backfilling from the current
-- product would silently stamp a possibly wrong code on old orders. The
-- explicit `cmd/backfill-etims -item-codes` path handles that decision after
-- Finance approval; until then a missing code is an actionable FAILED invoice.

CREATE SEQUENCE IF NOT EXISTS tax_invoice_number_seq START WITH 1 INCREMENT BY 1;

ALTER TABLE order_items
  ADD COLUMN IF NOT EXISTS etims_item_code TEXT;

CREATE TABLE IF NOT EXISTS tax_invoices (
  id UUID PRIMARY KEY,
  invoice_number BIGINT NOT NULL DEFAULT nextval('tax_invoice_number_seq'),
  order_id UUID NOT NULL REFERENCES orders(id),
  refund_id UUID REFERENCES refunds(id),
  kind TEXT NOT NULL CHECK (kind IN ('SALE','CREDIT_NOTE')),
  status TEXT NOT NULL DEFAULT 'PENDING'
    CHECK (status IN ('PENDING','ISSUED','FAILED','PAUSED')),
  currency CHAR(3) NOT NULL DEFAULT 'KES',
  amount_minor BIGINT NOT NULL,
  tax_minor BIGINT NOT NULL DEFAULT 0,
  provider_ref TEXT,
  provider_invoice_number TEXT,
  receipt_signature TEXT,
  qr_payload TEXT,
  attempts INT NOT NULL DEFAULT 0,
  next_attempt_at TIMESTAMPTZ,
  last_error TEXT,
  request_payload JSONB,
  response_payload JSONB,
  issued_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT tax_invoices_kind_refund_check CHECK (
    (kind = 'SALE' AND refund_id IS NULL) OR
    (kind = 'CREDIT_NOTE' AND refund_id IS NOT NULL)
  ),
  CONSTRAINT tax_invoices_amount_check CHECK (amount_minor >= 0 AND tax_minor >= 0)
);

COMMENT ON COLUMN tax_invoices.amount_minor IS
  'Gross amount in minor units, VAT-inclusive. For SALE this equals orders.total_minor (items + delivery); for CREDIT_NOTE it equals refunds.amount_minor. Never net of tax.';
COMMENT ON COLUMN tax_invoices.tax_minor IS
  'VAT contained in amount_minor, in minor units. Not added on top of amount_minor.';
COMMENT ON COLUMN tax_invoices.invoice_number IS
  'Internal sequence number reused across provider retries so a timeout cannot create a second statutory invoice.';
COMMENT ON COLUMN orders.etims_status IS
  'Projection of the tax invoice state machine: NOT_REQUIRED, PENDING, ISSUED, FAILED, PAUSED, CREDIT_NOTED.';

CREATE UNIQUE INDEX IF NOT EXISTS tax_invoices_number_uniq
  ON tax_invoices (invoice_number);

CREATE UNIQUE INDEX IF NOT EXISTS tax_invoices_sale_per_order
  ON tax_invoices (order_id) WHERE kind = 'SALE';

CREATE UNIQUE INDEX IF NOT EXISTS tax_invoices_credit_note_per_refund
  ON tax_invoices (refund_id) WHERE kind = 'CREDIT_NOTE';

CREATE INDEX IF NOT EXISTS tax_invoices_due_idx
  ON tax_invoices (next_attempt_at, created_at)
  WHERE status IN ('PENDING','PAUSED');

CREATE INDEX IF NOT EXISTS tax_invoices_order_idx
  ON tax_invoices (order_id, created_at DESC);

CREATE INDEX IF NOT EXISTS tax_invoices_status_created_idx
  ON tax_invoices (status, created_at DESC);

CREATE INDEX IF NOT EXISTS orders_etims_status_idx
  ON orders (etims_status) WHERE etims_status <> 'NOT_REQUIRED';

-- The column is plain TEXT today. NOT VALID enforces the vocabulary for every
-- new or updated row without failing the migration if an unexpected legacy
-- value exists. Finance can run VALIDATE CONSTRAINT after reviewing the table.
ALTER TABLE orders
  ADD CONSTRAINT orders_etims_status_check
  CHECK (etims_status IN ('NOT_REQUIRED','PENDING','ISSUED','FAILED','PAUSED','CREDIT_NOTED'))
  NOT VALID;
