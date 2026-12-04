package dto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/service"
)

func TestFromDataSubjectExport_OmitsSecretsAndPayloads(t *testing.T) {
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	userID, _ := domain.ParseID("11111111-1111-7111-8111-111111111111")
	orderID, _ := domain.ParseID("22222222-2222-7222-8222-222222222222")
	invoiceID, _ := domain.ParseID("33333333-3333-7333-8333-333333333333")

	user, err := domain.NewUser(userID, "buyer@example.com", "bcrypt-secret-hash", "Buyer", domain.RoleCustomer, "", now)
	if err != nil {
		t.Fatal(err)
	}
	price, _ := domain.New(1160, domain.KES)
	order, err := domain.NewOrder(orderID, userID, domain.ID{}, []domain.OrderItemSnapshot{{
		ProductID: domain.ID{0x01}, SKU: "SKU", ProductName: "Widget", Quantity: 1,
		UnitPrice: price, TaxClass: domain.TaxStandard16, TaxRateBp: 1600,
		LineVat: price, LineGrossMinor: 1160,
	}}, price, now, now)
	if err != nil {
		t.Fatal(err)
	}
	invoice, err := domain.RehydrateTaxInvoice(domain.TaxInvoice{
		ID: invoiceID, OrderID: orderID, Kind: domain.TaxInvoiceSale,
		Status: domain.TaxInvoiceIssued, Currency: "KES", AmountMinor: 1160, TaxMinor: 160,
		ProviderRef: "KRA-1", ReceiptSignature: "secret-signature", QRPayload: "secret-qr",
		RequestPayload: []byte(`{"buyer":"Buyer"}`), ResponsePayload: []byte(`{"raw":true}`),
		CreatedAt: now, IssuedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := json.Marshal(FromDataSubjectExport(&service.DataSubjectExport{
		User:   user,
		Orders: []service.DataSubjectOrder{{Order: order, TaxInvoices: []*domain.TaxInvoice{invoice}}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, forbidden := range []string{"bcrypt-secret-hash", "secret-signature", "secret-qr", "RequestPayload", "buyer\":\"Buyer"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("export leaked %q: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, "KRA-1") {
		t.Errorf("export should include the tax-invoice reference: %s", body)
	}
}
