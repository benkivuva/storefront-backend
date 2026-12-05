package gameday_test

import (
	"context"
	"testing"

	"github.com/benkivuva/storefront-backend/internal/adapter/payments/mock"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

// TestGD6_ProviderOutageClassification proves the mock adapter classifies every
// outage mode the real Paystack and Daraja adapters document. The service layer
// uses domain.IsRetryable to decide whether to retry, so a misclassification
// would either drop a recoverable payment or retry a terminal one.
func TestGD6_ProviderOutageClassification(t *testing.T) {
	ctx := context.Background()
	p := mock.NewProvider()

	base := domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02},
		AmountMinor: 10000, Currency: "KES", Method: domain.MethodCard, Reference: "gd6",
	}

	for _, mode := range []string{"rate_limited", "server_error", "timeout"} {
		req := base
		req.Simulate = mode
		if _, err := p.Initiate(ctx, req); err == nil || !domain.IsRetryable(err) {
			t.Errorf("initiate %s: want retryable error, got %v", mode, err)
		}
	}
	rejected := base
	rejected.Simulate = "rejected"
	if _, err := p.Initiate(ctx, rejected); err == nil || domain.IsRetryable(err) {
		t.Errorf("initiate rejected: want terminal error, got %v", err)
	}

	for _, mode := range []string{"rate_limited", "server_error", "timeout"} {
		body := []byte(`{"event_id":"e","reference":"r","status":"SUCCEEDED","simulate":"` + mode + `"}`)
		if _, err := p.VerifyWebhook(ctx, body, nil); err == nil || !domain.IsRetryable(err) {
			t.Errorf("webhook %s: want retryable error, got %v", mode, err)
		}
	}

	for _, ref := range []string{"ref-timeout", "ref-rate_limit", "ref-server_error"} {
		if _, err := p.Status(ctx, ref); err == nil || !domain.IsRetryable(err) {
			t.Errorf("status %s: want retryable error, got %v", ref, err)
		}
	}

	for _, reason := range []string{"[mock:rate_limited]", "[mock:server_error]", "[mock:timeout]"} {
		_, err := p.Refund(ctx, domain.RefundRequest{
			PaymentID: domain.ID{0x01}, AmountMinor: 100, Currency: "KES", Reason: reason,
		})
		if err == nil || !domain.IsRetryable(err) {
			t.Errorf("refund %s: want retryable error, got %v", reason, err)
		}
	}
	_, err := p.Refund(ctx, domain.RefundRequest{
		PaymentID: domain.ID{0x01}, AmountMinor: 100, Currency: "KES", Reason: "[mock:fail]",
	})
	if err == nil || domain.IsRetryable(err) {
		t.Errorf("refund terminal: want terminal error, got %v", err)
	}
}
