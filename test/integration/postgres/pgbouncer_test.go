package postgres_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	"github.com/benkivuva/storefront-backend/internal/adapter/postgres/migrate"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
)

// TestSprint9_PgBouncer_TransactionMode proves the repository code works when
// every connection is multiplexed by PgBouncer in transaction mode. PgBouncer
// 1.22.1 keeps protocol-level prepared statements across server connections
// when MAX_PREPARED_STATEMENTS is set, which the application needs because
// pgx uses the extended query protocol by default.
func TestSprint9_PgBouncer_TransactionMode(t *testing.T) {
	ctx := context.Background()
	nw, err := network.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nw.Remove(ctx) })

	pg, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		network.WithNetwork([]string{"postgres"}, nw),
		tcpostgres.WithDatabase("test"),
		tcpostgres.WithUsername("test"),
		tcpostgres.WithPassword("test"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").WithOccurrence(2)),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Terminate(ctx) })

	directURL, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(ctx, directURL); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	pb, err := testcontainers.Run(ctx, "edoburu/pgbouncer:1.22.1-p0",
		network.WithNetwork([]string{"pgbouncer"}, nw),
		testcontainers.WithExposedPorts("5432/tcp"),
		testcontainers.WithEnv(map[string]string{
			"DB_HOST":                 "postgres",
			"DB_PORT":                 "5432",
			"DB_USER":                 "test",
			"DB_PASSWORD":             "test",
			"DB_NAME":                 "test",
			"POOL_MODE":               "transaction",
			"MAX_PREPARED_STATEMENTS": "100",
			"MAX_CLIENT_CONN":         "100",
			"DEFAULT_POOL_SIZE":       "10",
			"AUTH_TYPE":               "scram-sha-256",
		}),
		testcontainers.WithWaitStrategy(
			wait.ForListeningPort("5432/tcp").WithStartupTimeout(60*time.Second)),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pb.Terminate(ctx) })

	host, err := pb.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	port, err := pb.MappedPort(ctx, "5432/tcp")
	if err != nil {
		t.Fatal(err)
	}
	pooledURL := fmt.Sprintf("postgres://test:test@%s:%s/test?sslmode=disable", host, port.Port())
	pool, err := pgxpool.New(ctx, pooledURL)
	if err != nil {
		t.Fatalf("pool through pgbouncer: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping through pgbouncer: %v", err)
	}

	// Prepared-statement round trip through the pooler.
	var one int
	if err := pool.QueryRow(ctx, "SELECT $1::int", 1).Scan(&one); err != nil {
		t.Fatalf("prepared statement through pgbouncer: %v", err)
	}
	if one != 1 {
		t.Fatalf("SELECT 1 = %d", one)
	}

	// A real repository transaction through the pooler: insert, read, commit.
	outbox := postgres.NewOutboxRepo(pool)
	gen := idgen.New()
	eventID := gen.NewID()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO outbox_events
		(event_id, aggregate_type, aggregate_id, event_type, payload, status)
		VALUES ($1,'order',$2,'OrderCreated','{}','pending')`,
		eventID.String(), gen.NewID().String()); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	oldest, err := outbox.OldestPending(ctx)
	if err != nil {
		t.Fatalf("oldest pending: %v", err)
	}
	if oldest.IsZero() {
		t.Fatal("oldest pending is zero after insert through pgbouncer")
	}
}
