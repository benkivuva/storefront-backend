package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type fakeRetentionRepo struct {
	rows      map[string]int64
	calls     map[string]int
	cutoffs   map[string]time.Time
	limits    map[string]int
	failTable string
}

func newFakeRetentionRepo(rows map[string]int64) *fakeRetentionRepo {
	return &fakeRetentionRepo{
		rows:    rows,
		calls:   map[string]int{},
		cutoffs: map[string]time.Time{},
		limits:  map[string]int{},
	}
}

func (f *fakeRetentionRepo) delete(table string, cutoff time.Time, limit int) (int64, error) {
	f.calls[table]++
	f.cutoffs[table] = cutoff
	f.limits[table] = limit
	if f.failTable == table {
		return 0, errors.New("boom")
	}
	remaining := f.rows[table]
	if remaining <= 0 {
		return 0, nil
	}
	deleted := int64(limit)
	if remaining < deleted {
		deleted = remaining
	}
	f.rows[table] -= deleted
	return deleted, nil
}

func (f *fakeRetentionRepo) DeletePublishedOutboxBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	return f.delete("outbox_events", cutoff, limit)
}

func (f *fakeRetentionRepo) DeleteProcessedEventsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	return f.delete("processed_events", cutoff, limit)
}

func (f *fakeRetentionRepo) DeleteWebhookEventsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	return f.delete("payment_webhook_events", cutoff, limit)
}

func (f *fakeRetentionRepo) DeleteIdempotencyKeysBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	return f.delete("idempotency_keys", cutoff, limit)
}

func (f *fakeRetentionRepo) DeleteRefreshTokensBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	return f.delete("refresh_tokens", cutoff, limit)
}

type fakeRetentionObserver struct {
	deleted map[string]int64
	failed  []string
	success time.Time
}

func (o *fakeRetentionObserver) Deleted(table string, rows int64) {
	if o.deleted == nil {
		o.deleted = map[string]int64{}
	}
	o.deleted[table] += rows
}
func (o *fakeRetentionObserver) Failed(table string)  { o.failed = append(o.failed, table) }
func (o *fakeRetentionObserver) Success(at time.Time) { o.success = at }

type retentionClock struct{ now time.Time }

func (c retentionClock) Now() time.Time { return c.now }

func testRetentionSettings() RetentionSettings {
	return RetentionSettings{
		Outbox:          168 * time.Hour,
		ProcessedEvents: 336 * time.Hour,
		WebhookEvents:   2160 * time.Hour,
		Idempotency:     48 * time.Hour,
		RefreshTokens:   720 * time.Hour,
		BatchSize:       1000,
		MaxBatches:      100,
	}
}

func TestSprint9_Retention_DeletesExpiredOnly(t *testing.T) {
	now := time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC)
	repo := newFakeRetentionRepo(map[string]int64{})
	svc := NewRetentionService(repo, testRetentionSettings(), retentionClock{now: now}, nil)

	if _, err := svc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	want := map[string]time.Duration{
		"outbox_events":          168 * time.Hour,
		"processed_events":       336 * time.Hour,
		"payment_webhook_events": 2160 * time.Hour,
		"idempotency_keys":       48 * time.Hour,
		"refresh_tokens":         720 * time.Hour,
	}
	for table, window := range want {
		if got := repo.cutoffs[table]; !got.Equal(now.Add(-window)) {
			t.Errorf("%s cutoff = %v, want %v", table, got, now.Add(-window))
		}
		if repo.calls[table] != 1 {
			t.Errorf("%s calls = %d, want 1 (empty table stops after first batch)", table, repo.calls[table])
		}
	}
}

func TestSprint9_Retention_BatchCap(t *testing.T) {
	settings := testRetentionSettings()
	settings.BatchSize = 10
	settings.MaxBatches = 3
	repo := newFakeRetentionRepo(map[string]int64{"outbox_events": 1000})
	observer := &fakeRetentionObserver{}
	svc := NewRetentionService(repo, settings, retentionClock{now: time.Now().UTC()}, observer)

	counts, err := svc.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := counts["outbox_events"]; got != 30 {
		t.Fatalf("deleted = %d, want 30 (3 batches x 10)", got)
	}
	if repo.calls["outbox_events"] != 3 {
		t.Fatalf("calls = %d, want 3", repo.calls["outbox_events"])
	}

	// A second run resumes and drains the backlog within the cap.
	counts, err = svc.Run(context.Background())
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got := counts["outbox_events"]; got != 30 {
		t.Fatalf("second run deleted = %d, want 30", got)
	}
}

func TestSprint9_Retention_SecondRunIsNoop(t *testing.T) {
	repo := newFakeRetentionRepo(map[string]int64{
		"processed_events": 5,
	})
	settings := testRetentionSettings()
	svc := NewRetentionService(repo, settings, retentionClock{now: time.Now().UTC()}, nil)

	first, err := svc.Run(context.Background())
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if first["processed_events"] != 5 {
		t.Fatalf("first run deleted = %d, want 5", first["processed_events"])
	}
	second, err := svc.Run(context.Background())
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if second["processed_events"] != 0 {
		t.Fatalf("second run deleted = %d, want 0", second["processed_events"])
	}
}

func TestSprint9_Retention_FailureContinuesOtherTables(t *testing.T) {
	repo := newFakeRetentionRepo(map[string]int64{"processed_events": 2})
	repo.failTable = "outbox_events"
	observer := &fakeRetentionObserver{}
	svc := NewRetentionService(repo, testRetentionSettings(), retentionClock{now: time.Now().UTC()}, observer)

	counts, err := svc.Run(context.Background())
	if err == nil {
		t.Fatal("expected an error")
	}
	if counts["processed_events"] != 2 {
		t.Fatalf("processed events deleted = %d, want 2", counts["processed_events"])
	}
	if len(observer.failed) != 1 || observer.failed[0] != "outbox_events" {
		t.Fatalf("failed = %v, want [outbox_events]", observer.failed)
	}
	if !observer.success.IsZero() {
		t.Fatal("success must not be recorded when a table failed")
	}
}

var _ domain.RetentionRepository = (*fakeRetentionRepo)(nil)
