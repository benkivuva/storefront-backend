package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/bigquery"
	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/clock"
	"github.com/benkivuva/storefront-backend/internal/service"
)

func (e *sprint8Env) outboxEvent(eventType string, payload string) domain.OutboxEvent {
	return domain.OutboxEvent{
		ID: e.gen.NewID(), AggregateType: "order", AggregateID: e.gen.NewID(),
		EventType: eventType, SchemaVersion: 1,
		Payload: []byte(payload), CreatedAt: time.Now().UTC(),
	}
}

func TestSprint8_DataSyncSpoolAndLoad(t *testing.T) {
	env := newSprint8Env(t)
	ctx := context.Background()
	repo := postgres.NewAnalyticsEventRepo(env.pool)
	handler := service.NewDataSyncHandler(repo, clock.New())

	event := env.outboxEvent("OrderPaid", `{"order_id":"o1","payment_id":"p1","total_minor":116}`)
	if err := handler.Handle(ctx, event); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if err := handler.Handle(ctx, event); err != nil {
		t.Fatalf("duplicate handle: %v", err)
	}

	var count int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM analytics_events WHERE event_id = $1`,
		[16]byte(event.ID)).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("spool rows = %d, want 1", count)
	}

	var payload, eventType string
	var version int
	if err := env.pool.QueryRow(ctx, `SELECT payload::text, event_type, schema_version
FROM analytics_events WHERE event_id = $1`, [16]byte(event.ID)).Scan(&payload, &eventType, &version); err != nil {
		t.Fatal(err)
	}
	if eventType != "OrderPaid" || version != 1 {
		t.Fatalf("event = %s v%d", eventType, version)
	}
	if payload == "" {
		t.Fatal("projected payload is empty")
	}

	loader := bigquery.NewMockLoader()
	svc := service.NewDataSyncLoader(repo, loader, clock.New(), service.DataSyncConfig{
		BatchSize: 10, MaxAttempts: 3, RetryBase: time.Millisecond,
		RetryMax: 2 * time.Millisecond, Lease: time.Minute,
	})
	if n, err := svc.LoadOnce(ctx); err != nil || n != 1 {
		t.Fatalf("load = (%d, %v)", n, err)
	}
	if loader.Loaded() != 1 {
		t.Fatalf("loader absorbed %d rows", loader.Loaded())
	}

	var loadedAt *time.Time
	if err := env.pool.QueryRow(ctx, `SELECT loaded_at FROM analytics_events WHERE event_id = $1`,
		[16]byte(event.ID)).Scan(&loadedAt); err != nil {
		t.Fatal(err)
	}
	if loadedAt == nil {
		t.Fatal("row is not marked loaded")
	}
	if n, _, err := svc.Backlog(ctx); err != nil || n != 0 {
		t.Fatalf("backlog = (%d, %v)", n, err)
	}
}

func TestSprint8_DataSyncFailureRetriesAndDeadLetters(t *testing.T) {
	env := newSprint8Env(t)
	ctx := context.Background()
	repo := postgres.NewAnalyticsEventRepo(env.pool)
	handler := service.NewDataSyncHandler(repo, clock.New())

	event := env.outboxEvent("RefundIssued", `{"refund_id":"r1","amount_minor":100,"currency":"KES"}`)
	if err := handler.Handle(ctx, event); err != nil {
		t.Fatal(err)
	}
	loader := bigquery.NewMockLoader()
	loader.FailNext(errors.New("bigquery quota exceeded"))
	svc := service.NewDataSyncLoader(repo, loader, clock.New(), service.DataSyncConfig{
		BatchSize: 10, MaxAttempts: 2, RetryBase: time.Millisecond,
		RetryMax: 2 * time.Millisecond, Lease: time.Minute,
	})

	if _, err := svc.LoadOnce(ctx); err == nil {
		t.Fatal("failed load returned nil")
	}
	var attempts int
	var loadedAt, deadAt *time.Time
	if err := env.pool.QueryRow(ctx, `SELECT attempts, loaded_at, dead_at FROM analytics_events WHERE event_id = $1`,
		[16]byte(event.ID)).Scan(&attempts, &loadedAt, &deadAt); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || loadedAt != nil || deadAt != nil {
		t.Fatalf("after first failure attempts=%d loaded=%v dead=%v", attempts, loadedAt, deadAt)
	}

	// Make the lease immediately due, then fail again to hit the cap.
	if _, err := env.pool.Exec(ctx, `UPDATE analytics_events SET next_attempt_at = now() WHERE event_id = $1`,
		[16]byte(event.ID)); err != nil {
		t.Fatal(err)
	}
	loader.FailNext(errors.New("bigquery quota exceeded again"))
	if _, err := svc.LoadOnce(ctx); err == nil {
		t.Fatal("second failed load returned nil")
	}
	if err := env.pool.QueryRow(ctx, `SELECT attempts, dead_at FROM analytics_events WHERE event_id = $1`,
		[16]byte(event.ID)).Scan(&attempts, &deadAt); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || deadAt == nil {
		t.Fatalf("after cap attempts=%d dead=%v", attempts, deadAt)
	}

	// An explicit replay window resets only dead rows.
	if n, err := repo.ResetDead(ctx, time.Now().Add(-time.Hour), time.Now().Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("reset dead = (%d, %v)", n, err)
	}
	if err := env.pool.QueryRow(ctx, `SELECT dead_at, attempts FROM analytics_events WHERE event_id = $1`,
		[16]byte(event.ID)).Scan(&deadAt, &attempts); err != nil {
		t.Fatal(err)
	}
	if deadAt != nil || attempts != 0 {
		t.Fatalf("after reset dead=%v attempts=%d", deadAt, attempts)
	}
}

func TestSprint8_DataSyncCleanupKeepsUnloaded(t *testing.T) {
	env := newSprint8Env(t)
	ctx := context.Background()
	repo := postgres.NewAnalyticsEventRepo(env.pool)
	handler := service.NewDataSyncHandler(repo, clock.New())

	loaded := env.outboxEvent("OrderCreated", `{"id":"o1","user_id":"u1","total_minor":1}`)
	unloaded := env.outboxEvent("OrderCreated", `{"id":"o2","user_id":"u2","total_minor":2}`)
	for _, e := range []domain.OutboxEvent{loaded, unloaded} {
		if err := handler.Handle(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.pool.Exec(ctx, `UPDATE analytics_events SET loaded_at = now() - interval '60 days' WHERE event_id = $1`,
		[16]byte(loaded.ID)); err != nil {
		t.Fatal(err)
	}
	deleted, err := repo.DeleteLoadedBefore(ctx, time.Now().Add(-30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	var count int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM analytics_events`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("remaining rows = %d, want the unloaded row", count)
	}
}
