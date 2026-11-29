-- JSONB cannot store a malformed body. Keep the exact bytes for forensic
-- review while preserving raw_body as valid JSON for existing queries.
ALTER TABLE payment_webhook_events ADD COLUMN raw_body_text TEXT;
