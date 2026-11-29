package contract_test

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

const contractSecret = "sk_test_contract_suite"

func paystackFor(t *testing.T, handler http.Handler) *paystack.Provider {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	p, err := paystack.NewProvider(paystack.Config{
		SecretKey:  contractSecret,
		BaseURL:    srv.URL,
		HTTPClient: &http.Client{Timeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatalf("paystack.NewProvider: %v", err)
	}
	return p
}

func paystackSign(body []byte) string {
	mac := hmac.New(sha512.New, []byte(contractSecret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func paystackInitiate(t *testing.T, p *paystack.Provider) (domain.InitiateResult, error) {
	t.Helper()
	return p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID:   domain.ID{0x01},
		OrderID:     domain.ID{0x02},
		AmountMinor: 10000,
		Currency:    "KES",
		Method:      domain.MethodCard,
		Email:       "contract@example.com",
		Reference:   "contract-ref",
	})
}

func TestPaystackContract(t *testing.T) {
	if providerName(t) != "paystack" {
		t.Skip("PROVIDER is not paystack")
	}

	t.Run("initiate success", func(t *testing.T) {
		p := paystackFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/transaction/initialize" {
				t.Errorf("path = %q", r.URL.Path)
			}
			_, _ = w.Write([]byte(`{"status":true,"data":{"authorization_url":"https://checkout.paystack.com/x","reference":"contract-ref","status":"pending"}}`))
		}))
		res, err := paystackInitiate(t, p)
		if err != nil {
			t.Fatalf("Initiate: %v", err)
		}
		if res.ProviderRef == "" || res.NextAction.Type != "redirect" {
			t.Fatalf("result = %+v", res)
		}
	})

	for _, code := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway} {
		t.Run("initiate retryable "+http.StatusText(code), func(t *testing.T) {
			p := paystackFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
			}))
			_, err := paystackInitiate(t, p)
			if err == nil || !domain.IsRetryable(err) {
				t.Fatalf("expected retryable error, got %v", err)
			}
		})
	}

	t.Run("initiate timeout retryable", func(t *testing.T) {
		srvProvider, err := paystack.NewProvider(paystack.Config{
			SecretKey: contractSecret, BaseURL: "http://127.0.0.1:1",
			HTTPClient: &http.Client{Timeout: 50 * time.Millisecond},
		})
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}
		_, err = paystackInitiate(t, srvProvider)
		if err == nil || !domain.IsRetryable(err) {
			t.Fatalf("expected retryable timeout, got %v", err)
		}
	})

	t.Run("initiate rejected terminal", func(t *testing.T) {
		p := paystackFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"status":false,"message":"invalid amount"}`))
		}))
		_, err := paystackInitiate(t, p)
		if err == nil || domain.IsRetryable(err) {
			t.Fatalf("expected terminal error, got %v", err)
		}
	})

	t.Run("webhook forged signature", func(t *testing.T) {
		p := paystackFor(t, http.NotFoundHandler())
		body := []byte(`{"event":"charge.success","data":{"id":1,"reference":"r","status":"success","amount":100,"currency":"KES"}}`)
		_, err := p.VerifyWebhook(context.Background(), body, map[string]string{
			"x-paystack-signature": paystackSign([]byte("other")),
		})
		if err == nil || !strings.Contains(err.Error(), domain.ErrInvalidWebhookSignature.Error()) {
			t.Fatalf("expected invalid signature, got %v", err)
		}
	})

	t.Run("webhook success", func(t *testing.T) {
		p := paystackFor(t, http.NotFoundHandler())
		body := []byte(`{"event":"charge.success","data":{"id":1,"reference":"r","status":"success","amount":100,"currency":"KES"}}`)
		evt, err := p.VerifyWebhook(context.Background(), body, map[string]string{
			"x-paystack-signature": paystackSign(body),
		})
		if err != nil {
			t.Fatalf("VerifyWebhook: %v", err)
		}
		if evt.Status != domain.PaymentSucceeded || evt.AmountMinor != 100 || evt.Currency != "KES" {
			t.Fatalf("event = %+v", evt)
		}
	})

	t.Run("status unknown is retryable", func(t *testing.T) {
		p := paystackFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":true,"data":{"status":"martian","reference":"r","amount":100,"currency":"KES"}}`))
		}))
		_, err := p.Status(context.Background(), "r")
		if err == nil || !domain.IsRetryable(err) {
			t.Fatalf("expected retryable, got %v", err)
		}
	})

	t.Run("refund success", func(t *testing.T) {
		p := paystackFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)
			if payload["transaction"] != "r" {
				t.Errorf("payload = %v", payload)
			}
			_, _ = w.Write([]byte(`{"status":true,"data":{"id":9,"status":"processed","reference":"refund-r"}}`))
		}))
		res, err := p.Refund(context.Background(), domain.RefundRequest{
			PaymentID: domain.ID{0x01}, AmountMinor: 100, Currency: "KES", ProviderRef: "r",
		})
		if err != nil || res.ProviderRef != "refund-r" {
			t.Fatalf("Refund = (%+v, %v)", res, err)
		}
	})

	t.Run("refund retryable", func(t *testing.T) {
		p := paystackFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		_, err := p.Refund(context.Background(), domain.RefundRequest{
			PaymentID: domain.ID{0x01}, AmountMinor: 100, Currency: "KES", ProviderRef: "r",
		})
		if err == nil || !domain.IsRetryable(err) {
			t.Fatalf("expected retryable, got %v", err)
		}
	})
}
