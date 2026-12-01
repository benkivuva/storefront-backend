package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// TaxInvoiceRepo persists the durable tax-invoice state machine. MarkIssued
// and MarkFailed update the owning order's etims_status projection in the same
// transaction as the invoice, so the two can never disagree after a crash.
type TaxInvoiceRepo struct {
	pool *pgxpool.Pool
}

func NewTaxInvoiceRepo(pool *pgxpool.Pool) *TaxInvoiceRepo {
	return &TaxInvoiceRepo{pool: pool}
}

const taxInvoiceColumns = `id, invoice_number, order_id, coalesce(refund_id, '00000000-0000-0000-0000-000000000000'::uuid),
kind, status, currency, amount_minor, tax_minor,
coalesce(provider_ref, ''), coalesce(provider_invoice_number, ''),
coalesce(receipt_signature, ''), coalesce(qr_payload, ''),
attempts, coalesce(next_attempt_at, 'epoch'::timestamptz), coalesce(last_error, ''),
coalesce(request_payload, 'null'::jsonb), coalesce(response_payload, 'null'::jsonb),
coalesce(issued_at, 'epoch'::timestamptz), created_at, updated_at`

func (r *TaxInvoiceRepo) Create(ctx context.Context, inv *domain.TaxInvoice) error {
	var refundID any
	if !inv.RefundID.IsZero() {
		refundID = toUUID(inv.RefundID)
	}
	err := r.pool.QueryRow(ctx, `
INSERT INTO tax_invoices (
id, order_id, refund_id, kind, status, currency, amount_minor, tax_minor,
attempts, next_attempt_at, last_error, request_payload, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
RETURNING invoice_number`,
		toUUID(inv.ID), toUUID(inv.OrderID), refundID, string(inv.Kind), string(inv.Status),
		inv.Currency, inv.AmountMinor, inv.TaxMinor, inv.Attempts, nullableTime(inv.NextAttemptAt),
		nullString(inv.LastError), nullJSON(inv.RequestPayload), inv.CreatedAt, inv.UpdatedAt).Scan(&inv.InvoiceNumber)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.ErrConflict
		}
		return fmt.Errorf("tax invoice create: %w", err)
	}
	return nil
}

func (r *TaxInvoiceRepo) GetByID(ctx context.Context, id domain.ID) (*domain.TaxInvoice, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+taxInvoiceColumns+` FROM tax_invoices WHERE id = $1`, toUUID(id))
	return scanTaxInvoice(row)
}

func (r *TaxInvoiceRepo) GetByOrderKind(ctx context.Context, orderID domain.ID, kind domain.TaxInvoiceKind) (*domain.TaxInvoice, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+taxInvoiceColumns+`
FROM tax_invoices WHERE order_id = $1 AND kind = $2 ORDER BY created_at DESC LIMIT 1`,
		toUUID(orderID), string(kind))
	return scanTaxInvoice(row)
}

func (r *TaxInvoiceRepo) GetByRefund(ctx context.Context, refundID domain.ID) (*domain.TaxInvoice, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+taxInvoiceColumns+`
FROM tax_invoices WHERE refund_id = $1 AND kind = 'CREDIT_NOTE' LIMIT 1`, toUUID(refundID))
	return scanTaxInvoice(row)
}

func (r *TaxInvoiceRepo) List(ctx context.Context, filter domain.TaxInvoiceFilter, limit int, cursor time.Time) ([]*domain.TaxInvoice, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{limit}
	where := ""
	if filter.Status != "" {
		args = append(args, string(filter.Status))
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if filter.Kind != "" {
		args = append(args, string(filter.Kind))
		where += fmt.Sprintf(" AND kind = $%d", len(args))
	}
	if !filter.OrderID.IsZero() {
		args = append(args, toUUID(filter.OrderID))
		where += fmt.Sprintf(" AND order_id = $%d", len(args))
	}
	if !cursor.IsZero() {
		args = append(args, cursor)
		where += fmt.Sprintf(" AND created_at < $%d", len(args))
	}
	rows, err := r.pool.Query(ctx, `SELECT `+taxInvoiceColumns+`
FROM tax_invoices WHERE true`+where+` ORDER BY created_at DESC, id DESC LIMIT $1`, args...)
	if err != nil {
		return nil, fmt.Errorf("tax invoice list: %w", err)
	}
	defer rows.Close()

	var out []*domain.TaxInvoice
	for rows.Next() {
		inv, err := scanTaxInvoice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// ClaimDue takes a short lease on due rows so two retry workers do not submit
// the same invoice concurrently. FOR UPDATE SKIP LOCKED makes the claim safe.
func (r *TaxInvoiceRepo) ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*domain.TaxInvoice, error) {
	if limit <= 0 {
		limit = 25
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("tax invoice claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `SELECT `+taxInvoiceColumns+`
FROM tax_invoices
WHERE status IN ('PENDING','PAUSED') AND (next_attempt_at IS NULL OR next_attempt_at <= $1)
ORDER BY coalesce(next_attempt_at, created_at) ASC
LIMIT $2 FOR UPDATE SKIP LOCKED`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("tax invoice claim select: %w", err)
	}
	var out []*domain.TaxInvoice
	for rows.Next() {
		inv, err := scanTaxInvoice(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, inv)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("tax invoice claim iterate: %w", err)
	}

	leaseUntil := now.Add(lease)
	for _, inv := range out {
		if _, err := tx.Exec(ctx, `UPDATE tax_invoices SET next_attempt_at = $2, updated_at = $3 WHERE id = $1`,
			toUUID(inv.ID), leaseUntil, now); err != nil {
			return nil, fmt.Errorf("tax invoice claim lease: %w", err)
		}
		inv.NextAttemptAt = leaseUntil
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("tax invoice claim commit: %w", err)
	}
	return out, nil
}

func (r *TaxInvoiceRepo) MarkIssued(ctx context.Context, inv *domain.TaxInvoice) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tax invoice issue tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
UPDATE tax_invoices SET status = 'ISSUED', provider_ref = $2, provider_invoice_number = $3,
receipt_signature = $4, qr_payload = $5, response_payload = $6, issued_at = $7,
next_attempt_at = NULL, last_error = NULL, updated_at = $8
WHERE id = $1`,
		toUUID(inv.ID), nullString(inv.ProviderRef), nullString(inv.ProviderInvoiceNumber),
		nullString(inv.ReceiptSignature), nullString(inv.QRPayload), nullJSON(inv.ResponsePayload),
		nullableTime(inv.IssuedAt), inv.UpdatedAt); err != nil {
		return fmt.Errorf("tax invoice mark issued: %w", err)
	}

	if inv.Kind == domain.TaxInvoiceSale {
		if _, err := tx.Exec(ctx, `UPDATE orders SET etims_status = 'ISSUED', updated_at = $2 WHERE id = $1`,
			toUUID(inv.OrderID), inv.UpdatedAt); err != nil {
			return fmt.Errorf("order etims issued: %w", err)
		}
	} else {
		// A full refund leaves the order REFUNDED; mark the whole sale as
		// credit-noted. A partial refund leaves the sale partly effective.
		if _, err := tx.Exec(ctx, `
UPDATE orders SET etims_status = 'CREDIT_NOTED', updated_at = $2
WHERE id = $1 AND status = 'REFUNDED'`, toUUID(inv.OrderID), inv.UpdatedAt); err != nil {
			return fmt.Errorf("order etims credit noted: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (r *TaxInvoiceRepo) MarkFailed(ctx context.Context, inv *domain.TaxInvoice) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tax invoice fail tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
UPDATE tax_invoices SET status = 'FAILED', last_error = $2, next_attempt_at = NULL, updated_at = $3
WHERE id = $1`, toUUID(inv.ID), nullString(inv.LastError), inv.UpdatedAt); err != nil {
		return fmt.Errorf("tax invoice mark failed: %w", err)
	}
	if inv.Kind == domain.TaxInvoiceSale {
		if _, err := tx.Exec(ctx, `UPDATE orders SET etims_status = 'FAILED', updated_at = $2 WHERE id = $1`,
			toUUID(inv.OrderID), inv.UpdatedAt); err != nil {
			return fmt.Errorf("order etims failed: %w", err)
		}
		// A credit note cannot be valid without its sale invoice. Fail any
		// waiting credit note now with an actionable error instead of leaving
		// it PENDING forever.
		if _, err := tx.Exec(ctx, `
UPDATE tax_invoices SET status = 'FAILED', next_attempt_at = NULL,
last_error = 'SALE_INVOICE_FAILED: retry the sale invoice before the credit note',
updated_at = $2
WHERE order_id = $1 AND kind = 'CREDIT_NOTE' AND status = 'PENDING'`,
			toUUID(inv.OrderID), inv.UpdatedAt); err != nil {
			return fmt.Errorf("fail dependent credit notes: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (r *TaxInvoiceRepo) ScheduleRetry(ctx context.Context, inv *domain.TaxInvoice) error {
	_, err := r.pool.Exec(ctx, `
UPDATE tax_invoices SET attempts = $2, next_attempt_at = $3, last_error = $4, updated_at = $5
WHERE id = $1`, toUUID(inv.ID), inv.Attempts, nullableTime(inv.NextAttemptAt),
		nullString(inv.LastError), inv.UpdatedAt)
	if err != nil {
		return fmt.Errorf("tax invoice schedule retry: %w", err)
	}
	return nil
}

func (r *TaxInvoiceRepo) Defer(ctx context.Context, inv *domain.TaxInvoice, next time.Time, reason string) error {
	_, err := r.pool.Exec(ctx, `
UPDATE tax_invoices SET next_attempt_at = $2, last_error = $3, updated_at = $4
WHERE id = $1 AND status = 'PENDING'`,
		toUUID(inv.ID), next, nullString(reason), inv.UpdatedAt)
	if err != nil {
		return fmt.Errorf("tax invoice defer: %w", err)
	}
	return nil
}

func (r *TaxInvoiceRepo) Pause(ctx context.Context, inv *domain.TaxInvoice) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tax invoice pause tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
UPDATE tax_invoices SET status = 'PAUSED', attempts = $2, next_attempt_at = $3,
last_error = $4, updated_at = $5 WHERE id = $1`,
		toUUID(inv.ID), inv.Attempts, nullableTime(inv.NextAttemptAt),
		nullString(inv.LastError), inv.UpdatedAt); err != nil {
		return fmt.Errorf("tax invoice pause: %w", err)
	}
	if inv.Kind == domain.TaxInvoiceSale {
		if _, err := tx.Exec(ctx, `UPDATE orders SET etims_status = 'PAUSED', updated_at = $2 WHERE id = $1`,
			toUUID(inv.OrderID), inv.UpdatedAt); err != nil {
			return fmt.Errorf("order etims paused: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (r *TaxInvoiceRepo) ResetForRetry(ctx context.Context, inv *domain.TaxInvoice) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tax invoice reset tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
UPDATE tax_invoices SET status = 'PENDING', attempts = 0, next_attempt_at = $2,
last_error = NULL, updated_at = $3 WHERE id = $1`, toUUID(inv.ID), inv.NextAttemptAt, inv.UpdatedAt); err != nil {
		return fmt.Errorf("tax invoice reset: %w", err)
	}
	if inv.Kind == domain.TaxInvoiceSale {
		if _, err := tx.Exec(ctx, `UPDATE orders SET etims_status = 'PENDING', updated_at = $2 WHERE id = $1`,
			toUUID(inv.OrderID), inv.UpdatedAt); err != nil {
			return fmt.Errorf("order etims reset: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (r *TaxInvoiceRepo) OldestOpen(ctx context.Context) (time.Time, error) {
	var oldest *time.Time
	err := r.pool.QueryRow(ctx, `
SELECT min(coalesce(next_attempt_at, created_at)) FROM tax_invoices
WHERE status IN ('PENDING','PAUSED')`).Scan(&oldest)
	if err != nil {
		return time.Time{}, fmt.Errorf("tax invoice oldest open: %w", err)
	}
	if oldest == nil {
		return time.Time{}, nil
	}
	return *oldest, nil
}

func (r *TaxInvoiceRepo) SumActiveCreditNotesByOrder(ctx context.Context, orderID domain.ID) (int64, error) {
	var total int64
	err := r.pool.QueryRow(ctx, `
SELECT coalesce(sum(amount_minor), 0) FROM tax_invoices
WHERE order_id = $1 AND kind = 'CREDIT_NOTE' AND status IN ('PENDING','PAUSED','ISSUED')`,
		toUUID(orderID)).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("sum credit notes: %w", err)
	}
	return total, nil
}

func (r *TaxInvoiceRepo) ListPaidOrdersMissingSale(ctx context.Context, from, to time.Time, limit int) ([]domain.ID, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.pool.Query(ctx, `
SELECT o.id FROM orders o
WHERE o.status IN ('PAID','FULFILLING','SHIPPED','DELIVERED','REFUND_PENDING','REFUNDED')
  AND o.created_at >= $1 AND o.created_at < $2
  AND NOT EXISTS (
    SELECT 1 FROM tax_invoices t WHERE t.order_id = o.id AND t.kind = 'SALE'
  )
ORDER BY o.created_at ASC LIMIT $3`, from, to, limit)
	if err != nil {
		return nil, fmt.Errorf("list orders missing sale invoice: %w", err)
	}
	defer rows.Close()
	var out []domain.ID
	for rows.Next() {
		var raw [16]byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, domain.ID(raw))
	}
	return out, rows.Err()
}

func (r *TaxInvoiceRepo) ListSucceededRefundsMissingCreditNote(ctx context.Context, from, to time.Time, limit int) ([]domain.ID, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.pool.Query(ctx, `
SELECT r.id FROM refunds r
WHERE r.status = 'SUCCEEDED' AND r.created_at >= $1 AND r.created_at < $2
  AND NOT EXISTS (
    SELECT 1 FROM tax_invoices t WHERE t.refund_id = r.id AND t.kind = 'CREDIT_NOTE'
  )
ORDER BY r.created_at ASC LIMIT $3`, from, to, limit)
	if err != nil {
		return nil, fmt.Errorf("list refunds missing credit note: %w", err)
	}
	defer rows.Close()
	var out []domain.ID
	for rows.Next() {
		var raw [16]byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, domain.ID(raw))
	}
	return out, rows.Err()
}

func scanTaxInvoice(row pgx.Row) (*domain.TaxInvoice, error) {
	var inv domain.TaxInvoice
	var kind, status, currency string
	var nextAttempt, issuedAt time.Time
	err := row.Scan(
		(*[16]byte)(&inv.ID), &inv.InvoiceNumber, (*[16]byte)(&inv.OrderID), (*[16]byte)(&inv.RefundID),
		&kind, &status, &currency, &inv.AmountMinor, &inv.TaxMinor,
		&inv.ProviderRef, &inv.ProviderInvoiceNumber, &inv.ReceiptSignature, &inv.QRPayload,
		&inv.Attempts, &nextAttempt, &inv.LastError,
		&inv.RequestPayload, &inv.ResponsePayload, &issuedAt, &inv.CreatedAt, &inv.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("scan tax invoice: %w", err)
	}
	inv.Kind = domain.TaxInvoiceKind(kind)
	inv.Status = domain.TaxInvoiceStatus(status)
	inv.Currency = currency
	if !nextAttempt.IsZero() && nextAttempt.Unix() > 0 {
		inv.NextAttemptAt = nextAttempt
	}
	if !issuedAt.IsZero() && issuedAt.Unix() > 0 {
		inv.IssuedAt = issuedAt
	}
	return domain.RehydrateTaxInvoice(inv)
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func nullJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}
