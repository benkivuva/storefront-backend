ALTER TABLE orders DROP CONSTRAINT IF EXISTS orders_etims_status_check;

DROP TABLE IF EXISTS tax_invoices;
DROP SEQUENCE IF EXISTS tax_invoice_number_seq;

ALTER TABLE order_items
  DROP COLUMN IF EXISTS etims_item_code;
