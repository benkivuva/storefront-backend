// Package paystack implements the domain.PaymentProvider port for Paystack.
// It is a sandbox/live adapter selected by configuration; the mock adapter
// remains the default for local development and CI.
package paystack

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

const defaultBaseURL = "https://api.paystack.co"

type Config struct {
	SecretKey   string
	BaseURL     string
	CallbackURL string
	HTTPClient  *http.Client
}

type Provider struct {
	secretKey   string
	baseURL     string
	callbackURL string
	client      *http.Client
}

func NewProvider(cfg Config) (*Provider, error) {
	if cfg.SecretKey == "" {
		return nil, errors.New("paystack: secret key required")
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = defaultBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Provider{
		secretKey:   cfg.SecretKey,
		baseURL:     base,
		callbackURL: cfg.CallbackURL,
		client:      client,
	}, nil
}

func (p *Provider) Name() string { return "paystack" }

type initializeRequest struct {
	Email       string `json:"email"`
	Amount      int64  `json:"amount"`
	Currency    string `json:"currency,omitempty"`
	Reference   string `json:"reference"`
	CallbackURL string `json:"callback_url,omitempty"`
}

type chargeRequest struct {
	Email       string       `json:"email"`
	Amount      int64        `json:"amount"`
	Currency    string       `json:"currency,omitempty"`
	Reference   string       `json:"reference"`
	CallbackURL string       `json:"callback_url,omitempty"`
	MobileMoney *mobileMoney `json:"mobile_money,omitempty"`
}

type mobileMoney struct {
	Phone    string `json:"phone"`
	Provider string `json:"provider"`
}

type apiEnvelope struct {
	Status  bool            `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type initializeData struct {
	AuthorizationURL string `json:"authorization_url"`
	AccessCode       string `json:"access_code"`
	Reference        string `json:"reference"`
	Status           string `json:"status"`
	DisplayText      string `json:"display_text"`
}

func (p *Provider) Initiate(ctx context.Context, req domain.InitiateRequest) (domain.InitiateResult, error) {
	if req.AmountMinor <= 0 {
		return domain.InitiateResult{}, domain.NewProviderError(p.Name(), "initiate", false,
			errors.New("amount must be greater than zero"))
	}
	email := strings.TrimSpace(req.Email)
	if email == "" {
		email = "customer@example.invalid"
	}
	callback := req.CallbackURL
	if callback == "" {
		callback = p.callbackURL
	}

	path := "/transaction/initialize"
	var payload any = initializeRequest{
		Email: email, Amount: req.AmountMinor, Currency: req.Currency,
		Reference: req.Reference, CallbackURL: callback,
	}
	if req.Method == domain.MethodAirtelMoney {
		path = "/charge"
		payload = chargeRequest{
			Email: email, Amount: req.AmountMinor, Currency: req.Currency,
			Reference: req.Reference, CallbackURL: callback,
			MobileMoney: &mobileMoney{Phone: normalisePhone(req.CustomerPhone), Provider: "airtel"},
		}
	}

	var env apiEnvelope
	if err := p.do(ctx, http.MethodPost, path, payload, &env); err != nil {
		return domain.InitiateResult{}, err
	}
	if !env.Status {
		return domain.InitiateResult{}, domain.NewProviderError(p.Name(), "initiate", false,
			fmt.Errorf("paystack rejected request: %s", env.Message))
	}
	var data initializeData
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return domain.InitiateResult{}, domain.NewProviderError(p.Name(), "initiate", true,
			fmt.Errorf("decode response: %w", err))
	}

	ref := data.Reference
	if ref == "" {
		ref = req.Reference
	}
	next := domain.NextAction{Type: "none"}
	switch {
	case data.AuthorizationURL != "":
		next = domain.NextAction{Type: "redirect", URL: data.AuthorizationURL}
	case strings.EqualFold(data.Status, "send_otp"), strings.EqualFold(data.Status, "pending"):
		next = domain.NextAction{Type: "await_prompt"}
	case strings.EqualFold(data.Status, "success"):
		next = domain.NextAction{Type: "none"}
	}

	return domain.InitiateResult{
		ProviderRef: ref,
		NextAction:  next,
	}, nil
}

func (p *Provider) VerifyWebhook(ctx context.Context, rawBody []byte, headers map[string]string) (domain.WebhookEvent, error) {
	sig := header(headers, "x-paystack-signature")
	if sig == "" {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "webhook", false,
			domain.ErrInvalidWebhookSignature)
	}
	mac := hmac.New(sha512.New, []byte(p.secretKey))
	mac.Write(rawBody)
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(strings.ToLower(sig)), []byte(want)) {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "webhook", false,
			domain.ErrInvalidWebhookSignature)
	}

	var payload struct {
		Event string `json:"event"`
		Data  struct {
			ID        json.Number `json:"id"`
			Reference string      `json:"reference"`
			Status    string      `json:"status"`
			Amount    int64       `json:"amount"`
			Currency  string      `json:"currency"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "webhook", false,
			fmt.Errorf("decode payload: %w", err))
	}

	evt := domain.WebhookEvent{
		ProviderEventID: payload.Event + ":" + payload.Data.ID.String(),
		ProviderRef:     payload.Data.Reference,
		AmountMinor:     payload.Data.Amount,
		Currency:        payload.Data.Currency,
		ProviderTxnID:   payload.Data.ID.String(),
		RawPayload:      rawBody,
		SignatureValid:  true,
	}

	switch payload.Event {
	case "charge.success", "transfer.success":
		evt.Status = domain.PaymentSucceeded
	case "charge.failed", "transfer.failed":
		evt.Status = domain.PaymentFailed
		evt.FailureReason = payload.Data.Status
	case "refund.processed":
		evt.Status = domain.PaymentRefunded
	case "refund.failed":
		evt.Status = domain.PaymentFailed
		evt.FailureReason = "refund failed"
	default:
		// Acknowledge unknown event types so Paystack stops retrying; the
		// event is still recorded by the webhook inbox for audit.
		evt.Ignored = true
	}
	if payload.Data.Reference == "" {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "webhook", false,
			errors.New("missing transaction reference"))
	}
	if !evt.Ignored && !evt.Status.IsValid() {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "webhook", false,
			fmt.Errorf("unknown payment status %q", payload.Data.Status))
	}
	return evt, nil
}

type verifyData struct {
	Status    string      `json:"status"`
	Reference string      `json:"reference"`
	Amount    int64       `json:"amount"`
	Currency  string      `json:"currency"`
	ID        json.Number `json:"id"`
}

func (p *Provider) Status(ctx context.Context, providerRef string) (domain.WebhookEvent, error) {
	var env apiEnvelope
	if err := p.do(ctx, http.MethodGet, "/transaction/verify/"+url.PathEscape(providerRef), nil, &env); err != nil {
		return domain.WebhookEvent{}, err
	}
	if !env.Status {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "status", false,
			fmt.Errorf("paystack verify failed: %s", env.Message))
	}
	var data verifyData
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "status", true,
			fmt.Errorf("decode response: %w", err))
	}
	evt := domain.WebhookEvent{
		ProviderRef:    data.Reference,
		AmountMinor:    data.Amount,
		Currency:       data.Currency,
		ProviderTxnID:  data.ID.String(),
		RawPayload:     env.Data,
		SignatureValid: true,
	}
	switch strings.ToLower(data.Status) {
	case "success":
		evt.Status = domain.PaymentSucceeded
	case "failed", "abandoned":
		evt.Status = domain.PaymentFailed
		evt.FailureReason = data.Status
	case "reversed":
		evt.Status = domain.PaymentRefunded
	case "pending", "ongoing", "processing", "queued", "":
		evt.Status = domain.PaymentPending
	default:
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "status", true,
			fmt.Errorf("unknown provider status %q", data.Status))
	}
	return evt, nil
}

type refundRequest struct {
	Transaction string `json:"transaction"`
	Amount      int64  `json:"amount"`
	Currency    string `json:"currency,omitempty"`
}

type refundData struct {
	ID        json.Number `json:"id"`
	Status    string      `json:"status"`
	Reference string      `json:"reference"`
}

func (p *Provider) Refund(ctx context.Context, req domain.RefundRequest) (domain.RefundResult, error) {
	if req.AmountMinor <= 0 {
		return domain.RefundResult{}, domain.NewProviderError(p.Name(), "refund", false,
			errors.New("amount must be greater than zero"))
	}
	ref := req.ProviderRef
	if ref == "" {
		ref = req.ProviderTxnID
	}
	if ref == "" {
		return domain.RefundResult{}, domain.NewProviderError(p.Name(), "refund", false,
			errors.New("payment has no provider reference"))
	}
	var env apiEnvelope
	if err := p.do(ctx, http.MethodPost, "/refund", refundRequest{
		Transaction: ref, Amount: req.AmountMinor, Currency: req.Currency,
	}, &env); err != nil {
		return domain.RefundResult{}, err
	}
	if !env.Status {
		return domain.RefundResult{}, domain.NewProviderError(p.Name(), "refund", false,
			fmt.Errorf("paystack rejected refund: %s", env.Message))
	}
	var data refundData
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return domain.RefundResult{}, domain.NewProviderError(p.Name(), "refund", true,
			fmt.Errorf("decode response: %w", err))
	}
	status := strings.ToLower(data.Status)
	switch status {
	case "failed", "reversed":
		return domain.RefundResult{}, domain.NewProviderError(p.Name(), "refund", false,
			fmt.Errorf("paystack refund status %q", data.Status))
	}
	providerRef := data.Reference
	if providerRef == "" {
		providerRef = data.ID.String()
	}
	return domain.RefundResult{ProviderRef: providerRef, Status: status}, nil
}

func (p *Provider) do(ctx context.Context, method, path string, body any, out *apiEnvelope) error {
	var reader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return domain.NewProviderError(p.Name(), "request", false, err)
		}
		reader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, reader)
	if err != nil {
		return domain.NewProviderError(p.Name(), "request", false, err)
	}
	req.Header.Set("Authorization", "Bearer "+p.secretKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return domain.NewProviderError(p.Name(), "request", true, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return domain.NewProviderError(p.Name(), "response", true, readErr)
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return domain.NewProviderError(p.Name(), "response", true,
			fmt.Errorf("paystack returned %d", resp.StatusCode))
	}
	if resp.StatusCode >= 400 {
		return domain.NewProviderError(p.Name(), "response", false,
			fmt.Errorf("paystack returned %d: %s", resp.StatusCode, sanitize(raw)))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return domain.NewProviderError(p.Name(), "response", true,
			fmt.Errorf("decode response: %w", err))
	}
	return nil
}

func header(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func normalisePhone(phone string) string {
	phone = strings.TrimSpace(phone)
	phone = strings.TrimPrefix(phone, "+")
	phone = strings.ReplaceAll(phone, " ", "")
	phone = strings.ReplaceAll(phone, "-", "")
	if strings.HasPrefix(phone, "0") && len(phone) == 10 {
		return "254" + phone[1:]
	}
	return phone
}

func sanitize(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 256 {
		s = s[:256] + "..."
	}
	// Never echo secrets if a provider includes them in an error body.
	for _, marker := range []string{"sk_", "sk_test_", "sk_live_"} {
		s = strings.ReplaceAll(s, marker, "sk_redacted")
	}
	return s
}

// Ensure the adapter always satisfies the port.
var _ domain.PaymentProvider = (*Provider)(nil)
