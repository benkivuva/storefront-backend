package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// RetentionRepo implements the bounded deletes used by the cleanup worker.
// Every statement is a single DELETE with a LIMIT subquery so a large backlog
// is drained over several runs instead of holding one long transaction.
type RetentionRepo struct {
	pool *pgxpool.Pool
}

func NewRetentionRepo(pool *pgxpool.Pool) *RetentionRepo {
	return &RetentionRepo{pool: pool}
}

// DeletePublishedOutboxBefore removes only events that were successfully
// published and are past the retention window. Pending and dead rows stay
// for replay and inspection.
func (r *RetentionRepo) DeletePublishedOutboxBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
DELETE FROM outbox_events
WHERE id IN (
	SELECT id FROM outbox_events
	WHERE status = 'published' AND published_at < $1
	ORDER BY published_at
	LIMIT $2
)`, cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("retention outbox: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteProcessedEventsBefore removes consumer dedupe rows. The table has no
// surrogate key, so the batch is selected by ctid.
func (r *RetentionRepo) DeleteProcessedEventsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
DELETE FROM processed_events
WHERE ctid IN (
	SELECT ctid FROM processed_events
	WHERE processed_at < $1
	ORDER BY processed_at
	LIMIT $2
)`, cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("retention processed_events: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteWebhookEventsBefore removes provider webhook inbox rows only after
// they have been processed. Unprocessed rows stay until they are handled.
func (r *RetentionRepo) DeleteWebhookEventsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
DELETE FROM payment_webhook_events
WHERE id IN (
	SELECT id FROM payment_webhook_events
	WHERE processed_at IS NOT NULL AND processed_at < $1
	ORDER BY processed_at
	LIMIT $2
)`, cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("retention payment_webhook_events: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteIdempotencyKeysBefore removes replay cache entries past the window.
func (r *RetentionRepo) DeleteIdempotencyKeysBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
DELETE FROM idempotency_keys
WHERE ctid IN (
	SELECT ctid FROM idempotency_keys
	WHERE created_at < $1
	ORDER BY created_at
	LIMIT $2
)`, cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("retention idempotency_keys: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteRefreshTokensBefore removes only expired or revoked tokens. Active
// tokens are never touched, even if they were created long ago.
func (r *RetentionRepo) DeleteRefreshTokensBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
DELETE FROM refresh_tokens
WHERE id IN (
	SELECT id FROM refresh_tokens
	WHERE expires_at < $1 OR revoked_at < $1
	ORDER BY created_at
	LIMIT $2
)`, cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("retention refresh_tokens: %w", err)
	}
	return tag.RowsAffected(), nil
}
