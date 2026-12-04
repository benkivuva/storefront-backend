package domain

import (
	"context"
	"time"
)

// RetentionRepository deletes rows older than a cutoff in bounded batches.
// Each method returns the number of rows deleted by this call and must never
// remove rows a downstream consumer still needs: unpublished outbox rows,
// unloaded analytics spool rows, and open tax invoices are out of scope.
type RetentionRepository interface {
	DeletePublishedOutboxBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
	DeleteProcessedEventsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
	DeleteWebhookEventsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
	DeleteIdempotencyKeysBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
	DeleteRefreshTokensBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}
