package contract_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/benkivuva/storefront-backend/internal/adapter/payments/mock"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

func TestMockContract(t *testing.T) {
	if providerName(t) != "mock" {
		t.Skip("PROVIDER is not mock")
	}
	p := mock.NewProvider()
	ctx := context.Background()

	base := domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02},
		AmountMinor: 10000, Currency: "KES", Method: domain.MethodCard, Reference: "r",
	}

	t.Run("initiate success", func(t *testing.T) {
		res, err := p.Initiate(ctx, base)
		if err != nil || res.ProviderRef == "" {
			t.Fatalf("Initiate = (%+v, %v)", res, err)
		}
	})

	for _, mode := range []string{"rate_limited", "server_error", "timeout"} {
		t.Run("initiate retryable "+mode, func(t *testing.T) {
			req := base
			req.Simulate = mode
			_, err := p.Initiate(ctx, req)
			if err == nil || !domain.IsRetryable(err) {
				t.Fatalf("expected retryable, got %v", err)
			}
		})
	}

	t.Run("initiate rejected terminal", func(t *testing.T) {
		req := base
		req.Simulate = "rejected"
		_, err := p.Initiate(ctx, req)
		if err == nil || domain.IsRetryable(err) {
			t.Fatalf("expected terminal, got %v", err)
		}
	})

	webhook := func(simulate string) (domain.WebhookEvent, error) {
		payload := map[string]any{
			"event_id": "e1", "reference": "r", "status": "SUCCEEDED",
			"amount_minor": 10000, "currency": "KES",
		}
		if simulate != "" {
			payload["simulate"] = simulate
		}
		raw, _ := json.Marshal(payload)
		return p.VerifyWebhook(ctx, raw, nil)
	}

	t.Run("webhook forged signature", func(t *testing.T) {
		evt, err := webhook("invalid_signature")
		if err != nil || evt.SignatureValid {
			t.Fatalf("expected invalid signature, got (%+v, %v)", evt, err)
		}
	})
	t.Run("webhook amount mismatch", func(t *testing.T) {
		evt, err := webhook("amount_mismatch")
		if err != nil || evt.AmountMinor == 10000 {
			t.Fatalf("expected mismatch, got (%+v, %v)", evt, err)
		}
	})
	t.Run("webhook currency mismatch", func(t *testing.T) {
		evt, err := webhook("currency_mismatch")
		if err != nil || evt.Currency == "KES" {
			t.Fatalf("expected mismatch, got (%+v, %v)", evt, err)
		}
	})
	t.Run("webhook unknown status", func(t *testing.T) {
		evt, err := webhook("unknown_status")
		if err != nil || evt.Status.IsValid() {
			t.Fatalf("expected invalid status, got (%+v, %v)", evt, err)
		}
	})
	t.Run("webhook ignored", func(t *testing.T) {
		evt, err := webhook("ignored")
		if err != nil || !evt.Ignored {
			t.Fatalf("expected ignored, got (%+v, %v)", evt, err)
		}
	})
	for _, mode := range []string{"rate_limited", "server_error", "timeout"} {
		t.Run("webhook retryable "+mode, func(t *testing.T) {
			_, err := webhook(mode)
			if err == nil || !domain.IsRetryable(err) {
				t.Fatalf("expected retryable, got %v", err)
			}
		})
	}

	t.Run("refund success", func(t *testing.T) {
		res, err := p.Refund(ctx, domain.RefundRequest{
			PaymentID: domain.ID{0x01}, AmountMinor: 100, Currency: "KES",
		})
		if err != nil || res.ProviderRef == "" {
			t.Fatalf("Refund = (%+v, %v)", res, err)
		}
	})
	for _, mode := range []string{"rate_limited", "server_error", "timeout"} {
		t.Run("refund retryable "+mode, func(t *testing.T) {
			_, err := p.Refund(ctx, domain.RefundRequest{
				PaymentID: domain.ID{0x01}, AmountMinor: 100, Currency: "KES",
				Reason: "[mock:" + mode + "]",
			})
			if err == nil || !domain.IsRetryable(err) {
				t.Fatalf("expected retryable, got %v", err)
			}
		})
	}
	t.Run("refund unsupported", func(t *testing.T) {
		_, err := p.Refund(ctx, domain.RefundRequest{
			PaymentID: domain.ID{0x01}, AmountMinor: 100, Currency: "KES",
			Reason: "[mock:unsupported]",
		})
		if err == nil || !strings.Contains(err.Error(), domain.ErrProviderRefundUnsupported.Error()) {
			t.Fatalf("expected unsupported, got %v", err)
		}
	})
}
