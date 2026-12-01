package postgres_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/benkivuva/storefront-backend/internal/adapter/etims/mock"
	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	"github.com/benkivuva/storefront-backend/internal/adapter/postgres/migrate"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/clock"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
	"github.com/benkivuva/storefront-backend/internal/service"
)

// sprint8Env is the real Postgres stack plus the scripted eTIMS provider.
type sprint8Env struct {
	pool     *pgxpool.Pool
	repo     *postgres.TaxInvoiceRepo
	orders   *postgres.OrderRepo
	refunds  *postgres.RefundRepo
	provider *mock.Provider
	svc      *service.TaxInvoiceService
	gen      domain.IDGenerator
}

func newSprint8Env(t *testing.T) *sprint8Env {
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

	gen := idgen.New()
	repo := postgres.NewTaxInvoiceRepo(pool)
	provider := mock.NewProvider()
	svc := service.NewTaxInvoiceService(
		repo, postgres.NewOrderRepo(pool, gen), postgres.NewRefundRepo(pool),
		provider, gen, clock.New(),
		service.TaxInvoiceConfig{
			IssueForAll: true, MaxAttempts: 3,
			RetryBase: time.Millisecond, RetryMax: 2 * time.Millisecond,
			PauseAfter: time.Hour, CreditWait: time.Millisecond,
			DeliveryItemCode: "DELIVERY", DeliveryTaxClass: domain.TaxZeroRated,
		},
	)
	return &sprint8Env{
		pool: pool, repo: repo, orders: postgres.NewOrderRepo(pool, gen),
		refunds: postgres.NewRefundRepo(pool), provider: provider, svc: svc, gen: gen,
	}
}

// seedOrder inserts a paid (or otherwise post-payment) order with one line.
// A blank itemCode simulates a product that was never mapped for eTIMS.
func (e *sprint8Env) seedOrder(t *testing.T, status domain.Status, itemCode string, total int64) (orderID, userID domain.ID) {
	t.Helper()
	ctx := context.Background()
	orderID, userID, productID, addrID := e.gen.NewID(), e.gen.NewID(), e.gen.NewID(), e.gen.NewID()
	if _, err := e.pool.Exec(ctx, `INSERT INTO users (id, email, password_hash) VALUES ($1, $2, 'h')`,
		[16]byte(userID), "u-"+userID.String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO products (id, sku, name, price_minor, currency, tax_class, etims_item_code)
VALUES ($1, $2, 'Widget', $3, 'KES', 'STANDARD_16', $4)`,
		[16]byte(productID), "SKU-"+productID.String(), total, itemCode); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO addresses (id, user_id, recipient, phone_e164, line1, town)
VALUES ($1, $2, 'R', '+254712345678', 'L1', 'T')`, [16]byte(addrID), [16]byte(userID)); err != nil {
		t.Fatal(err)
	}
	tax := total * 16 / 116
	if _, err := e.pool.Exec(ctx, `
INSERT INTO orders (id, user_id, shipping_address_id, status, subtotal_minor, delivery_fee_minor,
tax_minor, total_minor, currency, payment_expires_at, idempotency_key)
VALUES ($1, $2, $3, $4, $5, 0, $6, $5, 'KES', now() + interval '1 hour', $7)`,
		[16]byte(orderID), [16]byte(userID), [16]byte(addrID), string(status), total, tax,
		"idem-"+orderID.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `
INSERT INTO order_items (id, order_id, product_id, sku, product_name, etims_item_code, quantity,
unit_price_minor, tax_class, tax_rate_bp, line_gross_minor, line_vat_minor)
VALUES ($1, $2, $3, $4, 'Widget', $5, 1, $6, 'STANDARD_16', 1600, $6, $7)`,
		[16]byte(e.gen.NewID()), [16]byte(orderID), [16]byte(productID),
		"SKU-"+productID.String(), nullIfEmpty(itemCode), total, tax); err != nil {
		t.Fatal(err)
	}
	return orderID, userID
}

func (e *sprint8Env) seedRefund(t *testing.T, orderID, userID domain.ID, amount int64) domain.ID {
	t.Helper()
	ctx := context.Background()
	paymentID, refundID := e.gen.NewID(), e.gen.NewID()
	if _, err := e.pool.Exec(ctx, `INSERT INTO payments (id, order_id, provider, method, status, amount_minor, currency, provider_ref)
VALUES ($1, $2, 'mock', 'card', 'SUCCEEDED', $3, 'KES', $4)`,
		[16]byte(paymentID), [16]byte(orderID), amount, "ref-"+paymentID.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO refunds (id, payment_id, order_id, amount_minor, currency, status, idempotency_key)
VALUES ($1, $2, $3, $4, 'KES', 'SUCCEEDED', $5)`,
		[16]byte(refundID), [16]byte(paymentID), [16]byte(orderID), amount, "refund-"+refundID.String()); err != nil {
		t.Fatal(err)
	}
	return refundID
}

func (e *sprint8Env) orderETIMSStatus(t *testing.T, orderID domain.ID) string {
	t.Helper()
	var status string
	if err := e.pool.QueryRow(context.Background(), `SELECT etims_status FROM orders WHERE id = $1`,
		[16]byte(orderID)).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func TestSprint8_ETIMS_SaleInvoiceLifecycle(t *testing.T) {
	env := newSprint8Env(t)
	ctx := context.Background()

	t.Run("duplicate OrderPaid issues one invoice", func(t *testing.T) {
		orderID, _ := env.seedOrder(t, domain.StatusPaid, "ITEM-1", 10000)
		first, err := env.svc.EnsureSaleInvoice(ctx, orderID)
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}
		if first.Status != domain.TaxInvoiceIssued {
			t.Fatalf("status = %s, want ISSUED", first.Status)
		}
		if first.ProviderRef == "" || first.QRPayload == "" || first.ReceiptSignature == "" {
			t.Fatalf("incomplete receipt: %+v", first)
		}
		if got := env.orderETIMSStatus(t, orderID); got != "ISSUED" {
			t.Fatalf("order etims_status = %s", got)
		}
		second, err := env.svc.EnsureSaleInvoice(ctx, orderID)
		if err != nil {
			t.Fatalf("second ensure: %v", err)
		}
		if second.ID != first.ID {
			t.Fatalf("duplicate event created a second invoice")
		}
		if env.provider.Requests() != 1 {
			t.Fatalf("provider calls = %d, want 1", env.provider.Requests())
		}
	})

	t.Run("transient failure retries and issues", func(t *testing.T) {
		orderID, _ := env.seedOrder(t, domain.StatusPaid, "ITEM-2", 20000)
		env.provider.SetNext(mock.Retryable("sale", "kra unavailable"))
		inv, err := env.svc.EnsureSaleInvoice(ctx, orderID)
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}
		if inv.Status != domain.TaxInvoicePending || inv.Attempts != 1 {
			t.Fatalf("after transient = %s attempts=%d", inv.Status, inv.Attempts)
		}
		time.Sleep(5 * time.Millisecond)
		if n, err := env.svc.RetryDue(ctx, 10); err != nil || n == 0 {
			t.Fatalf("retry due = (%d, %v)", n, err)
		}
		got, err := env.repo.GetByOrderKind(ctx, orderID, domain.TaxInvoiceSale)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != domain.TaxInvoiceIssued {
			t.Fatalf("after retry = %s", got.Status)
		}
		if env.orderETIMSStatus(t, orderID) != "ISSUED" {
			t.Fatalf("order status not ISSUED")
		}
	})

	t.Run("permanent failure is actionable and admin retry works", func(t *testing.T) {
		orderID, actor := env.seedOrder(t, domain.StatusPaid, "ITEM-3", 30000)
		env.provider.SetNext(mock.Permanent("sale", "validation rejected"))
		inv, err := env.svc.EnsureSaleInvoice(ctx, orderID)
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}
		if inv.Status != domain.TaxInvoiceFailed || inv.LastError == "" {
			t.Fatalf("after permanent = %s error=%q", inv.Status, inv.LastError)
		}
		if env.orderETIMSStatus(t, orderID) != "FAILED" {
			t.Fatalf("order status not FAILED")
		}
		requeued, err := env.svc.Retry(ctx, inv.ID, actor)
		if err != nil {
			t.Fatalf("admin retry: %v", err)
		}
		if requeued.Status != domain.TaxInvoicePending || requeued.Attempts != 0 {
			t.Fatalf("after reset = %s attempts=%d", requeued.Status, requeued.Attempts)
		}
		time.Sleep(5 * time.Millisecond)
		if _, err := env.svc.RetryDue(ctx, 10); err != nil {
			t.Fatal(err)
		}
		got, _ := env.repo.GetByID(ctx, inv.ID)
		if got.Status != domain.TaxInvoiceIssued {
			t.Fatalf("after retry due = %s", got.Status)
		}
	})

	t.Run("missing item code fails actionably", func(t *testing.T) {
		orderID, _ := env.seedOrder(t, domain.StatusPaid, "", 40000)
		inv, err := env.svc.EnsureSaleInvoice(ctx, orderID)
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}
		if inv.Status != domain.TaxInvoiceFailed {
			t.Fatalf("status = %s", inv.Status)
		}
		if !strings.Contains(inv.LastError, "ITEM_CODE_MISSING") {
			t.Fatalf("last error = %q", inv.LastError)
		}
	})
}

func TestSprint8_ETIMS_CreditNoteLifecycle(t *testing.T) {
	env := newSprint8Env(t)
	ctx := context.Background()

	t.Run("full refund waits for sale then credits", func(t *testing.T) {
		orderID, userID := env.seedOrder(t, domain.StatusRefunded, "ITEM-CN", 10000)
		refundID := env.seedRefund(t, orderID, userID, 10000)

		credit, err := env.svc.EnsureCreditNote(ctx, refundID)
		if err != nil {
			t.Fatalf("ensure credit: %v", err)
		}
		if credit.Status != domain.TaxInvoicePending {
			t.Fatalf("credit before sale = %s, want PENDING", credit.Status)
		}

		if _, err := env.svc.EnsureSaleInvoice(ctx, orderID); err != nil {
			t.Fatalf("ensure sale: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
		if _, err := env.svc.RetryDue(ctx, 10); err != nil {
			t.Fatal(err)
		}
		got, err := env.repo.GetByRefund(ctx, refundID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != domain.TaxInvoiceIssued {
			t.Fatalf("credit status = %s", got.Status)
		}
		if got.AmountMinor != 10000 {
			t.Fatalf("credit amount = %d", got.AmountMinor)
		}
		if status := env.orderETIMSStatus(t, orderID); status != "CREDIT_NOTED" {
			t.Fatalf("order etims_status = %s", status)
		}
	})

	t.Run("partial refund allocates exactly", func(t *testing.T) {
		orderID, userID := env.seedOrder(t, domain.StatusPaid, "ITEM-PART", 10000)
		refundID := env.seedRefund(t, orderID, userID, 4000)
		if _, err := env.svc.EnsureSaleInvoice(ctx, orderID); err != nil {
			t.Fatal(err)
		}
		credit, err := env.svc.EnsureCreditNote(ctx, refundID)
		if err != nil {
			t.Fatal(err)
		}
		if credit.Status != domain.TaxInvoiceIssued {
			t.Fatalf("credit status = %s", credit.Status)
		}
		if credit.AmountMinor != 4000 {
			t.Fatalf("credit amount = %d", credit.AmountMinor)
		}
		if status := env.orderETIMSStatus(t, orderID); status != "ISSUED" {
			t.Fatalf("partial refund changed order status to %s", status)
		}
	})

	t.Run("sale failure fails the waiting credit note", func(t *testing.T) {
		orderID, userID := env.seedOrder(t, domain.StatusRefunded, "ITEM-FAIL", 10000)
		refundID := env.seedRefund(t, orderID, userID, 10000)
		if _, err := env.svc.EnsureCreditNote(ctx, refundID); err != nil {
			t.Fatal(err)
		}
		env.provider.SetNext(mock.Permanent("sale", "bad item code"))
		if _, err := env.svc.EnsureSaleInvoice(ctx, orderID); err != nil {
			t.Fatal(err)
		}
		credit, err := env.repo.GetByRefund(ctx, refundID)
		if err != nil {
			t.Fatal(err)
		}
		if credit.Status != domain.TaxInvoiceFailed {
			t.Fatalf("credit status = %s, want FAILED", credit.Status)
		}
	})
}
