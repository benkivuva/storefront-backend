package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// RetentionSettings are the windows and batch controls for the nightly
// cleanup job. All durations must be positive.
type RetentionSettings struct {
	Outbox          time.Duration
	ProcessedEvents time.Duration
	WebhookEvents   time.Duration
	Idempotency     time.Duration
	RefreshTokens   time.Duration
	BatchSize       int
	MaxBatches      int
}

// RetentionObserver records per-table outcomes without importing Prometheus.
type RetentionObserver interface {
	Deleted(table string, rows int64)
	Failed(table string)
	Success(at time.Time)
}

// retentionJob binds one table to its delete method and window.
type retentionJob struct {
	table  string
	window time.Duration
	delete func(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}

// RetentionService drains each table in bounded batches. A run stops after
// MaxBatches per table even if rows remain, so the next nightly run continues
// where this one stopped. One table failing does not stop the others.
type RetentionService struct {
	repo     domain.RetentionRepository
	settings RetentionSettings
	clock    domain.Clock
	observer RetentionObserver
}

func NewRetentionService(repo domain.RetentionRepository, settings RetentionSettings, clock domain.Clock, observer RetentionObserver) *RetentionService {
	return &RetentionService{repo: repo, settings: settings, clock: clock, observer: observer}
}

// Run executes every retention table and returns the per-table deleted counts.
// The returned error is the first failure; cleanup still attempts every table.
func (s *RetentionService) Run(ctx context.Context) (map[string]int64, error) {
	now := s.clock.Now()
	jobs := []retentionJob{
		{"outbox_events", s.settings.Outbox, s.repo.DeletePublishedOutboxBefore},
		{"processed_events", s.settings.ProcessedEvents, s.repo.DeleteProcessedEventsBefore},
		{"payment_webhook_events", s.settings.WebhookEvents, s.repo.DeleteWebhookEventsBefore},
		{"idempotency_keys", s.settings.Idempotency, s.repo.DeleteIdempotencyKeysBefore},
		{"refresh_tokens", s.settings.RefreshTokens, s.repo.DeleteRefreshTokensBefore},
	}

	counts := make(map[string]int64, len(jobs))
	var firstErr error
	for _, job := range jobs {
		deleted, err := s.runJob(ctx, job, now)
		counts[job.table] = deleted
		if err != nil {
			if s.observer != nil {
				s.observer.Failed(job.table)
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("retention %s: %w", job.table, err)
			}
			slog.Error("retention table failed", "table", job.table, "error", err)
			continue
		}
		slog.Info("retention table complete", "table", job.table, "rows_deleted", deleted)
	}

	if firstErr == nil && s.observer != nil {
		s.observer.Success(now)
	}
	return counts, firstErr
}

func (s *RetentionService) runJob(ctx context.Context, job retentionJob, now time.Time) (int64, error) {
	cutoff := now.Add(-job.window)
	var total int64
	for batch := 0; batch < s.settings.MaxBatches; batch++ {
		deleted, err := job.delete(ctx, cutoff, s.settings.BatchSize)
		if err != nil {
			return total, err
		}
		if deleted == 0 {
			break
		}
		total += deleted
		if s.observer != nil {
			s.observer.Deleted(job.table, deleted)
		}
		if deleted < int64(s.settings.BatchSize) {
			break
		}
	}
	return total, nil
}
