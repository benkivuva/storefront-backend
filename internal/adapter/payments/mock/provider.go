// Package mock is the default payment adapter and the contract-test harness.
// It simulates every failure mode the real Paystack and Daraja adapters
// document so the same scenarios can be exercised without credentials.
package mock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type Provider struct{}

func NewProvider() *Provider { return &Provider{} }

func (p *Provider) Name() string { return "mock" }

func (p *Provider) Initiate(ctx context.Context, req domain.InitiateRequest) (domain.InitiateResult, error) {
	if req.AmountMinor <= 0 {
		return domain.InitiateResult{}, terminal("initiate", errors.New("amount must be greater than zero"))
	}

	switch req.Simulate {
	case "", "success":
	case "rate_limited":
		return domain.InitiateResult{}, retryable("initiate", errors.New("mock: 429 rate limited"))
	case "server_error":
		return domain.InitiateResult{}, retryable("initiate", errors.New("mock: 503 service unavailable"))
	case "timeout":
		return domain.InitiateResult{}, retryable("initiate", errors.New("mock: timeout"))
	case "rejected":
		return domain.InitiateResult{}, terminal("initiate", errors.New("mock: request rejected"))
	default:
		return domain.InitiateResult{}, terminal("initiate",
			fmt.Errorf("mock: unknown simulate mode %q", req.Simulate))
	}

	// Legacy scripted phone suffixes keep existing tests working.
	if strings.HasSuffix(req.CustomerPhone, "000") {
		return domain.InitiateResult{}, terminal("initiate", errors.New("mock: STK push failed, invalid phone number"))
	}
	if strings.HasSuffix(req.CustomerPhone, "429") {
		return domain.InitiateResult{}, retryable("initiate", errors.New("mock: 429 rate limited"))
	}

	ref := fmt.Sprintf("mock-ref-%s", req.PaymentID.String())
	action := domain.NextAction{Type: "redirect", URL: fmt.Sprintf("https://mock-payment-gateway.local/pay?ref=%s", ref)}
	if req.Method == domain.MethodMpesa || req.Method == domain.MethodAirtelMoney {
		action = domain.NextAction{Type: "await_prompt"}
	}
	return domain.InitiateResult{ProviderRef: ref, NextAction: action}, nil
}

func (p *Provider) VerifyWebhook(ctx context.Context, rawBody []byte, headers map[string]string) (domain.WebhookEvent, error) {
	var payload struct {
		EventID  string `json:"event_id"`
		Ref      string `json:"reference"`
		Status   string `json:"status"`
		Amount   int64  `json:"amount_minor"`
		Currency string `json:"currency"`
		TxnID    string `json:"transaction_id"`
		Failure  string `json:"failure_reason"`
		Simulate string `json:"simulate"`
	}

	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return domain.WebhookEvent{}, terminal("webhook", fmt.Errorf("mock: invalid webhook payload: %w", err))
	}

	evt := domain.WebhookEvent{
		ProviderEventID: payload.EventID,
		ProviderRef:     payload.Ref,
		Status:          domain.PaymentStatus(payload.Status),
		AmountMinor:     payload.Amount,
		Currency:        payload.Currency,
		ProviderTxnID:   payload.TxnID,
		FailureReason:   payload.Failure,
		RawPayload:      rawBody,
		SignatureValid:  true,
	}

	switch payload.Simulate {
	case "":
	case "invalid_signature":
		evt.SignatureValid = false
	case "amount_mismatch":
		evt.AmountMinor++
	case "currency_mismatch":
		evt.Currency = "USD"
	case "unknown_status":
		evt.Status = domain.PaymentStatus("UNKNOWN")
	case "ignored":
		evt.Ignored = true
	case "rate_limited":
		return domain.WebhookEvent{}, retryable("webhook", errors.New("mock: 429 rate limited"))
	case "server_error":
		return domain.WebhookEvent{}, retryable("webhook", errors.New("mock: 503 service unavailable"))
	case "timeout":
		return domain.WebhookEvent{}, retryable("webhook", errors.New("mock: timeout"))
	default:
		return domain.WebhookEvent{}, terminal("webhook",
			fmt.Errorf("mock: unknown simulate mode %q", payload.Simulate))
	}

	return evt, nil
}

func (p *Provider) Status(ctx context.Context, providerRef string) (domain.WebhookEvent, error) {
	switch {
	case strings.Contains(providerRef, "timeout"):
		return domain.WebhookEvent{}, retryable("status", errors.New("mock: provider API timeout"))
	case strings.Contains(providerRef, "rate_limit"):
		return domain.WebhookEvent{}, retryable("status", errors.New("mock: 429 rate limited"))
	case strings.Contains(providerRef, "server_error"):
		return domain.WebhookEvent{}, retryable("status", errors.New("mock: 503 service unavailable"))
	case strings.Contains(providerRef, "fail"):
		return domain.WebhookEvent{
			ProviderRef:   providerRef,
			Status:        domain.PaymentFailed,
			FailureReason: "INSUFFICIENT_FUNDS",
			RawPayload:    []byte(`{"status":"failed"}`),
		}, nil
	case strings.Contains(providerRef, "pending"):
		return domain.WebhookEvent{
			ProviderRef: providerRef,
			Status:      domain.PaymentPending,
			RawPayload:  []byte(`{"status":"pending"}`),
		}, nil
	case strings.Contains(providerRef, "success"):
		return domain.WebhookEvent{
			ProviderRef:    providerRef,
			Status:         domain.PaymentSucceeded,
			ProviderTxnID:  fmt.Sprintf("txn-%d", time.Now().Unix()),
			Currency:       "KES",
			RawPayload:     []byte(`{"status":"succeeded"}`),
			SignatureValid: true,
		}, nil
	default:
		// An unconfirmed reference is still pending. Treating every reference
		// as succeeded made the reaper orphan every expired unpaid order.
		return domain.WebhookEvent{
			ProviderRef: providerRef,
			Status:      domain.PaymentPending,
			RawPayload:  []byte(`{"status":"pending"}`),
		}, nil
	}
}

func (p *Provider) Refund(ctx context.Context, req domain.RefundRequest) (domain.RefundResult, error) {
	if req.AmountMinor <= 0 {
		return domain.RefundResult{}, terminal("refund", errors.New("mock: refund amount must be greater than zero"))
	}
	reason := strings.ToLower(req.Reason)
	switch {
	case strings.Contains(reason, "[mock:rate_limited]"):
		return domain.RefundResult{}, retryable("refund", errors.New("mock: 429 rate limited"))
	case strings.Contains(reason, "[mock:server_error]"):
		return domain.RefundResult{}, retryable("refund", errors.New("mock: 503 service unavailable"))
	case strings.Contains(reason, "[mock:timeout]"):
		return domain.RefundResult{}, retryable("refund", errors.New("mock: timeout"))
	case strings.Contains(reason, "[mock:fail]"):
		return domain.RefundResult{}, terminal("refund", errors.New("mock: refund rejected"))
	case strings.Contains(reason, "[mock:unsupported]"):
		return domain.RefundResult{}, terminal("refund", domain.ErrProviderRefundUnsupported)
	}
	return domain.RefundResult{
		ProviderRef: fmt.Sprintf("mock-refund-%s", req.PaymentID.String()),
		Status:      "processed",
	}, nil
}

func terminal(op string, err error) error {
	return domain.NewProviderError("mock", op, false, err)
}

func retryable(op string, err error) error {
	return domain.NewProviderError("mock", op, true, err)
}

var _ domain.PaymentProvider = (*Provider)(nil)
