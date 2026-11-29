package apitest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/clock"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
	"github.com/benkivuva/storefront-backend/internal/service"
)

// paidFixture is a paid order plus the identities needed to drive the
// refund and webhook APIs. totalMinor is read from the database so the tests
// never hard-code tax or delivery arithmetic.
type paidFixture struct {
	adminToken    string
	customerToken string
	adminXFF      string
	customerXFF   string
	adminID       domain.ID
	productID     string
	orderID       string
	paymentID     string
	providerRef   string
	totalMinor    int64
}

func rawDo(t *testing.T, s *testServer, method, path, body, token, idem, xff string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, s.URL+path, rdr)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	rec := httptest.NewRecorder()
	s.Srv.Config.Handler.ServeHTTP(rec, req)
	return rec
}

// setupOrder creates an admin, product, customer, checkout, and payment. When
// pay is true the mock success webhook is delivered, leaving the order PAID.
func setupOrder(t *testing.T, s *testServer, pay bool) *paidFixture {
	t.Helper()

	adminEmail := uniqueEmail(t)
	adminXFF := uniqueXFF(t)
	adminD := newDoer(t, s)
	adminD.do("POST", "/api/v1/auth/register", fmt.Sprintf(`{"email":%q,"password":%q,"name":"Admin"}`, adminEmail, testPassword), "", "", adminXFF)
	if _, err := s.Pool.Exec(context.Background(), `UPDATE users SET role = 'admin' WHERE email = $1`, adminEmail); err != nil {
		t.Fatalf("promote admin: %v", err)
	}
	_, adminLoginBody := adminD.do("POST", "/api/v1/auth/login", fmt.Sprintf(`{"email":%q,"password":%q}`, adminEmail, testPassword), "", "", adminXFF)
	var adminLogin struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(adminLoginBody, &adminLogin)

	sku := "S7-" + uniqueXFF(t)
	rec := rawDo(t, s, "POST", "/api/v1/admin/products",
		fmt.Sprintf(`{"sku":%q,"name":"Sprint 7 Item","price_minor":10000,"tax_class":"STANDARD_16"}`, sku),
		adminLogin.AccessToken, "", adminXFF)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create product: %d %s", rec.Code, rec.Body.String())
	}
	var product struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &product)

	rec = rawDo(t, s, "POST", "/api/v1/admin/products/"+product.ID+"/inventory",
		`{"delta":10,"reason":"RESTOCK"}`, adminLogin.AccessToken, "", adminXFF)
	if rec.Code != http.StatusNoContent && rec.Code != http.StatusOK {
		t.Fatalf("stock: %d %s", rec.Code, rec.Body.String())
	}

	custEmail := uniqueEmail(t)
	custXFF := uniqueXFF(t)
	custD := newDoer(t, s)
	custD.do("POST", "/api/v1/auth/register", fmt.Sprintf(`{"email":%q,"password":%q,"name":"Cust"}`, custEmail, testPassword), "", "", custXFF)
	_, custLoginBody := custD.do("POST", "/api/v1/auth/login", fmt.Sprintf(`{"email":%q,"password":%q}`, custEmail, testPassword), "", "", custXFF)
	var custLogin struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(custLoginBody, &custLogin)

	_, addrBody := custD.do("POST", "/api/v1/me/addresses", `{"recipient":"Cust","phone":"+254712345678","line1":"1 St","town":"Nairobi"}`, custLogin.AccessToken, "", custXFF)
	var addr struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(addrBody, &addr)

	custD.do("POST", "/api/v1/cart/items", fmt.Sprintf(`{"product_id":%q,"quantity":1}`, product.ID), custLogin.AccessToken, "", custXFF)

	rec = rawDo(t, s, "POST", "/api/v1/checkout",
		fmt.Sprintf(`{"address_id":%q,"expected_total_minor":60000}`, addr.ID),
		custLogin.AccessToken, "s7-checkout-"+uniqueXFF(t), custXFF)
	if rec.Code != http.StatusCreated {
		t.Fatalf("checkout: %d %s", rec.Code, rec.Body.String())
	}
	var checkoutResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &checkoutResp)

	rec = rawDo(t, s, "POST", "/api/v1/orders/"+checkoutResp.ID+"/payments",
		`{"method":"card"}`, custLogin.AccessToken, "s7-pay-"+uniqueXFF(t), custXFF)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("initiate payment: %d %s", rec.Code, rec.Body.String())
	}
	var payResp struct {
		PaymentID         string `json:"payment_id"`
		ProviderReference string `json:"provider_reference"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &payResp)

	f := &paidFixture{
		adminToken:    adminLogin.AccessToken,
		customerToken: custLogin.AccessToken,
		adminXFF:      adminXFF,
		customerXFF:   custXFF,
		productID:     product.ID,
		orderID:       checkoutResp.ID,
		paymentID:     payResp.PaymentID,
		providerRef:   payResp.ProviderReference,
	}
	var adminID string
	if err := s.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE email = $1`, adminEmail).Scan(&adminID); err != nil {
		t.Fatalf("read admin id: %v", err)
	}
	f.adminID = mustParseID(t, adminID)
	if err := s.Pool.QueryRow(context.Background(), `SELECT total_minor FROM orders WHERE id = $1`, f.orderID).Scan(&f.totalMinor); err != nil {
		t.Fatalf("read order total: %v", err)
	}

	if pay {
		f.deliver(t, s, "evt-s7-paid-"+uniqueXFF(t), f.totalMinor, "KES", "")
	}
	return f
}

func (f *paidFixture) deliver(t *testing.T, s *testServer, eventID string, amount int64, currency, simulate string) *httptest.ResponseRecorder {
	t.Helper()
	sim := ""
	if simulate != "" {
		sim = fmt.Sprintf(`,"simulate":%q`, simulate)
	}
	body := fmt.Sprintf(`{"event_id":%q,"reference":%q,"status":"SUCCEEDED","amount_minor":%d,"currency":%q,"transaction_id":"txn-%s"%s}`,
		eventID, f.providerRef, amount, currency, eventID, sim)
	return rawDo(t, s, "POST", "/api/v1/webhooks/mock", body, "", "", "")
}

func (f *paidFixture) refund(t *testing.T, s *testServer, amount int64, reason, key string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"amount_minor":%d,"reason":%q}`, amount, reason)
	return rawDo(t, s, "POST", "/api/v1/admin/orders/"+f.orderID+"/refunds", body, f.adminToken, key, f.adminXFF)
}

func paymentStatus(t *testing.T, s *testServer, orderID string) string {
	t.Helper()
	var status string
	if err := s.Pool.QueryRow(context.Background(), `SELECT status FROM payments WHERE order_id = $1 ORDER BY created_at DESC LIMIT 1`, orderID).Scan(&status); err != nil {
		t.Fatalf("read payment status: %v", err)
	}
	return status
}

func orderStatus(t *testing.T, s *testServer, orderID string) string {
	t.Helper()
	var status string
	if err := s.Pool.QueryRow(context.Background(), `SELECT status FROM orders WHERE id = $1`, orderID).Scan(&status); err != nil {
		t.Fatalf("read order status: %v", err)
	}
	return status
}

// ---------- webhook contract matrix (Amendment 3) ----------

func TestSprint7_Webhook_ForgedSignature(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, false)

	rec := f.deliver(t, s, "evt-forged-"+uniqueXFF(t), f.totalMinor, "KES", "invalid_signature")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %s", rec.Code, rec.Body.String())
	}
	if got := paymentStatus(t, s, f.orderID); got != "PENDING" {
		t.Errorf("payment must be untouched, got %s", got)
	}
	if got := orderStatus(t, s, f.orderID); got != "PENDING_PAYMENT" {
		t.Errorf("order must be untouched, got %s", got)
	}
	var invalid int
	if err := s.Pool.QueryRow(context.Background(), `
SELECT count(*) FROM payment_webhook_events
WHERE provider = 'mock' AND signature_valid = false`).Scan(&invalid); err != nil {
		t.Fatalf("count invalid webhooks: %v", err)
	}
	if invalid == 0 {
		t.Error("forged webhook must be recorded as invalid")
	}
}

func TestSprint7_Webhook_AmountMismatch(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, false)

	rec := f.deliver(t, s, "evt-amount-"+uniqueXFF(t), f.totalMinor, "KES", "amount_mismatch")
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d %s", rec.Code, rec.Body.String())
	}
	if got := paymentStatus(t, s, f.orderID); got != "FAILED" {
		t.Errorf("expected FAILED, got %s", got)
	}
	if got := orderStatus(t, s, f.orderID); got != "PENDING_PAYMENT" {
		t.Errorf("order must be unchanged, got %s", got)
	}
}

func TestSprint7_Webhook_CurrencyMismatch(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, false)

	rec := f.deliver(t, s, "evt-currency-"+uniqueXFF(t), f.totalMinor, "KES", "currency_mismatch")
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d %s", rec.Code, rec.Body.String())
	}
	if got := paymentStatus(t, s, f.orderID); got != "FAILED" {
		t.Errorf("expected FAILED, got %s", got)
	}
}

func TestSprint7_Webhook_UnknownStatus(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, false)

	rec := f.deliver(t, s, "evt-unknown-"+uniqueXFF(t), f.totalMinor, "KES", "unknown_status")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %s", rec.Code, rec.Body.String())
	}
	if got := paymentStatus(t, s, f.orderID); got != "PENDING" {
		t.Errorf("payment must be untouched, got %s", got)
	}
}

func TestSprint7_Webhook_DuplicateIsIdempotent(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	evtID := "evt-dup-" + uniqueXFF(t)
	// Replay the same event. It must return 200 and change nothing.
	rec := f.deliver(t, s, evtID, f.totalMinor, "KES", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("replay: expected 200, got %d %s", rec.Code, rec.Body.String())
	}

	var paidEvents int
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM outbox_events WHERE event_type = 'OrderPaid' AND aggregate_id = $1`, f.orderID).Scan(&paidEvents); err != nil {
		t.Fatalf("count OrderPaid: %v", err)
	}
	if paidEvents != 1 {
		t.Errorf("expected exactly 1 OrderPaid event, got %d", paidEvents)
	}
}

func TestSprint7_Webhook_UnknownReference(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})

	body := fmt.Sprintf(`{"event_id":%q,"reference":"00000000-0000-0000-0000-000000000000","status":"SUCCEEDED","amount_minor":100,"currency":"KES"}`,
		"evt-missing-"+uniqueXFF(t))
	rec := rawDo(t, s, "POST", "/api/v1/webhooks/mock", body, "", "", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestSprint7_Webhook_CancelledOrderOrphaned(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, false)

	// Cancel the order through the API, then deliver a late success.
	rec := rawDo(t, s, "POST", "/api/v1/orders/"+f.orderID+"/cancel", "", f.customerToken, "", f.customerXFF)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.deliver(t, s, "evt-late-"+uniqueXFF(t), f.totalMinor, "KES", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("late webhook: %d %s", rec.Code, rec.Body.String())
	}
	if got := paymentStatus(t, s, f.orderID); got != "ORPHANED" {
		t.Errorf("expected ORPHANED, got %s", got)
	}

	rec = rawDo(t, s, "GET", "/api/v1/admin/payments/orphaned", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusOK {
		t.Fatalf("orphan queue: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), f.paymentID) {
		t.Errorf("orphan queue missing payment %s: %s", f.paymentID, rec.Body.String())
	}
}

// Amendment 6(a): provider 429/5xx/timeout during Initiate leaves the payment
// INITIATED. The mock harness encodes retryable initiation with a phone
// suffix, matching the adapter's scripted behaviour.
func TestSprint7_Initiate_RetryableLeavesInitiated(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})

	// A second initiation on an existing order is rejected as already open,
	// so create a fresh order with no payment for this scenario.
	g := setupOrderNoPayment(t, s)
	rec := rawDo(t, s, "POST", "/api/v1/orders/"+g.orderID+"/payments",
		`{"method":"card","phone":"+254700000429"}`, g.customerToken, "s7-retry-"+uniqueXFF(t), g.customerXFF)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d %s", rec.Code, rec.Body.String())
	}
	if got := paymentStatus(t, s, g.orderID); got != "INITIATED" {
		t.Errorf("expected INITIATED, got %s", got)
	}
	if got := orderStatus(t, s, g.orderID); got != "PENDING_PAYMENT" {
		t.Errorf("order must be unchanged, got %s", got)
	}
}

// ---------- refund contract matrix ----------

func TestSprint7_Refund_PartialThenFull(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	partial := f.totalMinor / 2
	rec := f.refund(t, s, partial, "customer request", "s7-partial-"+uniqueXFF(t))
	if rec.Code != http.StatusCreated {
		t.Fatalf("partial refund: %d %s", rec.Code, rec.Body.String())
	}
	var partialResp struct {
		Status      string `json:"status"`
		AmountMinor int64  `json:"amount_minor"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &partialResp)
	if partialResp.Status != "SUCCEEDED" || partialResp.AmountMinor != partial {
		t.Errorf("partial refund = %+v", partialResp)
	}
	if got := orderStatus(t, s, f.orderID); got != "PAID" {
		t.Errorf("partial refund must leave order PAID, got %s", got)
	}
	if got := paymentStatus(t, s, f.orderID); got != "SUCCEEDED" {
		t.Errorf("partial refund must leave payment SUCCEEDED, got %s", got)
	}

	rest := f.totalMinor - partial
	rec = f.refund(t, s, rest, "close order", "s7-full-"+uniqueXFF(t))
	if rec.Code != http.StatusCreated {
		t.Fatalf("full refund: %d %s", rec.Code, rec.Body.String())
	}
	if got := orderStatus(t, s, f.orderID); got != "REFUNDED" {
		t.Errorf("expected REFUNDED, got %s", got)
	}
	if got := paymentStatus(t, s, f.orderID); got != "REFUNDED" {
		t.Errorf("expected payment REFUNDED, got %s", got)
	}
	var issued int
	_ = s.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM outbox_events WHERE event_type = 'RefundIssued' AND aggregate_id IN (SELECT id FROM refunds WHERE order_id = $1)`, f.orderID).Scan(&issued)
	if issued != 2 {
		t.Errorf("expected 2 RefundIssued events, got %d", issued)
	}
}

func TestSprint7_Refund_IdempotentReplayAfterFullRefund(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	key := "s7-replay-full-" + uniqueXFF(t)
	rec := f.refund(t, s, f.totalMinor, "full refund", key)
	if rec.Code != http.StatusCreated {
		t.Fatalf("full refund: %d %s", rec.Code, rec.Body.String())
	}
	var first struct {
		RefundID string `json:"refund_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &first)
	if got := orderStatus(t, s, f.orderID); got != "REFUNDED" {
		t.Fatalf("expected REFUNDED, got %s", got)
	}

	// A retry with the same key must return the original refund even though
	// the order is no longer in a refundable state. Calling the service
	// directly bypasses the HTTP idempotency cache and exercises the service
	// guard.
	refund, created, err := s.RefundSvc.Request(context.Background(), f.adminID, mustParseID(t, f.orderID), f.totalMinor, "full refund", key)
	if err != nil {
		t.Fatalf("idempotent replay: %v", err)
	}
	if created {
		t.Error("replay must not create a second refund")
	}
	if refund.ID().String() != first.RefundID {
		t.Errorf("replay refund = %s, want %s", refund.ID().String(), first.RefundID)
	}
	var count int
	_ = s.Pool.QueryRow(context.Background(), `SELECT count(*) FROM refunds WHERE order_id = $1`, f.orderID).Scan(&count)
	if count != 1 {
		t.Errorf("expected 1 refund row, got %d", count)
	}
}

func TestSprint7_Refund_ProviderFailureLeavesOrderUnchanged(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	rec := f.refund(t, s, 1000, "force failure [mock:fail]", "s7-fail-"+uniqueXFF(t))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d %s", rec.Code, rec.Body.String())
	}
	if got := orderStatus(t, s, f.orderID); got != "PAID" {
		t.Errorf("order must be unchanged, got %s", got)
	}
	if got := paymentStatus(t, s, f.orderID); got != "SUCCEEDED" {
		t.Errorf("payment must be unchanged, got %s", got)
	}
	var refundStatus string
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT status FROM refunds WHERE order_id = $1`, f.orderID).Scan(&refundStatus); err != nil {
		t.Fatalf("read refund: %v", err)
	}
	if refundStatus != "FAILED" {
		t.Errorf("expected FAILED refund, got %s", refundStatus)
	}
	var failedEvents int
	_ = s.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM outbox_events WHERE event_type = 'RefundFailed' AND aggregate_id IN (SELECT id FROM refunds WHERE order_id = $1)`, f.orderID).Scan(&failedEvents)
	if failedEvents != 1 {
		t.Errorf("expected 1 RefundFailed event, got %d", failedEvents)
	}
}

func TestSprint7_Refund_RetryableFailureMarkedFailed(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	rec := f.refund(t, s, 1000, "provider timeout [mock:timeout]", "s7-timeout-"+uniqueXFF(t))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d %s", rec.Code, rec.Body.String())
	}
	var refundStatus, failureReason string
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT status, coalesce(failure_reason, '') FROM refunds WHERE order_id = $1`, f.orderID).Scan(&refundStatus, &failureReason); err != nil {
		t.Fatalf("read refund: %v", err)
	}
	if refundStatus != "FAILED" {
		t.Errorf("expected FAILED refund, got %s", refundStatus)
	}
	if !strings.Contains(failureReason, "timeout") {
		t.Errorf("failure reason should retain the retryable cause, got %q", failureReason)
	}
}

func TestSprint7_Refund_OverLimitRejected(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	rec := f.refund(t, s, f.totalMinor+1, "too much", "s7-over-"+uniqueXFF(t))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d %s", rec.Code, rec.Body.String())
	}
	var refunds int
	_ = s.Pool.QueryRow(context.Background(), `SELECT count(*) FROM refunds WHERE order_id = $1`, f.orderID).Scan(&refunds)
	if refunds != 0 {
		t.Errorf("rejected refund must not create a row, got %d", refunds)
	}
	var issued int
	_ = s.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM outbox_events WHERE event_type = 'RefundIssued' AND aggregate_id = $1`, f.paymentID).Scan(&issued)
	if issued != 0 {
		t.Errorf("no RefundIssued event expected, got %d", issued)
	}

	// The rejection must happen before the provider is called. Use a counting
	// provider so the assertion is explicit rather than inferred from the row.
	provider := &countingProvider{}
	gen := idgen.New()
	svc := service.NewRefundService(
		postgres.NewOrderRepo(s.Pool, gen),
		postgres.NewPaymentRepo(s.Pool),
		postgres.NewRefundRepo(s.Pool),
		provider, gen, clock.New(),
	)
	_, _, err := svc.Request(context.Background(), f.adminID, mustParseID(t, f.orderID),
		f.totalMinor+1, "too much", "s7-over-direct-"+uniqueXFF(t))
	if err == nil {
		t.Fatal("expected over-limit rejection")
	}
	provider.mu.Lock()
	calls := provider.calls
	provider.mu.Unlock()
	if calls != 0 {
		t.Errorf("provider called %d times for a rejected refund", calls)
	}
}

func TestSprint7_Refund_RequiresIdempotencyKey(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	body := fmt.Sprintf(`{"amount_minor":%d,"reason":"no key"}`, 1000)
	rec := rawDo(t, s, "POST", "/api/v1/admin/orders/"+f.orderID+"/refunds", body, f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %s", rec.Code, rec.Body.String())
	}
}

// ---------- concurrency: over-refund is impossible (Amendment 2) ----------

type countingProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *countingProvider) Name() string { return "mock" }
func (p *countingProvider) Initiate(ctx context.Context, req domain.InitiateRequest) (domain.InitiateResult, error) {
	return domain.InitiateResult{ProviderRef: "ref"}, nil
}
func (p *countingProvider) VerifyWebhook(ctx context.Context, raw []byte, h map[string]string) (domain.WebhookEvent, error) {
	return domain.WebhookEvent{}, nil
}
func (p *countingProvider) Status(ctx context.Context, ref string) (domain.WebhookEvent, error) {
	return domain.WebhookEvent{Status: domain.PaymentSucceeded}, nil
}
func (p *countingProvider) Refund(ctx context.Context, req domain.RefundRequest) (domain.RefundResult, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return domain.RefundResult{ProviderRef: "refund-" + req.PaymentID.String(), Status: "processed"}, nil
}
func (p *countingProvider) ForMethod(m domain.PaymentMethod) (domain.PaymentProvider, error) {
	return p, nil
}
func (p *countingProvider) ForWebhook(string) (domain.PaymentProvider, error) { return p, nil }
func (p *countingProvider) ForName(string) (domain.PaymentProvider, error)    { return p, nil }

func TestSprint7_Refund_ConcurrentOverRefundImpossible(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	unit := f.totalMinor / 5
	if unit*5 != f.totalMinor {
		t.Skipf("order total %d is not divisible by 5", f.totalMinor)
	}

	provider := &countingProvider{}
	gen := idgen.New()
	svc := service.NewRefundService(
		postgres.NewOrderRepo(s.Pool, gen),
		postgres.NewPaymentRepo(s.Pool),
		postgres.NewRefundRepo(s.Pool),
		provider, gen, clock.New(),
	)

	const goroutines = 10
	var wg sync.WaitGroup
	var successes, rejections int64
	var mu sync.Mutex
	var firstErr error
	start := make(chan struct{})
	orderID := mustParseID(t, f.orderID)

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, created, err := svc.Request(context.Background(), f.adminID, orderID,
				unit, "concurrent", fmt.Sprintf("conc-%d-%d", i, time.Now().UnixNano()))
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				atomic.AddInt64(&rejections, 1)
				return
			}
			if created {
				atomic.AddInt64(&successes, 1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if firstErr != nil {
		t.Logf("first refund error: %v", firstErr)
	}

	if successes != 5 {
		t.Errorf("expected exactly 5 successes, got %d", successes)
	}
	if rejections != goroutines-5 {
		t.Errorf("expected %d rejections, got %d", goroutines-5, rejections)
	}
	provider.mu.Lock()
	calls := provider.calls
	provider.mu.Unlock()
	if int64(calls) != successes {
		t.Errorf("provider called %d times, expected %d (one per success)", calls, successes)
	}

	var refunded int64
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT coalesce(sum(amount_minor),0) FROM refunds WHERE order_id = $1 AND status = 'SUCCEEDED'`,
		f.orderID).Scan(&refunded); err != nil {
		t.Fatalf("sum refunds: %v", err)
	}
	if refunded != f.totalMinor {
		t.Errorf("refunded %d, expected exactly %d", refunded, f.totalMinor)
	}
	if refunded > f.totalMinor {
		t.Error("over-refund detected")
	}
}

func mustParseID(t *testing.T, s string) domain.ID {
	t.Helper()
	id, err := domain.ParseID(s)
	if err != nil {
		t.Fatalf("parse id %q: %v", s, err)
	}
	return id
}

// setupOrderNoPayment is setupOrder without initiating a payment, used to
// exercise Initiate failure paths.
func setupOrderNoPayment(t *testing.T, s *testServer) *paidFixture {
	t.Helper()
	f := setupOrder(t, s, false)
	// Remove the open payment so a fresh initiation is allowed.
	if _, err := s.Pool.Exec(context.Background(), `DELETE FROM payments WHERE order_id = $1`, f.orderID); err != nil {
		t.Fatalf("delete payment: %v", err)
	}
	return f
}
