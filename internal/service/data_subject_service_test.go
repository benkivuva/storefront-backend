package service

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type stubUsers struct {
	domain.UserRepository
	user domain.User
	err  error
}

func (s stubUsers) FindByID(context.Context, domain.ID) (domain.User, error) {
	return s.user, s.err
}

type stubAddresses struct {
	domain.AddressRepository
	addresses []domain.Address
}

func (s stubAddresses) ListByUser(context.Context, domain.ID) ([]domain.Address, error) {
	return s.addresses, nil
}

type stubOrders struct {
	domain.OrderRepository
	orders []*domain.Order
}

func (s stubOrders) ListByUser(context.Context, domain.ID) ([]*domain.Order, error) {
	return s.orders, nil
}

type stubPayments struct {
	domain.PaymentRepository
	payments []*domain.Payment
}

func (s stubPayments) ListByOrder(context.Context, domain.ID) ([]*domain.Payment, error) {
	return s.payments, nil
}

type stubRefunds struct {
	domain.RefundRepository
	refunds []*domain.Refund
}

func (s stubRefunds) ListByOrder(context.Context, domain.ID) ([]*domain.Refund, error) {
	return s.refunds, nil
}

type stubInvoices struct {
	domain.TaxInvoiceRepository
	invoices []*domain.TaxInvoice
}

func (s stubInvoices) List(context.Context, domain.TaxInvoiceFilter, int, time.Time) ([]*domain.TaxInvoice, error) {
	return s.invoices, nil
}

type stubSubject struct {
	domain.DataSubjectRepository
	userID    domain.ID
	anonEmail string
	hash      string
	audit     domain.AuditEntry
	changed   bool
	err       error
}

func (s *stubSubject) AnonymiseUser(_ context.Context, userID domain.ID, anonEmail, passwordHash string, _ time.Time, audit domain.AuditEntry) (bool, error) {
	s.userID = userID
	s.anonEmail = anonEmail
	s.hash = passwordHash
	s.audit = audit
	return s.changed, s.err
}

type stubHasher struct{}

func (stubHasher) Hash(password string) (string, error) { return "hashed:" + password, nil }
func (stubHasher) Verify(password, encoded string) (bool, bool, error) {
	return false, false, nil
}

type stubIDs struct{ next domain.ID }

func (s *stubIDs) NewID() domain.ID { return s.next }

func TestDataSubjectExport_AssemblesAllowlistedRecords(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	userID := mustID(t, "11111111-1111-7111-8111-111111111111")
	orderID := mustID(t, "22222222-2222-7222-8222-222222222222")
	paymentID := mustID(t, "33333333-3333-7333-8333-333333333333")
	refundID := mustID(t, "44444444-4444-7444-8444-444444444444")
	invoiceID := mustID(t, "55555555-5555-7555-8555-555555555555")

	user, err := domain.RehydrateUser(domain.UserRecord{
		ID: userID, Email: "buyer@example.com", PasswordHash: "secret-hash",
		Name: "Buyer", Role: domain.RoleCustomer, IsActive: true,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	addr, err := domain.RehydrateAddress(domain.AddressRecord{
		ID: mustID(t, "66666666-6666-7666-8666-666666666666"), UserID: userID,
		Recipient: "Buyer", PhoneE164: "+254712345678", Line1: "1 Main",
		Town: "Nairobi", CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	price, _ := domain.New(1160, domain.KES)
	order, err := domain.NewOrder(orderID, userID, addr.ID(), []domain.OrderItemSnapshot{{
		ProductID: mustID(t, "77777777-7777-7777-8777-777777777777"),
		SKU:       "SKU-1", ProductName: "Widget", Quantity: 1,
		UnitPrice: price, TaxClass: domain.TaxStandard16, TaxRateBp: 1600,
		LineVat: price, LineGrossMinor: 1160,
	}}, price, now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	order.SetOrderNumber(42)

	payment, _ := domain.NewPayment(paymentID, orderID, "paystack", domain.MethodCard, 1160, "KES", now)
	refund, _ := domain.NewRefund(refundID, paymentID, orderID, 500, "KES", "damaged", userID, "idem-1", now)
	invoice, err := domain.RehydrateTaxInvoice(domain.TaxInvoice{
		ID: invoiceID, OrderID: orderID, Kind: domain.TaxInvoiceSale,
		Status: domain.TaxInvoiceIssued, Currency: "KES", AmountMinor: 1160,
		TaxMinor: 160, ProviderRef: "KRA-1", ProviderInvoiceNumber: "INV-1",
		ReceiptSignature: "secret-signature", QRPayload: "secret-qr",
		RequestPayload: []byte(`{"name":"Buyer"}`), CreatedAt: now, IssuedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	svc := NewDataSubjectService(
		stubUsers{user: user}, stubAddresses{addresses: []domain.Address{addr}},
		stubOrders{orders: []*domain.Order{order}}, stubPayments{payments: []*domain.Payment{payment}},
		stubRefunds{refunds: []*domain.Refund{refund}}, stubInvoices{invoices: []*domain.TaxInvoice{invoice}},
		&stubSubject{}, stubHasher{}, &stubIDs{}, retentionClock{now: now},
	)

	export, err := svc.Export(context.Background(), userID)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if export.User.Email() != "buyer@example.com" {
		t.Errorf("email = %q", export.User.Email())
	}
	if len(export.Addresses) != 1 || len(export.Orders) != 1 {
		t.Fatalf("addresses=%d orders=%d", len(export.Addresses), len(export.Orders))
	}
	got := export.Orders[0]
	if len(got.Payments) != 1 || len(got.Refunds) != 1 || len(got.TaxInvoices) != 1 {
		t.Fatalf("payments=%d refunds=%d invoices=%d", len(got.Payments), len(got.Refunds), len(got.TaxInvoices))
	}
}

func TestDataSubjectAnonymise_UsesAnonEmailAndAudit(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	userID := mustID(t, "11111111-1111-7111-8111-111111111111")
	actorID := mustID(t, "99999999-9999-7999-8999-999999999999")
	subject := &stubSubject{changed: true}
	newID := mustID(t, "aaaaaaaa-aaaa-7aaa-8aaa-aaaaaaaaaaaa")
	svc := NewDataSubjectService(
		stubUsers{}, stubAddresses{}, stubOrders{}, stubPayments{}, stubRefunds{},
		stubInvoices{}, subject, stubHasher{}, &stubIDs{next: newID}, retentionClock{now: now},
	)

	changed, err := svc.Anonymise(context.Background(), userID, actorID, netip.MustParseAddr("9.9.9.9"))
	if err != nil {
		t.Fatalf("Anonymise: %v", err)
	}
	if !changed {
		t.Fatal("changed = false, want true")
	}
	if subject.anonEmail != "anon+"+userID.String()+"@invalid" {
		t.Errorf("anon email = %q", subject.anonEmail)
	}
	if subject.hash != "hashed:"+newID.String() {
		t.Errorf("hash = %q", subject.hash)
	}
	if subject.audit.Actor != actorID || subject.audit.Action != "user_anonymised" ||
		subject.audit.EntityType != "user" || subject.audit.EntityID != userID.String() {
		t.Errorf("audit = %+v", subject.audit)
	}
	if len(subject.audit.Before) != 0 || len(subject.audit.After) != 0 {
		t.Error("audit must not carry PII")
	}
	if subject.audit.At != now {
		t.Errorf("audit time = %v", subject.audit.At)
	}
}
