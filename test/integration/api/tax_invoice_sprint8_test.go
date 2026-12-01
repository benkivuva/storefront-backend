package apitest

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

func TestSprint8_TaxInvoiceAdminAPI(t *testing.T) {
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	// No invoice yet.
	rec := rawDo(t, s, "GET", "/api/v1/admin/orders/"+f.orderID+"/tax-invoice", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "TAX_INVOICE_NOT_FOUND") {
		t.Fatalf("missing invoice = %d %s", rec.Code, rec.Body.String())
	}

	// Customer cannot read the admin surface.
	rec = rawDo(t, s, "GET", "/api/v1/admin/orders/"+f.orderID+"/tax-invoice", "", f.customerToken, "", f.customerXFF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("customer read = %d, want 403", rec.Code)
	}

	orderID, err := domain.ParseID(f.orderID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(context.Background(),
		`UPDATE order_items SET etims_item_code = 'ITEM-1' WHERE order_id = $1`, [16]byte(orderID)); err != nil {
		t.Fatal(err)
	}
	inv, err := s.TaxInvoiceSvc.EnsureSaleInvoice(context.Background(), orderID)
	if err != nil {
		t.Fatalf("ensure sale: %v", err)
	}

	rec = rawDo(t, s, "GET", "/api/v1/admin/orders/"+f.orderID+"/tax-invoice", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusOK {
		t.Fatalf("get invoice = %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		ETIMSStatus string `json:"etims_status"`
		Sale        struct {
			Status   string `json:"status"`
			Provider string `json:"provider_reference"`
		} `json:"sale"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.ETIMSStatus != "ISSUED" || body.Sale.Status != "ISSUED" || body.Sale.Provider == "" {
		t.Fatalf("unexpected invoice body: %s", rec.Body.String())
	}

	// Retrying an issued invoice is a conflict.
	rec = rawDo(t, s, "POST", "/api/v1/admin/orders/"+f.orderID+"/tax-invoice/retry", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "TAX_INVOICE_ALREADY_ISSUED") {
		t.Fatalf("retry issued = %d %s", rec.Code, rec.Body.String())
	}
	rec = rawDo(t, s, "POST", "/api/v1/admin/tax-invoices/"+inv.ID.String()+"/retry", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusConflict {
		t.Fatalf("retry invoice = %d %s", rec.Code, rec.Body.String())
	}

	// Queue list with a filter and a limit.
	rec = rawDo(t, s, "GET", "/api/v1/admin/tax-invoices?status=ISSUED&limit=1", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Invoices []struct {
			ID string `json:"id"`
		} `json:"invoices"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Invoices) != 1 {
		t.Fatalf("list returned %d invoices", len(list.Invoices))
	}

	// Invalid filters are rejected before the repository.
	rec = rawDo(t, s, "GET", "/api/v1/admin/tax-invoices?status=NOPE", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d", rec.Code)
	}
	rec = rawDo(t, s, "GET", "/api/v1/admin/tax-invoices?limit=500", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit = %d", rec.Code)
	}
}

func TestSprint8_TaxInvoiceRetryFailedIsAudited(t *testing.T) {
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)
	orderID, _ := domain.ParseID(f.orderID)

	// No item code makes the first attempt a permanent, actionable failure.
	inv, err := s.TaxInvoiceSvc.EnsureSaleInvoice(context.Background(), orderID)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Status != domain.TaxInvoiceFailed {
		t.Fatalf("status = %s, want FAILED", inv.Status)
	}

	rec := rawDo(t, s, "POST", "/api/v1/admin/orders/"+f.orderID+"/tax-invoice/retry", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("retry failed invoice = %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Status != "PENDING" {
		t.Fatalf("retried status = %s", body.Status)
	}

	var actions int
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_log WHERE action = 'tax_invoice.retry' AND entity_id = $1`,
		inv.ID.String()).Scan(&actions); err != nil {
		t.Fatal(err)
	}
	if actions != 1 {
		t.Fatalf("audit entries = %d, want 1", actions)
	}
}
