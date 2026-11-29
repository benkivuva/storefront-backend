package paystack_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/payments/paystack"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

const testSecret = "sk_test_contract"

func newProvider(t *testing.T, handler http.Handler) (*paystack.Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	p, err := paystack.NewProvider(paystack.Config{
		SecretKey:   testSecret,
		BaseURL:     srv.URL,
		CallbackURL: "https://shop.example.com/return",
		HTTPClient:  &http.Client{Timeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	return p, srv
}

func sign(body []byte) string {
	mac := hmac.New(sha512.New, []byte(testSecret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestInitiate_CardRedirect(t *testing.T) {
	var gotPath, gotAuth string
	var payload map[string]any
	p, _ := newProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		_, _ = w.Write([]byte(`{"status":true,"message":"ok","data":{
			"authorization_url":"https://checkout.paystack.com/abc",
			"access_code":"abc","reference":"ref-1","status":"pending"}}`))
	}))

	res, err := p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02},
		AmountMinor: 10000, Currency: "KES", Method: domain.MethodCard,
		Email: "buyer@example.com", Reference: "ref-1",
	})
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	if gotPath != "/transaction/initialize" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer "+testSecret {
		t.Errorf("auth = %q", gotAuth)
	}
	if payload["callback_url"] != "https://shop.example.com/return" {
		t.Errorf("callback_url = %v", payload["callback_url"])
	}
	if res.ProviderRef != "ref-1" || res.NextAction.Type != "redirect" {
		t.Errorf("result = %+v", res)
	}
}

func TestInitiate_AirtelMoneyUsesCharge(t *testing.T) {
	var gotPath string
	var payload map[string]any
	p, _ := newProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		_, _ = w.Write([]byte(`{"status":true,"data":{"reference":"ref-2","status":"send_otp"}}`))
	}))

	res, err := p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02},
		AmountMinor: 5000, Currency: "KES", Method: domain.MethodAirtelMoney,
		CustomerPhone: "+254712345678", Reference: "ref-2",
	})
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	if gotPath != "/charge" {
		t.Errorf("path = %q", gotPath)
	}
	mm, ok := payload["mobile_money"].(map[string]any)
	if !ok || mm["provider"] != "airtel" || mm["phone"] != "254712345678" {
		t.Errorf("mobile_money = %v", payload["mobile_money"])
	}
	if res.NextAction.Type != "await_prompt" {
		t.Errorf("next action = %+v", res.NextAction)
	}
}

func TestInitiate_RetryableStatuses(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			p, _ := newProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
			}))
			_, err := p.Initiate(context.Background(), domain.InitiateRequest{
				PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02}, AmountMinor: 100, Currency: "KES",
				Method: domain.MethodCard, Reference: "ref",
			})
			if err == nil {
				t.Fatal("expected error")
			}
			if !domain.IsRetryable(err) {
				t.Errorf("expected retryable, got %v", err)
			}
		})
	}
}

func TestInitiate_RejectedIsTerminal(t *testing.T) {
	p, _ := newProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":false,"message":"bad amount"}`))
	}))
	_, err := p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02}, AmountMinor: 100, Currency: "KES",
		Method: domain.MethodCard, Reference: "ref",
	})
	if err == nil || domain.IsRetryable(err) {
		t.Fatalf("expected terminal error, got %v", err)
	}
}

func TestVerifyWebhook_ValidSignature(t *testing.T) {
	p, _ := newProvider(t, http.NotFoundHandler())
	body := []byte(`{"event":"charge.success","data":{"id":123,"reference":"ref-1","status":"success","amount":10000,"currency":"KES"}}`)
	evt, err := p.VerifyWebhook(context.Background(), body, map[string]string{
		"x-paystack-signature": sign(body),
	})
	if err != nil {
		t.Fatalf("VerifyWebhook: %v", err)
	}
	if evt.Status != domain.PaymentSucceeded || evt.ProviderRef != "ref-1" || evt.AmountMinor != 10000 {
		t.Errorf("event = %+v", evt)
	}
	if evt.ProviderEventID != "charge.success:123" {
		t.Errorf("event id = %q", evt.ProviderEventID)
	}
}

func TestVerifyWebhook_ForgedSignature(t *testing.T) {
	p, _ := newProvider(t, http.NotFoundHandler())
	body := []byte(`{"event":"charge.success","data":{"reference":"ref-1","status":"success"}}`)
	_, err := p.VerifyWebhook(context.Background(), body, map[string]string{
		"x-paystack-signature": sign([]byte("different")),
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !isInvalidSignature(err) {
		t.Fatalf("expected invalid signature, got %v", err)
	}
}

func TestVerifyWebhook_UnknownEventIgnored(t *testing.T) {
	p, _ := newProvider(t, http.NotFoundHandler())
	body := []byte(`{"event":"subscription.create","data":{"id":9,"reference":"ref-1","status":"success"}}`)
	evt, err := p.VerifyWebhook(context.Background(), body, map[string]string{
		"x-paystack-signature": sign(body),
	})
	if err != nil {
		t.Fatalf("VerifyWebhook: %v", err)
	}
	if !evt.Ignored {
		t.Error("expected ignored event")
	}
}

func TestVerifyWebhook_MissingReference(t *testing.T) {
	p, _ := newProvider(t, http.NotFoundHandler())
	body := []byte(`{"event":"charge.success","data":{"id":9,"status":"success"}}`)
	_, err := p.VerifyWebhook(context.Background(), body, map[string]string{
		"x-paystack-signature": sign(body),
	})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestStatus_Mapping(t *testing.T) {
	cases := []struct {
		status string
		want   domain.PaymentStatus
	}{
		{"success", domain.PaymentSucceeded},
		{"failed", domain.PaymentFailed},
		{"abandoned", domain.PaymentFailed},
		{"reversed", domain.PaymentRefunded},
		{"pending", domain.PaymentPending},
		{"ongoing", domain.PaymentPending},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			p, _ := newProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(r.URL.Path, "/transaction/verify/") {
					t.Errorf("path = %q", r.URL.Path)
				}
				_, _ = w.Write([]byte(`{"status":true,"data":{"status":"` + tc.status + `","reference":"ref-1","amount":100,"currency":"KES","id":1}}`))
			}))
			evt, err := p.Status(context.Background(), "ref-1")
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			if evt.Status != tc.want {
				t.Errorf("status = %s, want %s", evt.Status, tc.want)
			}
		})
	}
}

func TestStatus_UnknownIsRetryable(t *testing.T) {
	p, _ := newProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":true,"data":{"status":"wat","reference":"ref-1","amount":100,"currency":"KES"}}`))
	}))
	_, err := p.Status(context.Background(), "ref-1")
	if err == nil || !domain.IsRetryable(err) {
		t.Fatalf("expected retryable error, got %v", err)
	}
}

func TestRefund_Success(t *testing.T) {
	var payload map[string]any
	p, _ := newProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/refund" {
			t.Errorf("path = %q", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		_, _ = w.Write([]byte(`{"status":true,"data":{"id":77,"status":"processed","reference":"refund-1"}}`))
	}))
	res, err := p.Refund(context.Background(), domain.RefundRequest{
		PaymentID: domain.ID{0x01}, AmountMinor: 5000, Currency: "KES",
		ProviderRef: "ref-1", Reason: "customer request",
	})
	if err != nil {
		t.Fatalf("Refund: %v", err)
	}
	if res.ProviderRef != "refund-1" || res.Status != "processed" {
		t.Errorf("result = %+v", res)
	}
	if payload["transaction"] != "ref-1" || payload["amount"] != float64(5000) {
		t.Errorf("payload = %v", payload)
	}
}

func TestRefund_Retryable(t *testing.T) {
	p, _ := newProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	_, err := p.Refund(context.Background(), domain.RefundRequest{
		PaymentID: domain.ID{0x01}, AmountMinor: 5000, Currency: "KES", ProviderRef: "ref-1",
	})
	if err == nil || !domain.IsRetryable(err) {
		t.Fatalf("expected retryable, got %v", err)
	}
}

func TestRefund_RejectedIsTerminal(t *testing.T) {
	p, _ := newProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	_, err := p.Refund(context.Background(), domain.RefundRequest{
		PaymentID: domain.ID{0x01}, AmountMinor: 5000, Currency: "KES", ProviderRef: "ref-1",
	})
	if err == nil || domain.IsRetryable(err) {
		t.Fatalf("expected terminal, got %v", err)
	}
}

func isInvalidSignature(err error) bool {
	return strings.Contains(err.Error(), domain.ErrInvalidWebhookSignature.Error())
}
