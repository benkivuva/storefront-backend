package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type RefundRepo struct {
	pool *pgxpool.Pool
}

func NewRefundRepo(pool *pgxpool.Pool) *RefundRepo {
	return &RefundRepo{pool: pool}
}

const refundColumns = `id, payment_id, order_id, amount_minor, currency, status,
coalesce(provider_ref, ''), coalesce(reason, ''), coalesce(requested_by, '00000000-0000-0000-0000-000000000000'::uuid),
coalesce(idempotency_key, ''), coalesce(failure_reason, ''), created_at, updated_at`

// Reserve serialises refund reservations on the payment row. The row lock is
// held only for the balance check and insert, never across the provider call.
func (r *RefundRepo) Reserve(ctx context.Context, refund *domain.Refund) (int64, int64, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("refund reserve tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var captured int64
	var currency string
	err = tx.QueryRow(ctx, `
SELECT amount_minor, currency FROM payments WHERE id = $1 FOR UPDATE`,
		toUUID(refund.PaymentID())).Scan(&captured, &currency)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, domain.ErrNotFound
	}
	if err != nil {
		return 0, 0, fmt.Errorf("refund reserve lock payment: %w", err)
	}
	if currency != refund.Currency() {
		return 0, 0, domain.ErrCurrencyMismatch
	}

	var active int64
	if err := tx.QueryRow(ctx, `
SELECT COALESCE(SUM(amount_minor), 0) FROM refunds
WHERE payment_id = $1 AND status IN ('REQUESTED','PENDING','SUCCEEDED')`,
		toUUID(refund.PaymentID())).Scan(&active); err != nil {
		return 0, 0, fmt.Errorf("refund reserve sum: %w", err)
	}
	if active+refund.AmountMinor() > captured {
		return 0, 0, domain.ErrRefundExceedsPayment
	}

	var requestedBy any
	if !refund.RequestedBy().IsZero() {
		requestedBy = toUUID(refund.RequestedBy())
	}
	_, err = tx.Exec(ctx, `
INSERT INTO refunds (
id, payment_id, order_id, amount_minor, currency, status, provider_ref, reason,
requested_by, idempotency_key, failure_reason, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		toUUID(refund.ID()), toUUID(refund.PaymentID()), toUUID(refund.OrderID()),
		refund.AmountMinor(), refund.Currency(), string(refund.Status()),
		nullString(refund.ProviderRef()), nullString(refund.Reason()),
		requestedBy, nullString(refund.IdempotencyKey()), nullString(refund.FailureReason()),
		refund.CreatedAt(), refund.UpdatedAt())
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return 0, 0, domain.ErrConflict
		}
		return 0, 0, fmt.Errorf("refund insert: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, fmt.Errorf("refund reserve commit: %w", err)
	}
	return captured, active + refund.AmountMinor(), nil
}

func (r *RefundRepo) GetByID(ctx context.Context, id domain.ID) (*domain.Refund, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+refundColumns+` FROM refunds WHERE id = $1`, toUUID(id))
	return scanRefund(row)
}

func (r *RefundRepo) GetByIdempotencyKey(ctx context.Context, paymentID domain.ID, key string) (*domain.Refund, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+refundColumns+` FROM refunds WHERE payment_id = $1 AND idempotency_key = $2`,
		toUUID(paymentID), key)
	return scanRefund(row)
}

func (r *RefundRepo) ListByOrder(ctx context.Context, orderID domain.ID) ([]*domain.Refund, error) {
	return r.list(ctx, `SELECT `+refundColumns+` FROM refunds WHERE order_id = $1 ORDER BY created_at ASC`, toUUID(orderID))
}

func (r *RefundRepo) ListByPayment(ctx context.Context, paymentID domain.ID) ([]*domain.Refund, error) {
	return r.list(ctx, `SELECT `+refundColumns+` FROM refunds WHERE payment_id = $1 ORDER BY created_at ASC`, toUUID(paymentID))
}

func (r *RefundRepo) list(ctx context.Context, query string, args ...any) ([]*domain.Refund, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("refund list: %w", err)
	}
	defer rows.Close()

	var out []*domain.Refund
	for rows.Next() {
		refund, err := scanRefund(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, refund)
	}
	return out, rows.Err()
}

func (r *RefundRepo) SumActiveByPayment(ctx context.Context, paymentID domain.ID) (int64, error) {
	var total int64
	err := r.pool.QueryRow(ctx, `
SELECT COALESCE(SUM(amount_minor), 0) FROM refunds
WHERE payment_id = $1 AND status IN ('REQUESTED','PENDING','SUCCEEDED')`,
		toUUID(paymentID)).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("refund sum: %w", err)
	}
	return total, nil
}

func (r *RefundRepo) Complete(ctx context.Context, c domain.RefundCompletion) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("refund complete tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := updateRefund(ctx, tx, c.Refund); err != nil {
		return err
	}

	if c.Payment != nil {
		if _, err := tx.Exec(ctx, `
UPDATE payments SET status = $2, provider_ref = $3, provider_txn_id = $4,
failure_reason = $5, updated_at = $6 WHERE id = $1`,
			toUUID(c.Payment.ID()), string(c.Payment.Status()), nullString(c.Payment.ProviderRef()),
			nullString(c.Payment.ProviderTxnID()), nullString(c.Payment.FailureReason()), c.Payment.UpdatedAt()); err != nil {
			return fmt.Errorf("refund complete payment: %w", err)
		}
	}

	if !c.OrderID.IsZero() {
		if _, err := tx.Exec(ctx, `UPDATE orders SET status = $2, updated_at = $3 WHERE id = $1`,
			toUUID(c.OrderID), string(c.OrderStatus), c.Refund.UpdatedAt()); err != nil {
			return fmt.Errorf("refund complete order: %w", err)
		}
		for _, h := range c.History {
			if _, err := tx.Exec(ctx, `
INSERT INTO order_status_history (order_id, from_status, to_status, actor, reason, created_at)
VALUES ($1, $2, $3, $4, $5, $6)`,
				toUUID(c.OrderID), string(h.From), string(h.To), h.Actor, h.Reason, h.At); err != nil {
				return fmt.Errorf("refund complete history: %w", err)
			}
		}
	}

	if c.Outbox != nil {
		if err := insertOutbox(ctx, tx, c.Outbox); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("refund complete commit: %w", err)
	}
	return nil
}

func (r *RefundRepo) Fail(ctx context.Context, refund *domain.Refund, outbox *domain.OutboxEvent) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("refund fail tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := updateRefund(ctx, tx, refund); err != nil {
		return err
	}
	if outbox != nil {
		if err := insertOutbox(ctx, tx, outbox); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("refund fail commit: %w", err)
	}
	return nil
}

func updateRefund(ctx context.Context, tx pgx.Tx, refund *domain.Refund) error {
	_, err := tx.Exec(ctx, `
UPDATE refunds SET status = $2, provider_ref = $3, failure_reason = $4, updated_at = $5
WHERE id = $1`,
		toUUID(refund.ID()), string(refund.Status()), nullString(refund.ProviderRef()),
		nullString(refund.FailureReason()), refund.UpdatedAt())
	if err != nil {
		return fmt.Errorf("refund update: %w", err)
	}
	return nil
}

func insertOutbox(ctx context.Context, tx pgx.Tx, outbox *domain.OutboxEvent) error {
	_, err := tx.Exec(ctx, `
INSERT INTO outbox_events (event_id, aggregate_type, aggregate_id, event_type, payload, created_at)
VALUES ($1, $2, $3, $4, $5, $6)`,
		toUUID(outbox.ID), outbox.AggregateType, toUUID(outbox.AggregateID),
		outbox.EventType, outbox.Payload, outbox.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert outbox event: %w", err)
	}
	return nil
}

func scanRefund(row pgx.Row) (*domain.Refund, error) {
	var rec domain.RefundRecord
	err := row.Scan(
		(*[16]byte)(&rec.ID),
		(*[16]byte)(&rec.PaymentID),
		(*[16]byte)(&rec.OrderID),
		&rec.AmountMinor,
		&rec.Currency,
		&rec.Status,
		&rec.ProviderRef,
		&rec.Reason,
		(*[16]byte)(&rec.RequestedBy),
		&rec.IdempotencyKey,
		&rec.FailureReason,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("scan refund: %w", err)
	}
	return domain.RehydrateRefund(rec), nil
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
