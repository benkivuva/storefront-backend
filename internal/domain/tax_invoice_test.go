package domain

import (
	"errors"
	"testing"
	"time"
)

func testTaxInvoice(t *testing.T, kind TaxInvoiceKind) *TaxInvoice {
	t.Helper()
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	refund := ID{}
	if kind == TaxInvoiceCreditNote {
		refund = ID{0x02}
	}
	inv, err := NewTaxInvoice(ID{0x01}, ID{0x03}, refund, kind, "KES", 11600, 1600, now)
	if err != nil {
		t.Fatalf("NewTaxInvoice: %v", err)
	}
	return inv
}

func TestTaxInvoiceTransitions(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)

	t.Run("pending to issued is terminal", func(t *testing.T) {
		inv := testTaxInvoice(t, TaxInvoiceSale)
		if err := inv.MarkIssued(IssuedInvoice{ProviderRef: "KRA-1", ProviderInvoiceNumber: "INV-1"}, now); err != nil {
			t.Fatal(err)
		}
		if inv.Status != TaxInvoiceIssued {
			t.Fatalf("status = %s", inv.Status)
		}
		if err := inv.MarkIssued(IssuedInvoice{ProviderRef: "KRA-2"}, now); !errors.Is(err, ErrTaxInvoiceAlreadyIssued) {
			t.Fatalf("second issue err = %v", err)
		}
		if err := inv.MarkFailed("boom", now); !errors.Is(err, ErrTaxInvoiceAlreadyIssued) {
			t.Fatalf("fail after issue err = %v", err)
		}
	})

	t.Run("failed requires an error", func(t *testing.T) {
		inv := testTaxInvoice(t, TaxInvoiceSale)
		if err := inv.MarkFailed("", now); !errors.Is(err, ErrTaxInvoiceEmptyError) {
			t.Fatalf("empty reason err = %v", err)
		}
		if err := inv.MarkFailed("ITEM_CODE_MISSING SKU-1", now); err != nil {
			t.Fatal(err)
		}
		if inv.Status != TaxInvoiceFailed || inv.LastError == "" {
			t.Fatalf("unexpected failed state: %+v", inv)
		}
	})

	t.Run("retry schedule increments attempts", func(t *testing.T) {
		inv := testTaxInvoice(t, TaxInvoiceSale)
		if err := inv.ScheduleRetry("429", now.Add(time.Minute), now); err != nil {
			t.Fatal(err)
		}
		if inv.Attempts != 1 || inv.Status != TaxInvoicePending {
			t.Fatalf("attempts=%d status=%s", inv.Attempts, inv.Status)
		}
		if err := inv.ScheduleRetry("500", now.Add(2*time.Minute), now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if inv.Attempts != 2 {
			t.Fatalf("attempts = %d", inv.Attempts)
		}
	})

	t.Run("pause and reset", func(t *testing.T) {
		inv := testTaxInvoice(t, TaxInvoiceSale)
		if err := inv.MarkPaused("provider outage", now.Add(time.Hour), now); err != nil {
			t.Fatal(err)
		}
		if inv.Status != TaxInvoicePaused || inv.Attempts != 1 {
			t.Fatalf("paused state: %s attempts=%d", inv.Status, inv.Attempts)
		}
		if err := inv.ResetForRetry(now.Add(2 * time.Hour)); err != nil {
			t.Fatal(err)
		}
		if inv.Status != TaxInvoicePending || inv.Attempts != 0 || inv.LastError != "" {
			t.Fatalf("reset state: %+v", inv)
		}
	})

	t.Run("pending cannot be reset", func(t *testing.T) {
		inv := testTaxInvoice(t, TaxInvoiceSale)
		if err := inv.ResetForRetry(now); !errors.Is(err, ErrTaxInvoiceNotRetryable) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("kind ref invariants", func(t *testing.T) {
		if _, err := NewTaxInvoice(ID{0x01}, ID{0x02}, ID{0x03}, TaxInvoiceSale, "KES", 1, 0, now); !errors.Is(err, ErrSaleWithRefund) {
			t.Fatalf("sale with refund err = %v", err)
		}
		if _, err := NewTaxInvoice(ID{0x01}, ID{0x02}, ID{}, TaxInvoiceCreditNote, "KES", 1, 0, now); !errors.Is(err, ErrCreditNoteWithoutRefund) {
			t.Fatalf("credit note without refund err = %v", err)
		}
	})
}

func TestAllocateCreditLinesMultiTaxClass(t *testing.T) {
	lines := []InvoiceLine{
		{ItemCode: "A", Description: "standard", Quantity: 1, UnitPriceMinor: 10000, GrossMinor: 10000, TaxClass: TaxStandard16, TaxRateBp: 1600, VATMinor: 1379},
		{ItemCode: "B", Description: "zero", Quantity: 3, UnitPriceMinor: 3333, GrossMinor: 9999, TaxClass: TaxZeroRated, TaxRateBp: 0, VATMinor: 0},
		{ItemCode: "C", Description: "exempt", Quantity: 1, UnitPriceMinor: 5001, GrossMinor: 5001, TaxClass: TaxExempt, TaxRateBp: 0, VATMinor: 0},
	}

	const refund = 7777
	got, err := AllocateCreditLines(lines, refund, KES)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(lines) {
		t.Fatalf("lines = %d, want %d", len(got), len(lines))
	}
	var sum, vatSum int64
	for i, line := range got {
		sum += line.GrossMinor
		vatSum += line.VATMinor
		gross, _ := New(line.GrossMinor, KES)
		_, wantVAT, err := ExtractVAT(gross, line.TaxRateBp)
		if err != nil {
			t.Fatal(err)
		}
		if line.VATMinor != wantVAT.AmountMinor() {
			t.Fatalf("line %d vat = %d, want %d", i, line.VATMinor, wantVAT.AmountMinor())
		}
	}
	if sum != refund {
		t.Fatalf("allocated sum = %d, want %d", sum, refund)
	}
	if vatSum == 0 {
		t.Fatal("expected VAT on the standard-rated portion")
	}

	// Deterministic: the same input yields the same allocation.
	again, _ := AllocateCreditLines(lines, refund, KES)
	for i := range got {
		if got[i].GrossMinor != again[i].GrossMinor {
			t.Fatalf("allocation is not deterministic at line %d", i)
		}
	}
}

func TestAllocateCreditLinesFullRefundMirrorsOriginal(t *testing.T) {
	lines := []InvoiceLine{
		{ItemCode: "A", Quantity: 1, GrossMinor: 10000, TaxRateBp: 1600, VATMinor: 1379},
		{ItemCode: "B", Quantity: 2, GrossMinor: 5000, TaxRateBp: 0, VATMinor: 0},
	}
	got, err := AllocateCreditLines(lines, 15000, KES)
	if err != nil {
		t.Fatal(err)
	}
	for i := range lines {
		if got[i] != lines[i] {
			t.Fatalf("full refund line %d changed: %+v vs %+v", i, got[i], lines[i])
		}
	}
}

func TestAllocateCreditLinesRejectsZeroGross(t *testing.T) {
	_, err := AllocateCreditLines([]InvoiceLine{{ItemCode: "A"}}, 100, KES)
	if err == nil {
		t.Fatal("expected error for zero-gross lines")
	}
}
