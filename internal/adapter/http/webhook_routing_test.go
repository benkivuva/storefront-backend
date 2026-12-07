package httpsrv

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/http/handlers"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
	"github.com/benkivuva/storefront-backend/internal/service"
)

// webhookSpyProvider counts VerifyWebhook calls so the test can prove which
// adapter the router selected.
type webhookSpyProvider struct {
	name        string
	verifyCalls int
	verifyBody  []byte
	verifyHead  map[string]string
}

func (p *webhookSpyProvider) Name() string { return p.name }

func (p *webhookSpyProvider) Initiate(context.Context, domain.InitiateRequest) (domain.InitiateResult, error) {
	return domain.InitiateResult{}, nil
}

func (p *webhookSpyProvider) VerifyWebhook(_ context.Context, rawBody []byte, headers map[string]string) (domain.WebhookEvent, error) {
	p.verifyCalls++
	p.verifyBody = append([]byte(nil), rawBody...)
	p.verifyHead = headers
	return domain.WebhookEvent{
		ProviderEventID: "evt-1",
		ProviderRef:     "ref-1",
		Status:          domain.PaymentSucceeded,
		SignatureValid:  true,
	}, nil
}

func (p *webhookSpyProvider) Status(context.Context, string) (domain.WebhookEvent, error) {
	return domain.WebhookEvent{}, nil
}

func (p *webhookSpyProvider) Refund(context.Context, domain.RefundRequest) (domain.RefundResult, error) {
	return domain.RefundResult{}, nil
}

type webhookSpyResolver struct {
	providers map[string]domain.PaymentProvider
}

func (r webhookSpyResolver) ForMethod(domain.PaymentMethod) (domain.PaymentProvider, error) {
	return nil, errors.New("ForMethod is not used by webhook tests")
}

func (r webhookSpyResolver) ForWebhook(name string) (domain.PaymentProvider, error) {
	p, ok := r.providers[name]
	if !ok {
		return nil, fmt.Errorf("unknown provider %q", name)
	}
	return p, nil
}

func (r webhookSpyResolver) ForName(name string) (domain.PaymentProvider, error) {
	return r.ForWebhook(name)
}

// processedWebhookRepo returns "already processed" so ProcessWebhook stops
// immediately after the adapter verifies the payload. The test only cares
// which adapter ran.
type processedWebhookRepo struct {
	provider string
	eventID  string
}

func (r *processedWebhookRepo) IsProcessed(_ context.Context, provider, eventID string) (bool, error) {
	r.provider, r.eventID = provider, eventID
	return true, nil
}

func (r *processedWebhookRepo) ProcessWebhookTx(context.Context, domain.WebhookRecord, *domain.Payment, *domain.Order, *domain.OutboxEvent) error {
	return nil
}

type webhookFixedClock struct{}

func (webhookFixedClock) Now() time.Time {
	return time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
}

func TestWebhookRoutesSelectCorrectProviderAdapter(t *testing.T) {
	daraja := &webhookSpyProvider{name: "mpesa_daraja"}
	mock := &webhookSpyProvider{name: "mock"}
	paystack := &webhookSpyProvider{name: "paystack"}
	all := []*webhookSpyProvider{daraja, mock, paystack}

	resolver := webhookSpyResolver{providers: map[string]domain.PaymentProvider{
		"mpesa_daraja": daraja,
		"mock":         mock,
		"paystack":     paystack,
	}}
	repo := &processedWebhookRepo{}
	svc := service.NewPaymentService(nil, nil, resolver, idgen.New(), webhookFixedClock{})
	svc.SetWebhookRepo(repo)

	router := NewPublicRouter(RouterConfig{
		PaymentHandler: handlers.NewPaymentHandler(svc),
		AuthLimiter:    allowAllLimiter{},
		GlobalLimiter:  allowAllLimiter{},
		AuthCapacity:   5,
		GlobalCapacity: 100,
		AllowedOrigins: []string{"http://localhost:3000"},
	})

	const darajaBody = `{"Body":{"stkCallback":{"MerchantRequestID":"m1","CheckoutRequestID":"ws_CO_1","ResultCode":1,"ResultDesc":"cancelled"}}}`
	cases := []struct {
		name         string
		path         string
		body         string
		wantProvider string
		wantToken    string
	}{
		{
			name:         "daraja stk",
			path:         "/api/v1/webhooks/daraja/test-token/stk",
			body:         darajaBody,
			wantProvider: "mpesa_daraja",
			wantToken:    "test-token",
		},
		{
			name:         "daraja reversal result",
			path:         "/api/v1/webhooks/daraja/test-token/reversal-result",
			body:         `{"Result":{"ResultCode":0,"ResultDesc":"ok"}}`,
			wantProvider: "mpesa_daraja",
			wantToken:    "test-token",
		},
		{
			name:         "daraja reversal timeout",
			path:         "/api/v1/webhooks/daraja/test-token/reversal-timeout",
			body:         `{"Result":{"ResultCode":1,"ResultDesc":"timeout"}}`,
			wantProvider: "mpesa_daraja",
			wantToken:    "test-token",
		},
		{
			name:         "mock alias",
			path:         "/api/v1/webhooks/mock",
			body:         `{"event_id":"evt-1","reference":"ref-1","status":"SUCCEEDED","amount_minor":100,"currency":"KES"}`,
			wantProvider: "mock",
		},
		{
			name:         "named paystack",
			path:         "/api/v1/webhooks/paystack",
			body:         `{"event":"charge.success","data":{"id":1,"reference":"ref-1","status":"success","amount":100,"currency":"KES"}}`,
			wantProvider: "paystack",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, p := range all {
				p.verifyCalls = 0
				p.verifyBody = nil
				p.verifyHead = nil
			}
			repo.provider, repo.eventID = "", ""

			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}

			var selected *webhookSpyProvider
			for _, p := range all {
				switch {
				case p.name == tc.wantProvider:
					selected = p
					if p.verifyCalls != 1 {
						t.Errorf("%s VerifyWebhook calls = %d, want 1", p.name, p.verifyCalls)
					}
				case p.verifyCalls != 0:
					t.Errorf("%s VerifyWebhook calls = %d, want 0", p.name, p.verifyCalls)
				}
			}
			if selected == nil {
				t.Fatalf("no spy provider named %q", tc.wantProvider)
			}
			if string(selected.verifyBody) != tc.body {
				t.Errorf("verified body = %q, want %q", selected.verifyBody, tc.body)
			}
			if repo.provider != tc.wantProvider {
				t.Errorf("recorded provider = %q, want %q", repo.provider, tc.wantProvider)
			}
			if tc.wantToken != "" {
				if got := selected.verifyHead["x-daraja-callback-token"]; got != tc.wantToken {
					t.Errorf("daraja callback token = %q, want %q", got, tc.wantToken)
				}
			}
		})
	}
}
