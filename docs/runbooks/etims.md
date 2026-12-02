# Runbook: eTIMS

## Symptoms

- `etims_backlog_age_seconds` above 30 minutes (warning) or 2 hours (critical).
- `etims_invoice_total{status="FAILED"}` spiking.
- `etims_last_success_timestamp` older than 24 hours.
- Admin queue has `PENDING` invoices with a `next_attempt_at` far in the past.

## Triage

1. **Is KRA reachable?** Check the `oscu` adapter logs and the eTIMS status page.
   A timeout, 429, or 5xx is transient. Do nothing; the retry worker owns it.
2. **Is the backlog growing or draining?** Query:

   ```sql
   SELECT status, count(*), min(next_attempt_at), max(updated_at)
   FROM tax_invoices
   GROUP BY status;
   ```

3. **Are invoices failing permanently?** Inspect `last_error`:

   ```sql
   SELECT id, order_id, kind, attempts, last_error
   FROM tax_invoices
   WHERE status = 'FAILED'
   ORDER BY updated_at DESC
   LIMIT 50;
   ```

   `ITEM_CODE_MISSING` means the product had no eTIMS code at checkout. Fix
   `products.etims_item_code`, then retry the invoice.

## Manual retry

```sh
curl -X POST "$API/api/v1/admin/tax-invoices/$ID/retry" \
  -H "Authorization: Bearer $ADMIN_TOKEN"
```

A `FAILED` invoice is reset to `PENDING`, attempts to 0, and audited. `ISSUED`
returns `409 TAX_INVOICE_ALREADY_ISSUED`; `PENDING` returns `202` without
resetting the backoff.

## Outage

If KRA is down for an extended period:

1. Leave `PENDING` rows alone. They are safe: checkout is not blocked.
2. Confirm the backlog alert is firing and the dashboard is green for payments.
3. Do **not** manually flip invoices to `ISSUED`; that is a statutory record.
4. When KRA recovers, the retry worker drains the backlog automatically.

## Invoice-number collision

The invoice number comes from a Postgres sequence and is reused across retries.
If KRA reports a duplicate:

1. The service calls `Status` with the original reference and adopts the issued
   invoice if it exists.
2. If adoption fails, capture the KRA error and the internal `invoice_number`,
   then escalate to Finance/Tax. Do not issue a second invoice with a new
   number for the same order.

## Credit notes

- A credit note waits for its sale invoice. `PENDING` with a future
  `next_attempt_at` is normal.
- A full refund sets `orders.etims_status=CREDIT_NOTED`.
- A partial refund leaves it `ISSUED`.
- `PAUSED` means the credit cannot be allocated (for example, the refund exceeds
  the sale). Investigate before retrying.
