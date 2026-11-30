package postgres_test

import (
	"context"
	"errors"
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

func TestTaxInvoiceRepo(t *testing.T) {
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
	repo := postgres.NewTaxInvoiceRepo(pool)
	gen := idgen.New()

	userID, productID, addrID, orderID, paymentID, refundID :=
		gen.NewID(), gen.NewID(), gen.NewID(), gen.NewID(), gen.NewID(), gen.NewID()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, password_hash) VALUES ($1, 'tax@example.com', 'h')`, [16]byte(userID)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO products (id, sku, name, price_minor, currency, tax_class) VALUES ($1, 'TAX-1', 'P', 1000, 'KES', 'STANDARD_16')`, [16]byte(productID)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO addresses (id, user_id, recipient, phone_e164, line1, town) VALUES ($1, $2, 'R', '+254712345678', 'L1', 'T')`, [16]byte(addrID), [16]byte(userID)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO orders (id, user_id, shipping_address_id, status, subtotal_minor, delivery_fee_minor,
tax_minor, total_minor, currency, payment_expires_at, idempotency_key)
VALUES ($1, $2, $3, 'PAID', 1000, 0, 138, 1000, 'KES', now() + interval '1 hour', 'tax-idem')`,
		[16]byte(orderID), [16]byte(userID), [16]byte(addrID)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO payments (id, order_id, provider, method, status, amount_minor, currency, provider_ref)
VALUES ($1, $2, 'mock', 'card', 'SUCCEEDED', 1000, 'KES', 'tax-ref')`,
		[16]byte(paymentID), [16]byte(orderID)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO refunds (id, payment_id, order_id, amount_minor, currency, status, idempotency_key)
VALUES ($1, $2, $3, 500, 'KES', 'SUCCEEDED', 'tax-refund')`,
		[16]byte(refundID), [16]byte(paymentID), [16]byte(orderID)); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	sale, err := domain.NewTaxInvoice(gen.NewID(), orderID, domain.ID{}, domain.TaxInvoiceSale, "KES", 1000, 138, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, sale); err != nil {
		t.Fatalf("create sale: %v", err)
	}
	if sale.InvoiceNumber <= 0 {
		t.Fatalf("invoice number = %d", sale.InvoiceNumber)
	}

	duplicate, _ := domain.NewTaxInvoice(gen.NewID(), orderID, domain.ID{}, domain.TaxInvoiceSale, "KES", 1000, 138, now)
	if err := repo.Create(ctx, duplicate); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate sale err = %v, want ErrConflict", err)
	}

	// The pending row is claimable once, then leased.
	claimed, err := repo.ClaimDue(ctx, now, time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].ID != sale.ID {
		t.Fatalf("claimed = %+v", claimed)
	}
	again, err := repo.ClaimDue(ctx, now, time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("second claim returned %d rows", len(again))
	}

	if err := sale.MarkIssued(domain.IssuedInvoice{
		ProviderRef: "KRA-1", ProviderInvoiceNumber: "KRA-INV-1",
		ReceiptSignature: "sig", QRPayload: "qr", RawResponse: []byte(`{"ok":true}`),
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkIssued(ctx, sale); err != nil {
		t.Fatalf("mark issued: %v", err)
	}
	var etims string
	if err := pool.QueryRow(ctx, `SELECT etims_status FROM orders WHERE id = $1`, [16]byte(orderID)).Scan(&etims); err != nil {
		t.Fatal(err)
	}
	if etims != "ISSUED" {
		t.Fatalf("order etims_status = %s, want ISSUED", etims)
	}

	credit, _ := domain.NewTaxInvoice(gen.NewID(), orderID, refundID, domain.TaxInvoiceCreditNote, "KES", 500, 69, now)
	if err := repo.Create(ctx, credit); err != nil {
		t.Fatalf("create credit: %v", err)
	}
	sum, err := repo.SumActiveCreditNotesByOrder(ctx, orderID)
	if err != nil || sum != 500 {
		t.Fatalf("sum = %d err=%v, want 500", sum, err)
	}

	// A fully refunded order moves to CREDIT_NOTED only after the credit note
	// is issued.
	if _, err := pool.Exec(ctx, `UPDATE orders SET status = 'REFUNDED' WHERE id = $1`, [16]byte(orderID)); err != nil {
		t.Fatal(err)
	}
	if err := credit.MarkIssued(domain.IssuedInvoice{ProviderRef: "KRA-CN-1"}, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkIssued(ctx, credit); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT etims_status FROM orders WHERE id = $1`, [16]byte(orderID)).Scan(&etims); err != nil {
		t.Fatal(err)
	}
	if etims != "CREDIT_NOTED" {
		t.Fatalf("order etims_status = %s, want CREDIT_NOTED", etims)
	}
}
