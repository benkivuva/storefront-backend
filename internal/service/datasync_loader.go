package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// DataSyncConfig controls the micro-batch and retry policy for warehouse
// loads.
type DataSyncConfig struct {
	BatchSize   int
	MaxAttempts int
	RetryBase   time.Duration
	RetryMax    time.Duration
	Lease       time.Duration
}

// DataSyncObserver receives low-cardinality loader metrics.
type DataSyncObserver interface {
	Batch(size int, d time.Duration, result domain.LoadResult, err error)
	Backlog(count int64, oldest time.Time)
}

// DataSyncLoader claims spool rows and loads them into the warehouse. A
// failed load is retried with exponential backoff and dead-lettered at the
// attempt cap; it is never silently dropped.
type DataSyncLoader struct {
	repo     domain.AnalyticsEventRepository
	loader   domain.AnalyticsLoader
	clock    domain.Clock
	cfg      DataSyncConfig
	observer DataSyncObserver
}

func NewDataSyncLoader(repo domain.AnalyticsEventRepository, loader domain.AnalyticsLoader,
	clock domain.Clock, cfg DataSyncConfig) *DataSyncLoader {
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 500
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 5
	}
	if cfg.RetryBase <= 0 {
		cfg.RetryBase = 30 * time.Second
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = 30 * time.Minute
	}
	if cfg.Lease <= 0 {
		cfg.Lease = 5 * time.Minute
	}
	return &DataSyncLoader{repo: repo, loader: loader, clock: clock, cfg: cfg}
}

func (l *DataSyncLoader) SetObserver(o DataSyncObserver) { l.observer = o }

// LoadOnce claims one batch and loads it. It returns the number of rows in the
// batch, which is zero when the spool is empty.
func (l *DataSyncLoader) LoadOnce(ctx context.Context) (int, error) {
	now := l.clock.Now()
	batch, err := l.repo.ClaimBatch(ctx, now, l.cfg.Lease, l.cfg.BatchSize)
	if err != nil {
		return 0, err
	}
	if len(batch) == 0 {
		return 0, nil
	}

	started := time.Now()
	result, loadErr := l.loader.Load(ctx, batch)
	elapsed := time.Since(started)
	if l.observer != nil {
		l.observer.Batch(len(batch), elapsed, result, loadErr)
	}

	if loadErr != nil {
		for i := range batch {
			e := &batch[i]
			e.Attempts++
			dead := e.Attempts >= l.cfg.MaxAttempts
			var next time.Time
			if !dead {
				next = now.Add(l.backoff(e.Attempts))
			}
			if err := l.repo.MarkFailed(ctx, *e, now, next, dead, loadErr.Error()); err != nil {
				slog.ErrorContext(ctx, "datasync: mark failed", "event_id", e.ID, "error", err)
			}
			if dead {
				slog.ErrorContext(ctx, "datasync: event dead-lettered", "event_id", e.ID,
					"event_type", e.EventType, "attempts", e.Attempts, "error", loadErr)
			}
		}
		return len(batch), loadErr
	}

	ids := make([]domain.ID, len(batch))
	for i := range batch {
		ids[i] = batch[i].ID
	}
	if err := l.repo.MarkLoaded(ctx, ids, l.clock.Now()); err != nil {
		return len(batch), err
	}
	return len(batch), nil
}

// Backlog publishes the spool depth for alerting.
func (l *DataSyncLoader) Backlog(ctx context.Context) (int64, time.Time, error) {
	count, err := l.repo.CountPending(ctx)
	if err != nil {
		return 0, time.Time{}, err
	}
	oldest, err := l.repo.OldestPending(ctx)
	if err != nil {
		return 0, time.Time{}, err
	}
	if l.observer != nil {
		l.observer.Backlog(count, oldest)
	}
	return count, oldest, nil
}

func (l *DataSyncLoader) backoff(attempt int) time.Duration {
	d := l.cfg.RetryBase
	for i := 1; i < attempt && d < l.cfg.RetryMax; i++ {
		d *= 2
	}
	if d > l.cfg.RetryMax {
		d = l.cfg.RetryMax
	}
	return d
}
