package postgres_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	"github.com/benkivuva/storefront-backend/internal/adapter/postgres/migrate"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
)

func TestOrderCancelEmitsOrderStatusChangedOnce(t *testing.T) {
	ctx := context.Background()
	ctr, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("test"), tcpostgres.WithUsername("test"), tcpostgres.WithPassword("test"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ctr.Terminate(ctx) }()

	url, _ := ctr.ConnectionString(ctx, "sslmode=disable")
	if err := migrate.Up(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, _ := pgxpool.New(ctx, url)
	defer pool.Close()

	repo := postgres.NewOrderRepo(pool, idgen.New())
	gen := idgen.New()
	userID, prodID, addrID := gen.NewID(), gen.NewID(), gen.NewID()

	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, password_hash) VALUES ($1, 'cancel@example.com', 'h')`, [16]byte(userID)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO products (id, sku, name, price_minor, currency, tax_class) VALUES ($1, 'CANCEL-1', 'P', 1000, 'KES', 'STANDARD_16')`, [16]byte(prodID)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO addresses (id, user_id, recipient, phone_e164, line1, town) VALUES ($1, $2, 'R', '+254712345678', 'L1', 'T')`, [16]byte(addrID), [16]byte(userID)); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	price, _ := domain.New(1000, domain.KES)
	vat, _ := domain.New(138, domain.KES)
	o, _ := domain.NewOrder(gen.NewID(), userID, addrID, []domain.OrderItemSnapshot{{
		ProductID: prodID, SKU: "CANCEL-1", ProductName: "P", Quantity: 1,
		UnitPrice: price, TaxClass: domain.TaxStandard16, TaxRateBp: 1600,
		LineVat: vat, LineGrossMinor: 1000,
	}}, price, now, now.Add(15*time.Minute))
	if err := repo.Create(ctx, o, "cancel-idem"); err != nil {
		t.Fatal(err)
	}

	if err := o.Transition(domain.StatusCancelled, "customer", "cancelled by customer", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := repo.Cancel(ctx, o); err != nil {
		t.Fatal(err)
	}

	rows, err := pool.Query(ctx, `
SELECT event_type, payload FROM outbox_events
WHERE aggregate_id = $1 AND event_type IN ('OrderCancelled','OrderStatusChanged')
ORDER BY id ASC`, [16]byte(o.ID()))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var statusEvents int
	for rows.Next() {
		var eventType string
		var payload []byte
		if err := rows.Scan(&eventType, &payload); err != nil {
			t.Fatal(err)
		}
		if eventType != "OrderStatusChanged" {
			continue
		}
		statusEvents++
		var p struct {
			OrderID    string `json:"order_id"`
			From       string `json:"from"`
			To         string `json:"to"`
			Actor      string `json:"actor"`
			Reason     string `json:"reason"`
			OccurredAt string `json:"occurred_at"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		if p.OrderID != o.ID().String() || p.From != "PENDING_PAYMENT" ||
			p.To != "CANCELLED" || p.Actor != "customer" || p.OccurredAt == "" {
			t.Fatalf("unexpected OrderStatusChanged payload: %s", payload)
		}
	}
	if statusEvents != 1 {
		t.Fatalf("OrderStatusChanged emitted %d times, want 1", statusEvents)
	}

	// A second cancel is rejected, so no duplicate event can be emitted.
	if err := repo.Cancel(ctx, o); err == nil {
		t.Fatal("expected second cancel to conflict")
	}
	var total int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE aggregate_id = $1 AND event_type = 'OrderStatusChanged'`, [16]byte(o.ID())).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("OrderStatusChanged rows = %d, want 1", total)
	}
}
