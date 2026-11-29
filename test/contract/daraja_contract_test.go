package contract_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/payments/daraja"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

const (
	contractCallbackToken = "contract-callback-token-0123456789"
	contractOAuth         = "contract-oauth"
)

func darajaFor(t *testing.T, handler http.HandlerFunc) *daraja.Provider {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/v1/generate" {
			_, _ = w.Write([]byte(`{"access_token":"` + contractOAuth + `","expires_in":"3599"}`))
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	p, err := daraja.NewProvider(daraja.Config{
		ConsumerKey:        "key",
		ConsumerSecret:     "secret",
		Shortcode:          "174379",
		Passkey:            "passkey",
		BaseURL:            srv.URL,
		CallbackBaseURL:    "https://api.example.com",
		CallbackPathToken:  contractCallbackToken,
		AllowedIPs:         []netip.Prefix{netip.MustParsePrefix("196.201.214.0/24")},
		InitiatorName:      "initiator",
		SecurityCredential: "credential",
		HTTPClient:         &http.Client{Timeout: 5 * time.Second},
		Now:                func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("daraja.NewProvider: %v", err)
	}
	return p
}

func darajaInitiate(t *testing.T, p *daraja.Provider) (domain.InitiateResult, error) {
	t.Helper()
	return p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID:     domain.ID{0x01},
		OrderID:       domain.ID{0x02},
		AmountMinor:   1500,
		Currency:      "KES",
		Method:        domain.MethodMpesa,
		CustomerPhone: "0712345678",
		Reference:     "contract-ref",
	})
}

func darajaCallback(resultCode int) []byte {
	return []byte(`{"Body":{"stkCallback":{"MerchantRequestID":"m","CheckoutRequestID":"ws_CO_1","ResultCode":` +
		itoa(resultCode) + `,"ResultDesc":"d","CallbackMetadata":{"Item":[{"Name":"Amount","Value":1500},{"Name":"MpesaReceiptNumber","Value":"RCPT"}]}}}}`)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestDarajaContract(t *testing.T) {
	if providerName(t) != "daraja" && providerName(t) != "mpesa_daraja" {
		t.Skip("PROVIDER is not daraja")
	}

	t.Run("initiate success", func(t *testing.T) {
		p := darajaFor(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/mpesa/stkpush/v1/processrequest" {
				t.Errorf("path = %q", r.URL.Path)
			}
			if r.Header.Get("Authorization") != "Bearer "+contractOAuth {
				t.Errorf("authorization = %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte(`{"CheckoutRequestID":"ws_CO_1","ResponseCode":"0","ResponseDescription":"ok"}`))
		})
		res, err := darajaInitiate(t, p)
		if err != nil {
			t.Fatalf("Initiate: %v", err)
		}
		if res.ProviderRef != "ws_CO_1" || res.NextAction.Type != "await_prompt" {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("initiate retryable", func(t *testing.T) {
		p := darajaFor(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		_, err := darajaInitiate(t, p)
		if err == nil || !domain.IsRetryable(err) {
			t.Fatalf("expected retryable, got %v", err)
		}
	})

	t.Run("initiate invalid phone terminal", func(t *testing.T) {
		p := darajaFor(t, func(w http.ResponseWriter, r *http.Request) {
			t.Error("provider must not be called")
		})
		_, err := p.Initiate(context.Background(), domain.InitiateRequest{
			PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02}, AmountMinor: 100,
			Currency: "KES", Method: domain.MethodMpesa, CustomerPhone: "123",
		})
		if err == nil || domain.IsRetryable(err) {
			t.Fatalf("expected terminal, got %v", err)
		}
	})

	t.Run("webhook wrong token", func(t *testing.T) {
		p := darajaFor(t, func(w http.ResponseWriter, r *http.Request) {})
		_, err := p.VerifyWebhook(context.Background(), darajaCallback(0), map[string]string{
			"x-daraja-callback-token": "wrong",
		})
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("webhook confirmed success", func(t *testing.T) {
		p := darajaFor(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/mpesa/stkpushquery/v1/query" {
				t.Errorf("path = %q", r.URL.Path)
			}
			_, _ = w.Write([]byte(`{"ResponseCode":"0","ResultCode":"0","ResultDesc":"success"}`))
		})
		evt, err := p.VerifyWebhook(context.Background(), darajaCallback(0), map[string]string{
			"x-daraja-callback-token": contractCallbackToken,
			"x-real-ip":               "196.201.214.5",
		})
		if err != nil {
			t.Fatalf("VerifyWebhook: %v", err)
		}
		if evt.Status != domain.PaymentSucceeded || evt.AmountMinor != 1500 {
			t.Fatalf("event = %+v", evt)
		}
	})

	t.Run("webhook cancelled", func(t *testing.T) {
		p := darajaFor(t, func(w http.ResponseWriter, r *http.Request) {
			t.Error("query must not run")
		})
		evt, err := p.VerifyWebhook(context.Background(), darajaCallback(1032), map[string]string{
			"x-daraja-callback-token": contractCallbackToken,
			"x-real-ip":               "196.201.214.5",
		})
		if err != nil {
			t.Fatalf("VerifyWebhook: %v", err)
		}
		if evt.Status != domain.PaymentFailed {
			t.Fatalf("event = %+v", evt)
		}
	})

	t.Run("refund unsupported without initiator", func(t *testing.T) {
		p, err := daraja.NewProvider(daraja.Config{
			ConsumerKey: "k", ConsumerSecret: "s", Shortcode: "174379",
			Passkey: "p", CallbackPathToken: contractCallbackToken,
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
	})

	t.Run("refund reversal accepted", func(t *testing.T) {
		p := darajaFor(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/mpesa/reversal/v1/request" {
				t.Errorf("path = %q", r.URL.Path)
			}
			_, _ = w.Write([]byte(`{"ConversationID":"conv-1","ResponseCode":"0","ResponseDescription":"ok"}`))
		})
		res, err := p.Refund(context.Background(), domain.RefundRequest{
			PaymentID: domain.ID{0x01}, AmountMinor: 1500, ProviderTxnID: "RCPT", Reason: "contract",
		})
		if err != nil || res.ProviderRef != "conv-1" {
			t.Fatalf("Refund = (%+v, %v)", res, err)
		}
	})
}
