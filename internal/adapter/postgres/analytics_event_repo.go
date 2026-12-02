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

// AnalyticsEventRepo is the durable spool between Redis and BigQuery.
type AnalyticsEventRepo struct {
	pool *pgxpool.Pool
}

func NewAnalyticsEventRepo(pool *pgxpool.Pool) *AnalyticsEventRepo {
	return &AnalyticsEventRepo{pool: pool}
}

const analyticsColumns = `event_id, event_type, schema_version, aggregate_type, aggregate_id,
occurred_at, payload, coalesce(loaded_at, 'epoch'::timestamptz),
coalesce(dead_at, 'epoch'::timestamptz), coalesce(load_batch_id, '00000000-0000-0000-0000-000000000000'::uuid),
attempts, coalesce(next_attempt_at, 'epoch'::timestamptz), coalesce(last_error, ''), created_at`

func (r *AnalyticsEventRepo) Enqueue(ctx context.Context, e domain.AnalyticsEvent) error {
	_, err := r.pool.Exec(ctx, `
INSERT INTO analytics_events (
event_id, event_type, schema_version, aggregate_type, aggregate_id,
occurred_at, payload, created_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (event_id) DO NOTHING`,
		toUUID(e.ID), e.EventType, e.SchemaVersion, e.AggregateType, toUUID(e.AggregateID),
		e.OccurredAt, e.Payload, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("analytics enqueue: %w", err)
	}
	return nil
}

// ClaimBatch leases unloaded rows. The lease is on next_attempt_at so a
// crashed loader's batch becomes claimable again without manual intervention.
func (r *AnalyticsEventRepo) ClaimBatch(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]domain.AnalyticsEvent, error) {
	if limit <= 0 {
		limit = 500
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("analytics claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `SELECT `+analyticsColumns+`
FROM analytics_events
WHERE loaded_at IS NULL AND dead_at IS NULL
  AND (next_attempt_at IS NULL OR next_attempt_at <= $1)
ORDER BY occurred_at ASC, event_id ASC
LIMIT $2 FOR UPDATE SKIP LOCKED`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("analytics claim select: %w", err)
	}
	var out []domain.AnalyticsEvent
	for rows.Next() {
		e, err := scanAnalyticsEvent(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("analytics claim iterate: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}

	batchID := out[0].ID
	leaseUntil := now.Add(lease)
	for i := range out {
		if _, err := tx.Exec(ctx, `UPDATE analytics_events SET load_batch_id = $2, next_attempt_at = $3 WHERE event_id = $1`,
			toUUID(out[i].ID), toUUID(batchID), leaseUntil); err != nil {
			return nil, fmt.Errorf("analytics claim lease: %w", err)
		}
		out[i].LoadBatchID = batchID
		out[i].NextAttemptAt = leaseUntil
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("analytics claim commit: %w", err)
	}
	return out, nil
}

func (r *AnalyticsEventRepo) MarkLoaded(ctx context.Context, ids []domain.ID, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("analytics mark loaded tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, id := range ids {
		if _, err := tx.Exec(ctx, `
UPDATE analytics_events SET loaded_at = $2, load_batch_id = NULL, next_attempt_at = NULL, last_error = NULL
WHERE event_id = $1 AND loaded_at IS NULL AND dead_at IS NULL`, toUUID(id), at); err != nil {
			return fmt.Errorf("analytics mark loaded: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (r *AnalyticsEventRepo) MarkFailed(ctx context.Context, e domain.AnalyticsEvent, at, next time.Time, dead bool, reason string) error {
	var deadAt any
	if dead {
		deadAt = at
	}
	_, err := r.pool.Exec(ctx, `
UPDATE analytics_events SET attempts = $2, next_attempt_at = $3, dead_at = $4, last_error = $5,
load_batch_id = NULL
WHERE event_id = $1 AND loaded_at IS NULL AND dead_at IS NULL`,
		toUUID(e.ID), e.Attempts, nullableTime(next), deadAt, nullString(reason))
	if err != nil {
		return fmt.Errorf("analytics mark failed: %w", err)
	}
	return nil
}

func (r *AnalyticsEventRepo) ResetDead(ctx context.Context, from, to time.Time) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
UPDATE analytics_events SET dead_at = NULL, attempts = 0, next_attempt_at = now(), last_error = NULL
WHERE dead_at IS NOT NULL AND dead_at >= $1 AND dead_at < $2`, from, to)
	if err != nil {
		return 0, fmt.Errorf("analytics reset dead: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (r *AnalyticsEventRepo) OldestPending(ctx context.Context) (time.Time, error) {
	var oldest *time.Time
	err := r.pool.QueryRow(ctx, `
SELECT min(occurred_at) FROM analytics_events WHERE loaded_at IS NULL AND dead_at IS NULL`).Scan(&oldest)
	if err != nil {
		return time.Time{}, fmt.Errorf("analytics oldest pending: %w", err)
	}
	if oldest == nil {
		return time.Time{}, nil
	}
	return *oldest, nil
}

func (r *AnalyticsEventRepo) CountPending(ctx context.Context) (int64, error) {
	var count int64
	err := r.pool.QueryRow(ctx, `
SELECT count(*) FROM analytics_events WHERE loaded_at IS NULL AND dead_at IS NULL`).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("analytics count pending: %w", err)
	}
	return count, nil
}

func (r *AnalyticsEventRepo) DeleteLoadedBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
DELETE FROM analytics_events WHERE loaded_at IS NOT NULL AND loaded_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("analytics cleanup: %w", err)
	}
	return tag.RowsAffected(), nil
}

func scanAnalyticsEvent(row pgx.Row) (*domain.AnalyticsEvent, error) {
	var e domain.AnalyticsEvent
	var loadedAt, deadAt, nextAttempt time.Time
	err := row.Scan(
		(*[16]byte)(&e.ID), &e.EventType, &e.SchemaVersion, &e.AggregateType, (*[16]byte)(&e.AggregateID),
		&e.OccurredAt, &e.Payload, &loadedAt, &deadAt, (*[16]byte)(&e.LoadBatchID),
		&e.Attempts, &nextAttempt, &e.LastError, &e.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("scan analytics event: %w", err)
	}
	if !loadedAt.IsZero() && loadedAt.Unix() > 0 {
		e.LoadedAt = loadedAt
	}
	if !deadAt.IsZero() && deadAt.Unix() > 0 {
		e.DeadAt = deadAt
	}
	if !nextAttempt.IsZero() && nextAttempt.Unix() > 0 {
		e.NextAttemptAt = nextAttempt
	}
	return &e, nil
}
