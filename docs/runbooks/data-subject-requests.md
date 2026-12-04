# Data-subject requests

This runbook covers access (export) and erasure (anonymisation) requests.
Only an administrator may run either procedure, and every action is audited.

## Before you start

1. Verify the requester's identity independently of the account's email
   address. For a customer, ask for the order number plus the last four digits
   of the payment reference; do not accept a request that only knows the email.
2. Confirm the requester is the account holder (`user_id`) or an authorised
   representative. Record the ticket number.
3. Check for a legal hold. Finance, Tax, or Legal may place a hold during a
   dispute, refund investigation, KRA audit, or chargeback. If a hold exists,
   do not anonymise; export only and attach the export to the ticket.
4. Never run these commands from a shared shell without masking the response.
   The export contains personal data.

## Export

```bash
curl -sS \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Accept: application/json" \
  "https://storefront.example.com/api/v1/admin/users/$USER_ID/export" \
  > "dsar-$TICKET.json"
```

The response contains:

| Included | Not included |
| --- | --- |
| Profile fields (email, name, phone, role, timestamps) | Password hash |
| Addresses | Refresh tokens and session data |
| Order headers and line snapshots | Payment provider payloads / raw webhook bodies |
| Payment references, methods, amounts, statuses | Webhook secrets and signatures |
| Refunds and reasons | Audit-log rows |
| Tax-invoice references, amounts, and statuses | BigQuery raw events |

Deliver the file over the approved secure channel, then delete the local copy.
The endpoint sends `Cache-Control: no-store`; do not proxy-cache it.

## Anonymise

Anonymisation is irreversible. Confirm the ticket, identity check, and absence
of a legal hold before running it.

```bash
curl -sS -X POST \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Idempotency-Key: dsar-$TICKET" \
  "https://storefront.example.com/api/v1/admin/users/$USER_ID/anonymise"
```

What changes, in one database transaction:

- `users.email` becomes `anon+<user-id>@invalid`.
- `users.name` becomes `Anonymised`; the phone number and email-verification
  timestamp are cleared; the account is deactivated.
- The password hash is rotated to a hash of a random, discarded value.
- Addresses are deleted; orders keep their line snapshots and amounts but no
  longer reference an address.
- Refresh tokens are revoked; password-reset and email-verification tokens are
  deleted.
- One `audit_log` row records actor, action `user_anonymised`, target, IP, and
  timestamp. It contains no PII.

Orders, payments, refunds, and tax invoices are retained for financial and
statutory records. This is intentional: erasing them would destroy tax
evidence and break reconciliation.

A retry with the same `Idempotency-Key` returns the first response. A retry
without a key is safe too: the service detects the already-anonymised email and
returns `anonymised: false` without writing a second audit row.

## After the request

1. Attach the ticket number and the anonymise response to the ticket. Do not
   attach the export itself.
2. Confirm the account can no longer authenticate.
3. If a legal hold was the reason for refusal, record that decision in the
   ticket and notify the requester using the approved template.
4. Retention: anonymised order and tax records follow the standard retention
   windows; do not delete them manually.
