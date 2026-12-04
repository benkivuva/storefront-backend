package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	"github.com/benkivuva/storefront-backend/internal/adapter/postgres/migrate"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
)

func setupSprint9DB(t *testing.T) (*pgxpool.Pool, *idgen.Generator) {
	t.Helper()
	ctx := context.Background()
	ctr, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("test"), tcpostgres.WithUsername("test"), tcpostgres.WithPassword("test"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(ctx) })

	url, _ := ctr.ConnectionString(ctx, "sslmode=disable")
	if err := migrate.Up(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, idgen.New()
}

func TestSprint9_Retention_Predicates(t *testing.T) {
	pool, gen := setupSprint9DB(t)
	ctx := context.Background()
	repo := postgres.NewRetentionRepo(pool)
	now := time.Now().UTC()
	old := now.Add(-30 * 24 * time.Hour)
	refreshOld := now.Add(-40 * 24 * time.Hour)
	veryOld := now.Add(-120 * 24 * time.Hour)
	recent := now.Add(-time.Hour)

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, sql)
		}
	}

	// Outbox: published old is purged; pending old and published recent stay.
	exec(`INSERT INTO outbox_events (event_id, aggregate_type, aggregate_id, event_type, payload, status, published_at, created_at)
VALUES ($1,'order',$2,'OrderCreated','{}','published',$3,$3)`, gen.NewID().String(), gen.NewID().String(), old)
	exec(`INSERT INTO outbox_events (event_id, aggregate_type, aggregate_id, event_type, payload, status, created_at)
VALUES ($1,'order',$2,'OrderCreated','{}','pending',$3)`, gen.NewID().String(), gen.NewID().String(), old)
	exec(`INSERT INTO outbox_events (event_id, aggregate_type, aggregate_id, event_type, payload, status, published_at, created_at)
VALUES ($1,'order',$2,'OrderCreated','{}','published',$3,$3)`, gen.NewID().String(), gen.NewID().String(), recent)

	deleted, err := repo.DeletePublishedOutboxBefore(ctx, now.Add(-168*time.Hour), 100)
	if err != nil || deleted != 1 {
		t.Fatalf("outbox deleted=%d err=%v, want 1", deleted, err)
	}

	// Processed events: only old rows.
	exec(`INSERT INTO processed_events (consumer,event_id,processed_at) VALUES ('c1',$1,$2)`, gen.NewID().String(), old)
	exec(`INSERT INTO processed_events (consumer,event_id,processed_at) VALUES ('c2',$1,$2)`, gen.NewID().String(), recent)
	deleted, err = repo.DeleteProcessedEventsBefore(ctx, now.Add(-336*time.Hour), 100)
	if err != nil || deleted != 1 {
		t.Fatalf("processed deleted=%d err=%v, want 1", deleted, err)
	}

	// Webhooks: processed old goes; unprocessed old and processed recent stay.
	exec(`INSERT INTO payment_webhook_events (id,provider,provider_event_id,signature_valid,raw_body,processed_at,received_at)
VALUES ($1,'mock','e1',true,'{}',$2,$2)`, gen.NewID().String(), veryOld)
	exec(`INSERT INTO payment_webhook_events (id,provider,provider_event_id,signature_valid,raw_body,received_at)
VALUES ($1,'mock','e2',true,'{}',$2)`, gen.NewID().String(), veryOld)
	exec(`INSERT INTO payment_webhook_events (id,provider,provider_event_id,signature_valid,raw_body,processed_at,received_at)
VALUES ($1,'mock','e3',true,'{}',$2,$2)`, gen.NewID().String(), recent)
	deleted, err = repo.DeleteWebhookEventsBefore(ctx, now.Add(-2160*time.Hour), 100)
	if err != nil || deleted != 1 {
		t.Fatalf("webhook deleted=%d err=%v, want 1", deleted, err)
	}

	// Idempotency: only old.
	exec(`INSERT INTO idempotency_keys (user_id,key,request_hash,response_status,response_body,created_at)
VALUES ($1,'k1','\x00',200,'{}',$2)`, gen.NewID().String(), old)
	exec(`INSERT INTO idempotency_keys (user_id,key,request_hash,response_status,response_body,created_at)
VALUES ($1,'k2','\x00',200,'{}',$2)`, gen.NewID().String(), recent)
	deleted, err = repo.DeleteIdempotencyKeysBefore(ctx, now.Add(-48*time.Hour), 100)
	if err != nil || deleted != 1 {
		t.Fatalf("idempotency deleted=%d err=%v, want 1", deleted, err)
	}

	// Refresh tokens: expired and revoked old rows go, active old survives.
	userID := gen.NewID().String()
	exec(`INSERT INTO users (id,email,password_hash,created_at,updated_at) VALUES ($1,'r@example.com','h',$2,$2)`, userID, old)
	exec(`INSERT INTO refresh_tokens (id,user_id,family_id,token_hash,expires_at,created_at)
VALUES ($1,$2,$3,'\x01',$4,$5)`, gen.NewID().String(), userID, gen.NewID().String(), refreshOld, refreshOld)
	exec(`INSERT INTO refresh_tokens (id,user_id,family_id,token_hash,expires_at,created_at)
VALUES ($1,$2,$3,'\x02',$4,$5)`, gen.NewID().String(), userID, gen.NewID().String(), refreshOld, refreshOld)
	exec(`INSERT INTO refresh_tokens (id,user_id,family_id,token_hash,expires_at,revoked_at,created_at)
VALUES ($1,$2,$3,'\x03',$4,$5,$6)`, gen.NewID().String(), userID, gen.NewID().String(), now.Add(24*time.Hour), refreshOld, refreshOld)
	exec(`INSERT INTO refresh_tokens (id,user_id,family_id,token_hash,expires_at,created_at)
VALUES ($1,$2,$3,'\x04',$4,$5)`, gen.NewID().String(), userID, gen.NewID().String(), now.Add(24*time.Hour), refreshOld)
	deleted, err = repo.DeleteRefreshTokensBefore(ctx, now.Add(-720*time.Hour), 100)
	if err != nil || deleted != 3 {
		t.Fatalf("refresh deleted=%d err=%v, want 3", deleted, err)
	}

	// Analytics spool: loaded old goes, unloaded old survives.
	analytics := postgres.NewAnalyticsEventRepo(pool)
	exec(`INSERT INTO analytics_events (event_id,event_type,aggregate_type,aggregate_id,occurred_at,payload,loaded_at,created_at)
VALUES ($1,'OrderCreated','order',$2,$3,'{}',$3,$3)`, gen.NewID().String(), gen.NewID().String(), veryOld)
	exec(`INSERT INTO analytics_events (event_id,event_type,aggregate_type,aggregate_id,occurred_at,payload,created_at)
VALUES ($1,'OrderCreated','order',$2,$3,'{}',$3)`, gen.NewID().String(), gen.NewID().String(), old)
	deleted, err = analytics.DeleteLoadedBefore(ctx, now.Add(-720*time.Hour))
	if err != nil || deleted != 1 {
		t.Fatalf("analytics deleted=%d err=%v, want 1", deleted, err)
	}
}
