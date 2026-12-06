package main

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/hashing"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
)

// Frontend demo fixture. These credentials are intentionally fixed and only
// ever seeded into the local profile; they are not secrets.
const (
	demoEmail    = "demo@example.test"
	demoPassword = "Demo-Password-123!"
	demoName     = "Demo Shopper"
)

const demoDeliveryFeeMinor int64 = 50_000 // KES 500.00, mirrors checkout.

type demoProduct struct {
	ID         domain.ID
	SKU        string
	Name       string
	PriceMinor int64
	TaxClass   domain.TaxClass
}

type demoPick struct {
	product demoProduct
	qty     int
}

func loadDemoProducts(ctx context.Context, pool *pgxpool.Pool) ([]demoProduct, error) {
	rows, err := pool.Query(ctx, `
SELECT id, sku, name, price_minor, tax_class
FROM products
WHERE deleted_at IS NULL AND is_active
ORDER BY sku
LIMIT 3`)
	if err != nil {
		return nil, fmt.Errorf("load demo products: %w", err)
	}
	defer rows.Close()

	var out []demoProduct
	for rows.Next() {
		var (
			id       pgtype.UUID
			sku      string
			name     string
			price    int64
			taxClass string
		)
		if err := rows.Scan(&id, &sku, &name, &price, &taxClass); err != nil {
			return nil, fmt.Errorf("scan demo product: %w", err)
		}
		out = append(out, demoProduct{
			ID:         domain.ID(id.Bytes),
			SKU:        sku,
			Name:       name,
			PriceMinor: price,
			TaxClass:   domain.TaxClass(taxClass),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load demo products: %w", err)
	}
	if len(out) < 3 {
		return nil, fmt.Errorf("demo seed needs at least 3 active products, found %d; seed the catalog first", len(out))
	}
	return out, nil
}

// seedDemo creates one deterministic customer with an active cart, a pending
// unpaid order, and a paid order. It is idempotent: if the demo user already
// exists the fixture is left untouched.
func seedDemo(ctx context.Context, pool *pgxpool.Pool, products []demoProduct) error {
	if len(products) < 3 {
		return fmt.Errorf("demo seed needs at least 3 active products, found %d", len(products))
	}

	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = $1)`, demoEmail).Scan(&exists); err != nil {
		return fmt.Errorf("check demo user: %w", err)
	}
	if exists {
		fmt.Printf("Demo user %s already exists; skipping.\n", demoEmail)
		return nil
	}

	hash, err := hashing.Hash(demoPassword, hashing.DefaultParams())
	if err != nil {
		return fmt.Errorf("hash demo password: %w", err)
	}

	gen := idgen.New()
	now := time.Now().UTC().Truncate(time.Millisecond)
	userID := gen.NewID()
	addressID := gen.NewID()
	cartID := gen.NewID()

	user, err := domain.NewUser(userID, demoEmail, hash, demoName, domain.RoleCustomer, "+254712345678", now)
	if err != nil {
		return fmt.Errorf("build demo user: %w", err)
	}

	address, err := domain.NewAddress(
		addressID, userID, demoName, "+254712345678",
		"12 Ngong Road", "Apt 4B", "Nairobi", "Nairobi", "Ring the bell", now,
	)
	if err != nil {
		return fmt.Errorf("build demo address: %w", err)
	}

	cart, err := domain.NewCart(cartID, userID, now)
	if err != nil {
		return fmt.Errorf("build demo cart: %w", err)
	}
	if err := cart.AddItem(products[0].ID, 1); err != nil {
		return fmt.Errorf("add demo cart item: %w", err)
	}
	if err := cart.AddItem(products[1].ID, 2); err != nil {
		return fmt.Errorf("add demo cart item: %w", err)
	}

	pending, err := buildDemoOrder(gen, userID, addressID,
		[]demoPick{{product: products[2], qty: 1}},
		now.Add(-2*time.Hour), now.Add(22*time.Hour))
	if err != nil {
		return fmt.Errorf("build pending demo order: %w", err)
	}

	paidAt := now.Add(-48 * time.Hour)
	paid, err := buildDemoOrder(gen, userID, addressID,
		[]demoPick{{product: products[0], qty: 2}, {product: products[2], qty: 1}},
		paidAt, paidAt.Add(24*time.Hour))
	if err != nil {
		return fmt.Errorf("build paid demo order: %w", err)
	}
	if err := paid.Transition(domain.StatusPaid, "system:seed", "seeded as paid", paidAt.Add(90*time.Second)); err != nil {
		return fmt.Errorf("mark demo order paid: %w", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("demo seed tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
INSERT INTO users
  (id, email, password_hash, name, role, phone_e164, is_active, email_verified_at, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7,$8,$8)`,
		pgUUID(user.ID()), user.Email(), user.PasswordHash(), user.Name(), string(user.Role()),
		user.PhoneE164(), now, now); err != nil {
		return fmt.Errorf("insert demo user: %w", err)
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO addresses
  (id, user_id, recipient, phone_e164, line1, line2, town, county, notes, created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		pgUUID(address.ID()), pgUUID(address.UserID()), address.Recipient(), address.PhoneE164(),
		address.Line1(), address.Line2(), address.Town(), address.County(), address.Notes(),
		address.CreatedAt()); err != nil {
		return fmt.Errorf("insert demo address: %w", err)
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO carts (id, user_id, status, created_at, updated_at)
VALUES ($1,$2,'ACTIVE',$3,$3)`,
		pgUUID(cart.ID()), pgUUID(cart.UserID()), cart.CreatedAt()); err != nil {
		return fmt.Errorf("insert demo cart: %w", err)
	}
	for _, item := range cart.Items() {
		if _, err := tx.Exec(ctx, `
INSERT INTO cart_items (id, cart_id, product_id, quantity)
VALUES ($1,$2,$3,$4)`,
			pgUUID(gen.NewID()), pgUUID(cart.ID()), pgUUID(item.ProductID()), item.Quantity()); err != nil {
			return fmt.Errorf("insert demo cart item: %w", err)
		}
	}

	pendingNumber, err := insertDemoOrder(ctx, tx, gen, pending, now.Add(-2*time.Hour))
	if err != nil {
		return err
	}
	paidNumber, err := insertDemoOrder(ctx, tx, gen, paid, paidAt)
	if err != nil {
		return err
	}

	paymentID := gen.NewID()
	if _, err := tx.Exec(ctx, `
INSERT INTO payments
  (id, order_id, provider, method, status, amount_minor, currency,
   provider_ref, provider_txn_id, created_at, updated_at)
VALUES ($1,$2,'mock','card','SUCCEEDED',$3,'KES',$4,$5,$6,$6)`,
		pgUUID(paymentID), pgUUID(paid.ID()), paid.TotalMinor(),
		fmt.Sprintf("demo-ref-%s", paid.ID()), fmt.Sprintf("demo-txn-%s", paid.ID()),
		paidAt.Add(90*time.Second)); err != nil {
		return fmt.Errorf("insert demo payment: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit demo seed: %w", err)
	}

	fmt.Printf("Seeded demo user %s / %s\n", demoEmail, demoPassword)
	fmt.Printf("  cart:          %s (2 items, total %d minor)\n", cart.ID(), cartTotalMinor(cart, products))
	fmt.Printf("  pending order: #%d %s (unpaid)\n", pendingNumber, pending.ID())
	fmt.Printf("  paid order:    #%d %s (paid %d minor)\n", paidNumber, paid.ID(), paid.TotalMinor())
	return nil
}

func buildDemoOrder(
	gen domain.IDGenerator,
	userID, addressID domain.ID,
	picks []demoPick,
	at, expires time.Time,
) (*domain.Order, error) {
	snapshots := make([]domain.OrderItemSnapshot, 0, len(picks))
	for _, p := range picks {
		unitPrice, err := domain.New(p.product.PriceMinor, domain.KES)
		if err != nil {
			return nil, err
		}
		lineGross := p.product.PriceMinor * int64(p.qty)
		gross, err := domain.New(lineGross, domain.KES)
		if err != nil {
			return nil, err
		}
		_, vat, err := domain.ExtractVAT(gross, demoTaxRateBp(p.product.TaxClass))
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, domain.OrderItemSnapshot{
			ProductID:      p.product.ID,
			SKU:            p.product.SKU,
			ProductName:    p.product.Name,
			Quantity:       p.qty,
			UnitPrice:      unitPrice,
			TaxClass:       p.product.TaxClass,
			TaxRateBp:      demoTaxRateBp(p.product.TaxClass),
			LineVat:        vat,
			LineGrossMinor: lineGross,
		})
	}

	fee, err := domain.New(demoDeliveryFeeMinor, domain.KES)
	if err != nil {
		return nil, err
	}
	return domain.NewOrder(gen.NewID(), userID, addressID, snapshots, fee, at, expires)
}

func insertDemoOrder(ctx context.Context, tx pgx.Tx, gen domain.IDGenerator, o *domain.Order, createdAt time.Time) (int64, error) {
	var orderNumber int64
	if err := tx.QueryRow(ctx, `
INSERT INTO orders (
  id, user_id, shipping_address_id, status,
  subtotal_minor, delivery_fee_minor, tax_minor, total_minor,
  currency, payment_expires_at, idempotency_key, created_at, updated_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
RETURNING order_number`,
		pgUUID(o.ID()), pgUUID(o.UserID()), pgUUID(o.AddressID()), string(o.Status()),
		o.SubtotalMinor(), o.DeliveryFee().AmountMinor(), o.TaxMinor(), o.TotalMinor(),
		string(o.DeliveryFee().Currency()), o.PaymentExpiresAt(),
		fmt.Sprintf("seed-demo-%s", o.ID()), o.CreatedAt(), o.UpdatedAt()).Scan(&orderNumber); err != nil {
		return 0, fmt.Errorf("insert demo order: %w", err)
	}

	for _, item := range o.Items() {
		if _, err := tx.Exec(ctx, `
INSERT INTO order_items (
  id, order_id, product_id, sku, product_name, etims_item_code, quantity,
  unit_price_minor, tax_class, tax_rate_bp, line_gross_minor, line_vat_minor
) VALUES ($1,$2,$3,$4,$5,NULL,$6,$7,$8,$9,$10,$11)`,
			pgUUID(gen.NewID()), pgUUID(o.ID()), pgUUID(item.ProductID),
			item.SKU, item.ProductName, item.Quantity, item.UnitPrice.AmountMinor(),
			string(item.TaxClass), item.TaxRateBp, item.LineGrossMinor,
			item.LineVat.AmountMinor()); err != nil {
			return 0, fmt.Errorf("insert demo order item: %w", err)
		}

		if _, err := tx.Exec(ctx, `
UPDATE inventory SET available = available - $2, updated_at = $3
WHERE product_id = $1`,
			pgUUID(item.ProductID), item.Quantity, createdAt); err != nil {
			return 0, fmt.Errorf("reserve demo stock: %w", err)
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO stock_movements (id, product_id, delta, reason, order_id, created_at)
VALUES ($1,$2,$3,'ORDER_RESERVE',$4,$5)`,
			pgUUID(gen.NewID()), pgUUID(item.ProductID), -item.Quantity, pgUUID(o.ID()), createdAt); err != nil {
			return 0, fmt.Errorf("record demo stock movement: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO order_status_history (order_id, from_status, to_status, actor, reason, created_at)
VALUES ($1,NULL,$2,'system:seed','seeded demo order',$3)`,
		pgUUID(o.ID()), string(domain.StatusPendingPayment), createdAt); err != nil {
		return 0, fmt.Errorf("insert demo order history: %w", err)
	}
	for _, h := range o.History() {
		if _, err := tx.Exec(ctx, `
INSERT INTO order_status_history (order_id, from_status, to_status, actor, reason, created_at)
VALUES ($1,$2,$3,$4,$5,$6)`,
			pgUUID(o.ID()), string(h.From), string(h.To), h.Actor, h.Reason, h.At); err != nil {
			return 0, fmt.Errorf("insert demo order transition: %w", err)
		}
	}
	return orderNumber, nil
}

func demoTaxRateBp(class domain.TaxClass) int {
	if class == domain.TaxStandard16 {
		return 1600
	}
	return 0
}

func cartTotalMinor(cart domain.Cart, products []demoProduct) int64 {
	byID := make(map[domain.ID]int64, len(products))
	for _, p := range products {
		byID[p.ID] = p.PriceMinor
	}
	var total int64
	for _, item := range cart.Items() {
		total += byID[item.ProductID()] * int64(item.Quantity())
	}
	return total
}

func pgUUID(id domain.ID) pgtype.UUID {
	return pgtype.UUID{Bytes: [16]byte(id), Valid: !id.IsZero()}
}
