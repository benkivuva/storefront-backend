package mock_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/benkivuva/storefront-backend/internal/adapter/payments/mock"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

var (
	testPaymentID = domain.ID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}
	testOrderID   = domain.ID{0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f, 0x20}
)

func initiateReq(simulate string) domain.InitiateRequest {
	return domain.InitiateRequest{
		PaymentID:   testPaymentID,
		OrderID:     testOrderID,
		AmountMinor: 10000,
		Currency:    "KES",
		Method:      domain.MethodCard,
		Reference:   "ref-123",
		Simulate:    simulate,
	}
}

func TestMockProvider_Initiate(t *testing.T) {
	provider := mock.NewProvider()

	res, err := provider.Initiate(context.Background(), initiateReq(""))
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	if res.ProviderRef == "" {
		t.Error("expected provider ref")
	}
	if res.NextAction.Type != "redirect" {
		t.Errorf("expected redirect, got %s", res.NextAction.Type)
	}
}

func TestMockProvider_InitiateSimulateModes(t *testing.T) {
	provider := mock.NewProvider()
	cases := []struct {
		mode      string
		retryable bool
	}{
		{"rate_limited", true},
		{"server_error", true},
		{"timeout", true},
		{"rejected", false},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			_, err := provider.Initiate(context.Background(), initiateReq(tc.mode))
			if err == nil {
				t.Fatal("expected error")
			}
			if domain.IsRetryable(err) != tc.retryable {
				t.Errorf("retryable = %v, want %v (%v)", domain.IsRetryable(err), tc.retryable, err)
			}
		})
	}
}

func TestMockProvider_WebhookSimulateModes(t *testing.T) {
	provider := mock.NewProvider()

	base := map[string]any{
		"event_id":     "evt-1",
		"reference":    "ref-1",
		"status":       "SUCCEEDED",
		"amount_minor": 10000,
		"currency":     "KES",
	}
	cases := []struct {
		name      string
		simulate  string
		assertion func(t *testing.T, evt domain.WebhookEvent, err error)
	}{
		{
			name:     "invalid signature",
			simulate: "invalid_signature",
			assertion: func(t *testing.T, evt domain.WebhookEvent, err error) {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if evt.SignatureValid {
					t.Error("expected signature invalid")
				}
			},
		},
		{
			name:     "amount mismatch",
			simulate: "amount_mismatch",
			assertion: func(t *testing.T, evt domain.WebhookEvent, err error) {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if evt.AmountMinor != 10001 {
					t.Errorf("amount = %d", evt.AmountMinor)
				}
			},
		},
		{
			name:     "currency mismatch",
			simulate: "currency_mismatch",
			assertion: func(t *testing.T, evt domain.WebhookEvent, err error) {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if evt.Currency != "USD" {
					t.Errorf("currency = %s", evt.Currency)
				}
			},
		},
		{
			name:     "unknown status",
			simulate: "unknown_status",
			assertion: func(t *testing.T, evt domain.WebhookEvent, err error) {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if evt.Status != domain.PaymentStatus("UNKNOWN") {
					t.Errorf("status = %s", evt.Status)
				}
			},
		},
		{
			name:     "ignored",
			simulate: "ignored",
			assertion: func(t *testing.T, evt domain.WebhookEvent, err error) {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if !evt.Ignored {
					t.Error("expected ignored")
				}
			},
		},
		{
			name:     "rate limited",
			simulate: "rate_limited",
			assertion: func(t *testing.T, evt domain.WebhookEvent, err error) {
				if err == nil || !domain.IsRetryable(err) {
					t.Fatalf("expected retryable error, got %v", err)
				}
			},
		},
		{
			name:     "server error",
			simulate: "server_error",
			assertion: func(t *testing.T, evt domain.WebhookEvent, err error) {
				if err == nil || !domain.IsRetryable(err) {
					t.Fatalf("expected retryable error, got %v", err)
				}
			},
		},
		{
			name:     "timeout",
			simulate: "timeout",
			assertion: func(t *testing.T, evt domain.WebhookEvent, err error) {
				if err == nil || !domain.IsRetryable(err) {
					t.Fatalf("expected retryable error, got %v", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]any{}
			for k, v := range base {
				payload[k] = v
			}
			payload["simulate"] = tc.simulate
			raw, _ := json.Marshal(payload)
			evt, err := provider.VerifyWebhook(context.Background(), raw, nil)
			tc.assertion(t, evt, err)
		})
	}
}

func TestMockProvider_SimulateOutcomes(t *testing.T) {
	provider := mock.NewProvider()

	t.Run("success", func(t *testing.T) {
		evt, _ := provider.Status(context.Background(), "success-ref")
		if evt.Status != domain.PaymentSucceeded {
			t.Errorf("expected SUCCEEDED, got %s", evt.Status)
		}
	})

	t.Run("failure", func(t *testing.T) {
		evt, _ := provider.Status(context.Background(), "fail-ref")
		if evt.Status != domain.PaymentFailed {
			t.Errorf("expected FAILED, got %s", evt.Status)
		}
		if evt.FailureReason == "" {
			t.Error("expected failure reason")
		}
	})

	t.Run("timeout", func(t *testing.T) {
		_, err := provider.Status(context.Background(), "timeout-ref")
		if err == nil {
			t.Error("expected timeout error")
		}
	})

	t.Run("unconfirmed reference stays pending", func(t *testing.T) {
		evt, err := provider.Status(context.Background(), "mock-ref-unknown")
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if evt.Status != domain.PaymentPending {
			t.Errorf("expected PENDING, got %s", evt.Status)
		}
	})
}

func TestMockProvider_RefundModes(t *testing.T) {
	provider := mock.NewProvider()
	cases := []struct {
		reason      string
		retryable   bool
		unsupported bool
	}{
		{"[mock:rate_limited]", true, false},
		{"[mock:server_error]", true, false},
		{"[mock:timeout]", true, false},
		{"[mock:fail]", false, false},
		{"[mock:unsupported]", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			_, err := provider.Refund(context.Background(), domain.RefundRequest{
				PaymentID: testPaymentID, AmountMinor: 100, Currency: "KES", Reason: tc.reason,
			})
			if err == nil {
				t.Fatal("expected error")
			}
			if domain.IsRetryable(err) != tc.retryable {
				t.Errorf("retryable = %v", domain.IsRetryable(err))
			}
			if tc.unsupported && !errors.Is(err, domain.ErrProviderRefundUnsupported) {
				t.Errorf("expected unsupported, got %v", err)
			}
		})
	}

	res, err := provider.Refund(context.Background(), domain.RefundRequest{
		PaymentID: testPaymentID, AmountMinor: 100, Currency: "KES", Reason: "ok",
	})
	if err != nil {
		t.Fatalf("Refund: %v", err)
	}
	if !strings.HasPrefix(res.ProviderRef, "mock-refund-") {
		t.Errorf("provider ref = %q", res.ProviderRef)
	}
}
