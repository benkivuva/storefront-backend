package daraja_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/payments/daraja"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

const (
	testKey      = "consumer-key"
	testSecret   = "consumer-secret"
	testShort    = "174379"
	testPasskey  = "passkey"
	testToken    = "callback-token-0123456789abcdef"
	testOAuth    = "oauth-token"
	testCallback = "https://api.example.com"
)

func newProvider(t *testing.T, handler http.Handler) (*daraja.Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	p, err := daraja.NewProvider(daraja.Config{
		ConsumerKey:        testKey,
		ConsumerSecret:     testSecret,
		Shortcode:          testShort,
		Passkey:            testPasskey,
		BaseURL:            srv.URL,
		CallbackBaseURL:    testCallback,
		CallbackPathToken:  testToken,
		AllowedIPs:         []netip.Prefix{netip.MustParsePrefix("196.201.214.0/24")},
		InitiatorName:      "initiator",
		SecurityCredential: "credential",
		HTTPClient:         &http.Client{Timeout: 5 * time.Second},
		Now:                func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	return p, srv
}

func oauthAnd(t *testing.T, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/v1/generate" {
			if user, pass, ok := r.BasicAuth(); !ok || user != testKey || pass != testSecret {
				t.Errorf("bad basic auth")
			}
			_, _ = w.Write([]byte(`{"access_token":"` + testOAuth + `","expires_in":"3599"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testOAuth {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		next(w, r)
	}
}

func TestInitiate_STKPush(t *testing.T) {
	var body map[string]any
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mpesa/stkpush/v1/processrequest" {
			t.Errorf("path = %q", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"MerchantRequestID":"m1","CheckoutRequestID":"ws_CO_1","ResponseCode":"0","ResponseDescription":"ok"}`))
	}))

	res, err := p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02},
		AmountMinor: 1500, Currency: "KES", Method: domain.MethodMpesa,
		CustomerPhone: "0712345678", Reference: "pay-ref",
	})
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	if res.ProviderRef != "ws_CO_1" || res.NextAction.Type != "await_prompt" {
		t.Errorf("result = %+v", res)
	}
	if body["PhoneNumber"] != "254712345678" {
		t.Errorf("phone = %v", body["PhoneNumber"])
	}
	if body["Amount"] != float64(1500) {
		t.Errorf("amount = %v", body["Amount"])
	}
	wantPassword := base64.StdEncoding.EncodeToString([]byte(testShort + testPasskey + "20261127120000"))
	if body["Password"] != wantPassword {
		t.Errorf("password = %v", body["Password"])
	}
	if body["CallBackURL"] != testCallback+"/api/v1/webhooks/daraja/"+testToken+"/stk" {
		t.Errorf("callback = %v", body["CallBackURL"])
	}
}

func TestInitiate_InvalidPhoneIsTerminal(t *testing.T) {
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("provider must not be called for an invalid phone")
	}))
	_, err := p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02}, AmountMinor: 100,
		Currency: "KES", Method: domain.MethodMpesa, CustomerPhone: "12345",
	})
	if err == nil || domain.IsRetryable(err) {
		t.Fatalf("expected terminal error, got %v", err)
	}
}

func TestInitiate_ServerErrorIsRetryable(t *testing.T) {
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	_, err := p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02}, AmountMinor: 100,
		Currency: "KES", Method: domain.MethodMpesa, CustomerPhone: "0712345678",
	})
	if err == nil || !domain.IsRetryable(err) {
		t.Fatalf("expected retryable, got %v", err)
	}
}

func TestInitiate_RejectedIsTerminal(t *testing.T) {
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ResponseCode":"1","ResponseDescription":"insufficient funds"}`))
	}))
	_, err := p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02}, AmountMinor: 100,
		Currency: "KES", Method: domain.MethodMpesa, CustomerPhone: "0712345678",
	})
	if err == nil || domain.IsRetryable(err) {
		t.Fatalf("expected terminal, got %v", err)
	}
}

func callbackBody(resultCode int, amount int, receipt string) []byte {
	return []byte(`{"Body":{"stkCallback":{"MerchantRequestID":"m1","CheckoutRequestID":"ws_CO_1","ResultCode":` +
		strconv.Itoa(resultCode) + `,"ResultDesc":"desc","CallbackMetadata":{"Item":[` +
		`{"Name":"Amount","Value":` + strconv.Itoa(amount) + `},` +
		`{"Name":"MpesaReceiptNumber","Value":"` + receipt + `"}]}}}}`)
}

func TestVerifyWebhook_TokenMismatch(t *testing.T) {
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {}))
	_, err := p.VerifyWebhook(context.Background(), callbackBody(0, 1500, "RCPT"), map[string]string{
		"x-daraja-callback-token": "wrong",
	})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestVerifyWebhook_IPNotAllowed(t *testing.T) {
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {}))
	_, err := p.VerifyWebhook(context.Background(), callbackBody(0, 1500, "RCPT"), map[string]string{
		"x-daraja-callback-token": testToken,
		"x-real-ip":               "203.0.113.9",
	})
	if err == nil || !strings.Contains(err.Error(), domain.ErrWebhookIPNotAllowed.Error()) {
		t.Fatalf("expected IP not allowed, got %v", err)
	}
}

func TestVerifyWebhook_SuccessConfirmsWithQuery(t *testing.T) {
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mpesa/stkpushquery/v1/query" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"ResponseCode":"0","ResponseDescription":"ok","ResultCode":"0","ResultDesc":"success"}`))
	}))
	evt, err := p.VerifyWebhook(context.Background(), callbackBody(0, 1500, "RCPT"), map[string]string{
		"x-daraja-callback-token": testToken,
		"x-real-ip":               "196.201.214.5",
	})
	if err != nil {
		t.Fatalf("VerifyWebhook: %v", err)
	}
	if evt.Status != domain.PaymentSucceeded {
		t.Errorf("status = %s", evt.Status)
	}
	if evt.ProviderTxnID != "RCPT" || evt.AmountMinor != 1500 {
		t.Errorf("event = %+v", evt)
	}
}

func TestVerifyWebhook_SuccessButQueryFailed(t *testing.T) {
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ResponseCode":"0","ResponseDescription":"ok","ResultCode":"1037","ResultDesc":"pending"}`))
	}))
	evt, err := p.VerifyWebhook(context.Background(), callbackBody(0, 1500, "RCPT"), map[string]string{
		"x-daraja-callback-token": testToken,
		"x-real-ip":               "196.201.214.5",
	})
	if err != nil {
		t.Fatalf("VerifyWebhook: %v", err)
	}
	if evt.Status != domain.PaymentFailed {
		t.Errorf("status = %s, want FAILED", evt.Status)
	}
}

func TestVerifyWebhook_CancelledCallback(t *testing.T) {
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("query must not run for a failed callback")
	}))
	evt, err := p.VerifyWebhook(context.Background(), callbackBody(1032, 0, ""), map[string]string{
		"x-daraja-callback-token": testToken,
		"x-real-ip":               "196.201.214.5",
	})
	if err != nil {
		t.Fatalf("VerifyWebhook: %v", err)
	}
	if evt.Status != domain.PaymentFailed {
		t.Errorf("event = %+v", evt)
	}
}

func TestStatus_Mapping(t *testing.T) {
	cases := []struct {
		code string
		want domain.PaymentStatus
	}{
		{"0", domain.PaymentSucceeded},
		{"1032", domain.PaymentFailed},
		{"1", domain.PaymentFailed},
		{"1037", domain.PaymentFailed},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"ResponseCode":"0","ResultCode":"` + tc.code + `","ResultDesc":"d"}`))
			}))
			evt, err := p.Status(context.Background(), "ws_CO_1")
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			if evt.Status != tc.want {
				t.Errorf("status = %s, want %s", evt.Status, tc.want)
			}
		})
	}
}

func TestRefund_UnsupportedWithoutInitiator(t *testing.T) {
	p, err := daraja.NewProvider(daraja.Config{
		ConsumerKey: testKey, ConsumerSecret: testSecret, Shortcode: testShort,
		Passkey: testPasskey, CallbackPathToken: testToken,
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	_, err = p.Refund(context.Background(), domain.RefundRequest{
		PaymentID: domain.ID{0x01}, AmountMinor: 100, ProviderTxnID: "RCPT",
	})
	if err == nil || !strings.Contains(err.Error(), domain.ErrProviderRefundUnsupported.Error()) {
		t.Fatalf("expected unsupported, got %v", err)
	}
}

func TestRefund_Reversal(t *testing.T) {
	var body map[string]any
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mpesa/reversal/v1/request" {
			t.Errorf("path = %q", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"ConversationID":"conv-1","ResponseCode":"0","ResponseDescription":"ok"}`))
	}))
	res, err := p.Refund(context.Background(), domain.RefundRequest{
		PaymentID: domain.ID{0x01}, AmountMinor: 1500, ProviderTxnID: "RCPT", Reason: "customer",
	})
	if err != nil {
		t.Fatalf("Refund: %v", err)
	}
	if res.ProviderRef != "conv-1" || res.Status != "pending" {
		t.Errorf("result = %+v", res)
	}
	if body["TransactionID"] != "RCPT" || body["Amount"] != float64(1500) {
		t.Errorf("body = %v", body)
	}
}

func TestRefund_Retryable(t *testing.T) {
	p, _ := newProvider(t, oauthAnd(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	_, err := p.Refund(context.Background(), domain.RefundRequest{
		PaymentID: domain.ID{0x01}, AmountMinor: 100, ProviderTxnID: "RCPT",
	})
	if err == nil || !domain.IsRetryable(err) {
		t.Fatalf("expected retryable, got %v", err)
	}
}

func TestNormalisePhone(t *testing.T) {
	cases := map[string]string{
		"0712345678":    "254712345678",
		"+254712345678": "254712345678",
		"254712345678":  "254712345678",
		"0712 345 678":  "254712345678",
	}
	for in, want := range cases {
		got, err := daraja.NormalisePhone(in)
		if err != nil || got != want {
			t.Errorf("NormalisePhone(%q) = (%q, %v), want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "123", "+447700900000", "071234567a"} {
		if _, err := daraja.NormalisePhone(bad); err == nil {
			t.Errorf("NormalisePhone(%q) should fail", bad)
		}
	}
}
