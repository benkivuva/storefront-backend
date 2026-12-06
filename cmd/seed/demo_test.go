package main

import (
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// seqGen is a deterministic IDGenerator for tests.
type seqGen struct{ n byte }

func (g *seqGen) NewID() domain.ID {
	g.n++
	var id domain.ID
	id[0] = 0x01
	id[15] = g.n
	return id
}

func testID(b byte) domain.ID {
	var id domain.ID
	id[0] = b
	id[15] = 0x01
	return id
}

func TestDemoTaxRateBp(t *testing.T) {
	tests := []struct {
		class domain.TaxClass
		want  int
	}{
		{domain.TaxStandard16, 1600},
		{domain.TaxZeroRated, 0},
		{domain.TaxExempt, 0},
	}
	for _, tc := range tests {
		if got := demoTaxRateBp(tc.class); got != tc.want {
			t.Errorf("demoTaxRateBp(%q) = %d, want %d", tc.class, got, tc.want)
		}
	}
}

func TestBuildDemoOrderMoneyAndStatus(t *testing.T) {
	elc := demoProduct{
		ID:         testID(1),
		SKU:        "ELC-001",
		Name:       "HP Laptop 15",
		PriceMinor: 6_500_000,
		TaxClass:   domain.TaxStandard16,
	}
	med := demoProduct{
		ID:         testID(2),
		SKU:        "MED-001",
		Name:       "Panadol Extra",
		PriceMinor: 15_000,
		TaxClass:   domain.TaxExempt,
	}

	at := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	order, err := buildDemoOrder(&seqGen{}, testID(100), testID(101),
		[]demoPick{{product: elc, qty: 2}, {product: med, qty: 1}},
		at, at.Add(time.Hour))
	if err != nil {
		t.Fatalf("buildDemoOrder(): %v", err)
	}

	if got, want := order.Status(), domain.StatusPendingPayment; got != want {
		t.Errorf("status = %q, want %q", got, want)
	}
	if got, want := order.SubtotalMinor(), int64(13_015_000); got != want {
		t.Errorf("subtotal = %d, want %d", got, want)
	}
	// VAT extracted from the VAT-inclusive 13,000,000 line at 16%.
	if got, want := order.TaxMinor(), int64(1_793_103); got != want {
		t.Errorf("tax = %d, want %d", got, want)
	}
	if got, want := order.TotalMinor(), int64(13_065_000); got != want {
		t.Errorf("total = %d, want %d", got, want)
	}
	if got, want := order.DeliveryFee().AmountMinor(), demoDeliveryFeeMinor; got != want {
		t.Errorf("delivery = %d, want %d", got, want)
	}
	if got, want := len(order.Items()), 2; got != want {
		t.Fatalf("items = %d, want %d", got, want)
	}

	// The paid fixture transitions to PAID; the domain must allow it and record
	// exactly one history entry for the seeder to persist.
	if err := order.Transition(domain.StatusPaid, "system:seed", "seeded as paid", at.Add(90*time.Second)); err != nil {
		t.Fatalf("Transition(PAID): %v", err)
	}
	if got, want := order.Status(), domain.StatusPaid; got != want {
		t.Errorf("status after transition = %q, want %q", got, want)
	}
	if got, want := len(order.History()), 1; got != want {
		t.Errorf("history = %d, want %d", got, want)
	}
}

func TestCartTotalMinor(t *testing.T) {
	elc := demoProduct{ID: testID(1), SKU: "ELC-001", PriceMinor: 6_500_000}
	hse := demoProduct{ID: testID(2), SKU: "HSE-001", PriceMinor: 35_000}

	at := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	cart, err := domain.NewCart(testID(200), testID(201), at)
	if err != nil {
		t.Fatalf("NewCart(): %v", err)
	}
	if err := cart.AddItem(elc.ID, 1); err != nil {
		t.Fatalf("AddItem(elc): %v", err)
	}
	if err := cart.AddItem(hse.ID, 2); err != nil {
		t.Fatalf("AddItem(hse): %v", err)
	}

	want := elc.PriceMinor + 2*hse.PriceMinor
	if got := cartTotalMinor(cart, []demoProduct{elc, hse}); got != want {
		t.Errorf("cartTotalMinor = %d, want %d", got, want)
	}
}
