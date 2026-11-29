// Package daraja implements the domain.PaymentProvider port for Safaricom
// Daraja (M-Pesa STK Push). It is a sandbox/live adapter selected by
// configuration; the mock adapter remains the default for local development
// and CI.
package daraja

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

const defaultBaseURL = "https://sandbox.safaricom.co.ke"

type Config struct {
	ConsumerKey        string
	ConsumerSecret     string
	Shortcode          string
	Passkey            string
	BaseURL            string
	CallbackBaseURL    string
	CallbackPathToken  string
	AllowedIPs         []netip.Prefix
	InitiatorName      string
	SecurityCredential string
	HTTPClient         *http.Client
	Now                func() time.Time
}

type Provider struct {
	consumerKey        string
	consumerSecret     string
	shortcode          string
	passkey            string
	baseURL            string
	callbackBaseURL    string
	callbackPathToken  string
	allowedIPs         []netip.Prefix
	initiatorName      string
	securityCredential string
	client             *http.Client
	now                func() time.Time

	tokenMu     sync.Mutex
	token       string
	tokenExpiry time.Time
}

func NewProvider(cfg Config) (*Provider, error) {
	var missing []string
	for name, value := range map[string]string{
		"consumer key":        cfg.ConsumerKey,
		"consumer secret":     cfg.ConsumerSecret,
		"shortcode":           cfg.Shortcode,
		"passkey":             cfg.Passkey,
		"callback path token": cfg.CallbackPathToken,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("daraja: missing %s", strings.Join(missing, ", "))
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = defaultBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Provider{
		consumerKey:        cfg.ConsumerKey,
		consumerSecret:     cfg.ConsumerSecret,
		shortcode:          cfg.Shortcode,
		passkey:            cfg.Passkey,
		baseURL:            base,
		callbackBaseURL:    strings.TrimRight(cfg.CallbackBaseURL, "/"),
		callbackPathToken:  cfg.CallbackPathToken,
		allowedIPs:         cfg.AllowedIPs,
		initiatorName:      cfg.InitiatorName,
		securityCredential: cfg.SecurityCredential,
		client:             client,
		now:                now,
	}, nil
}

func (p *Provider) Name() string { return "mpesa_daraja" }

// CallbackPath returns the secret webhook path the router must expose.
func (p *Provider) CallbackPath() string {
	return "/api/v1/webhooks/daraja/" + p.callbackPathToken + "/stk"
}

type stkPushRequest struct {
	BusinessShortCode string `json:"BusinessShortCode"`
	Password          string `json:"Password"`
	Timestamp         string `json:"Timestamp"`
	TransactionType   string `json:"TransactionType"`
	Amount            int64  `json:"Amount"`
	PartyA            string `json:"PartyA"`
	PartyB            string `json:"PartyB"`
	PhoneNumber       string `json:"PhoneNumber"`
	CallBackURL       string `json:"CallBackURL"`
	AccountReference  string `json:"AccountReference"`
	TransactionDesc   string `json:"TransactionDesc"`
}

type stkPushResponse struct {
	MerchantRequestID   string `json:"MerchantRequestID"`
	CheckoutRequestID   string `json:"CheckoutRequestID"`
	ResponseCode        string `json:"ResponseCode"`
	ResponseDescription string `json:"ResponseDescription"`
	CustomerMessage     string `json:"CustomerMessage"`
}

func (p *Provider) Initiate(ctx context.Context, req domain.InitiateRequest) (domain.InitiateResult, error) {
	phone, err := NormalisePhone(req.CustomerPhone)
	if err != nil {
		return domain.InitiateResult{}, domain.NewProviderError(p.Name(), "initiate", false, err)
	}
	if req.AmountMinor <= 0 {
		return domain.InitiateResult{}, domain.NewProviderError(p.Name(), "initiate", false,
			errors.New("amount must be greater than zero"))
	}
	timestamp := p.now().Format("20060102150405")
	password := base64.StdEncoding.EncodeToString([]byte(p.shortcode + p.passkey + timestamp))

	callback := p.callbackBaseURL + p.CallbackPath()
	if p.callbackBaseURL == "" {
		return domain.InitiateResult{}, domain.NewProviderError(p.Name(), "initiate", false,
			errors.New("callback base URL is not configured"))
	}

	body := stkPushRequest{
		BusinessShortCode: p.shortcode,
		Password:          password,
		Timestamp:         timestamp,
		TransactionType:   "CustomerPayBillOnline",
		Amount:            req.AmountMinor,
		PartyA:            phone,
		PartyB:            p.shortcode,
		PhoneNumber:       phone,
		CallBackURL:       callback,
		AccountReference:  shortReference(req.Reference),
		TransactionDesc:   "Storefront order " + req.OrderID.String(),
	}

	var out stkPushResponse
	if err := p.do(ctx, http.MethodPost, "/mpesa/stkpush/v1/processrequest", body, &out); err != nil {
		return domain.InitiateResult{}, err
	}
	if out.ResponseCode != "0" {
		return domain.InitiateResult{}, domain.NewProviderError(p.Name(), "initiate", false,
			fmt.Errorf("daraja rejected STK push: %s %s", out.ResponseCode, out.ResponseDescription))
	}
	if out.CheckoutRequestID == "" {
		return domain.InitiateResult{}, domain.NewProviderError(p.Name(), "initiate", true,
			errors.New("daraja returned no CheckoutRequestID"))
	}
	return domain.InitiateResult{
		ProviderRef: out.CheckoutRequestID,
		NextAction:  domain.NextAction{Type: "await_prompt"},
	}, nil
}

type callbackMetadataItem struct {
	Name  string          `json:"Name"`
	Value json.RawMessage `json:"Value"`
}

type stkCallbackEnvelope struct {
	Body struct {
		STKCallback struct {
			MerchantRequestID string     `json:"MerchantRequestID"`
			CheckoutRequestID string     `json:"CheckoutRequestID"`
			ResultCode        flexString `json:"ResultCode"`
			ResultDesc        string     `json:"ResultDesc"`
			CallbackMetadata  struct {
				Item []callbackMetadataItem `json:"Item"`
			} `json:"CallbackMetadata"`
		} `json:"stkCallback"`
	} `json:"Body"`
}

func (p *Provider) VerifyWebhook(ctx context.Context, rawBody []byte, headers map[string]string) (domain.WebhookEvent, error) {
	token := header(headers, "x-daraja-callback-token")
	if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(p.callbackPathToken)) != 1 {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "webhook", false,
			domain.ErrInvalidWebhookSignature)
	}
	if len(p.allowedIPs) > 0 {
		ip := header(headers, "x-real-ip")
		if ip == "" {
			ip = header(headers, "x-forwarded-for")
		}
		if ip != "" && !allowed(ip, p.allowedIPs) {
			return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "webhook", false,
				domain.ErrWebhookIPNotAllowed)
		}
	}

	var env stkCallbackEnvelope
	if err := json.Unmarshal(rawBody, &env); err != nil {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "webhook", false,
			fmt.Errorf("decode callback: %w", err))
	}
	cb := env.Body.STKCallback
	if cb.CheckoutRequestID == "" {
		return domain.WebhookEvent{}, domain.NewProviderError(p.Name(), "webhook", false,
			errors.New("missing CheckoutRequestID"))
	}

	receipt, amount := callbackMetadata(cb.CallbackMetadata.Item)
	evt := domain.WebhookEvent{
		ProviderEventID: cb.CheckoutRequestID + ":" + cb.ResultCode.String() + ":" + receipt,
		ProviderRef:     cb.CheckoutRequestID,
		AmountMinor:     amount,
		Currency:        "KES",
		ProviderTxnID:   receipt,
		RawPayload:      rawBody,
		SignatureValid:  true,
	}

	switch cb.ResultCode.String() {
	case "0":
		// A callback is not proof of payment. Confirm with STK Push Query
		// before the payment can become SUCCEEDED.
		confirmed, err := p.Status(ctx, cb.CheckoutRequestID)
		if err != nil {
			return domain.WebhookEvent{}, err
		}
		switch confirmed.Status {
		case domain.PaymentSucceeded:
			evt.Status = domain.PaymentSucceeded
			if evt.ProviderTxnID == "" {
				evt.ProviderTxnID = confirmed.ProviderTxnID
			}
			if evt.AmountMinor == 0 {
				evt.AmountMinor = confirmed.AmountMinor
			}
		case domain.PaymentPending:
			evt.Status = domain.PaymentPending
		default:
			evt.Status = domain.PaymentFailed
			evt.FailureReason = confirmed.FailureReason
			if evt.FailureReason == "" {
				evt.FailureReason = "STK query did not confirm payment"
			}
		}
	default:
		evt.Status = domain.PaymentFailed
		evt.FailureReason = resultReason(cb.ResultCode.String(), cb.ResultDesc)
	}
	return evt, nil
}

type stkQueryRequest struct {
	BusinessShortCode string `json:"BusinessShortCode"`
	Password          string `json:"Password"`
	Timestamp         string `json:"Timestamp"`
	CheckoutRequestID string `json:"CheckoutRequestID"`
}

type stkQueryResponse struct {
	ResponseCode        string     `json:"ResponseCode"`
	ResponseDescription string     `json:"ResponseDescription"`
	MerchantRequestID   string     `json:"MerchantRequestID"`
	CheckoutRequestID   string     `json:"CheckoutRequestID"`
	ResultCode          flexString `json:"ResultCode"`
	ResultDesc          string     `json:"ResultDesc"`
}

func (p *Provider) Status(ctx context.Context, providerRef string) (domain.WebhookEvent, error) {
	timestamp := p.now().Format("20060102150405")
	password := base64.StdEncoding.EncodeToString([]byte(p.shortcode + p.passkey + timestamp))
	var out stkQueryResponse
	err := p.do(ctx, http.MethodPost, "/mpesa/stkpushquery/v1/query", stkQueryRequest{
		BusinessShortCode: p.shortcode,
		Password:          password,
		Timestamp:         timestamp,
		CheckoutRequestID: providerRef,
	}, &out)
	if err != nil {
		return domain.WebhookEvent{}, err
	}
	evt := domain.WebhookEvent{
		ProviderRef:    providerRef,
		Currency:       "KES",
		SignatureValid: true,
	}
	switch out.ResultCode.String() {
	case "0":
		evt.Status = domain.PaymentSucceeded
	case "1032", "1037", "1", "2001", "1019", "1001":
		evt.Status = domain.PaymentFailed
		evt.FailureReason = resultReason(out.ResultCode.String(), out.ResultDesc)
	default:
		// A request-level error means the transaction is still being
		// processed (or the query raced the callback). Treat it as pending so
		// the reconciler retries instead of failing a real charge.
		if out.ResponseCode != "" && out.ResponseCode != "0" {
			evt.Status = domain.PaymentPending
			evt.FailureReason = out.ResponseDescription
		} else {
			evt.Status = domain.PaymentPending
		}
	}
	return evt, nil
}

type reversalRequest struct {
	InitiatorName          string `json:"InitiatorName"`
	SecurityCredential     string `json:"SecurityCredential"`
	CommandID              string `json:"CommandID"`
	TransactionID          string `json:"TransactionID"`
	Amount                 int64  `json:"Amount"`
	ReceiverParty          string `json:"ReceiverParty"`
	RecieverIdentifierType string `json:"RecieverIdentifierType"`
	Remarks                string `json:"Remarks"`
	Occasion               string `json:"Occasion"`
	QueueTimeOutURL        string `json:"QueueTimeOutURL"`
	ResultURL              string `json:"ResultURL"`
}

type reversalResponse struct {
	ConversationID           string `json:"ConversationID"`
	OriginatorConversationID string `json:"OriginatorConversationID"`
	ResponseCode             string `json:"ResponseCode"`
	ResponseDescription      string `json:"ResponseDescription"`
}

func (p *Provider) Refund(ctx context.Context, req domain.RefundRequest) (domain.RefundResult, error) {
	if p.initiatorName == "" || p.securityCredential == "" {
		return domain.RefundResult{}, domain.NewProviderError(p.Name(), "refund", false,
			domain.ErrProviderRefundUnsupported)
	}
	receipt := req.ProviderTxnID
	if receipt == "" {
		return domain.RefundResult{}, domain.NewProviderError(p.Name(), "refund", false,
			errors.New("payment has no M-Pesa receipt"))
	}
	body := reversalRequest{
		InitiatorName:          p.initiatorName,
		SecurityCredential:     p.securityCredential,
		CommandID:              "TransactionReversal",
		TransactionID:          receipt,
		Amount:                 req.AmountMinor,
		ReceiverParty:          p.shortcode,
		RecieverIdentifierType: "11",
		Remarks:                shortReference(req.Reason),
		Occasion:               "refund",
		QueueTimeOutURL:        p.callbackBaseURL + "/api/v1/webhooks/daraja/" + p.callbackPathToken + "/reversal-timeout",
		ResultURL:              p.callbackBaseURL + "/api/v1/webhooks/daraja/" + p.callbackPathToken + "/reversal-result",
	}
	var out reversalResponse
	if err := p.do(ctx, http.MethodPost, "/mpesa/reversal/v1/request", body, &out); err != nil {
		return domain.RefundResult{}, err
	}
	if out.ResponseCode != "0" {
		return domain.RefundResult{}, domain.NewProviderError(p.Name(), "refund", false,
			fmt.Errorf("daraja rejected reversal: %s %s", out.ResponseCode, out.ResponseDescription))
	}
	return domain.RefundResult{ProviderRef: out.ConversationID, Status: "pending"}, nil
}

func (p *Provider) accessToken(ctx context.Context) (string, error) {
	p.tokenMu.Lock()
	defer p.tokenMu.Unlock()

	now := p.now()
	if p.token != "" && now.Before(p.tokenExpiry) {
		return p.token, nil
	}

	u := p.baseURL + "/oauth/v1/generate?grant_type=client_credentials"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", domain.NewProviderError(p.Name(), "oauth", false, err)
	}
	req.SetBasicAuth(p.consumerKey, p.consumerSecret)

	resp, err := p.client.Do(req)
	if err != nil {
		return "", domain.NewProviderError(p.Name(), "oauth", true, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return "", domain.NewProviderError(p.Name(), "oauth", true,
			fmt.Errorf("daraja oauth returned %d", resp.StatusCode))
	}
	if resp.StatusCode >= 400 {
		return "", domain.NewProviderError(p.Name(), "oauth", false,
			fmt.Errorf("daraja oauth returned %d", resp.StatusCode))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   string `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", domain.NewProviderError(p.Name(), "oauth", true, err)
	}
	if out.AccessToken == "" {
		return "", domain.NewProviderError(p.Name(), "oauth", true,
			errors.New("daraja oauth returned an empty token"))
	}
	ttl := 55 * time.Minute
	if secs, err := strconv.Atoi(out.ExpiresIn); err == nil && secs > 0 {
		ttl = time.Duration(secs) * time.Second
	}
	p.token = out.AccessToken
	p.tokenExpiry = now.Add(ttl - ttl/5) // refresh at ~80% of lifetime
	return p.token, nil
}

func (p *Provider) do(ctx context.Context, method, path string, body any, out any) error {
	token, err := p.accessToken(ctx)
	if err != nil {
		return err
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return domain.NewProviderError(p.Name(), "request", false, err)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, bytes.NewReader(buf))
	if err != nil {
		return domain.NewProviderError(p.Name(), "request", false, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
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
			fmt.Errorf("daraja returned %d", resp.StatusCode))
	}
	if resp.StatusCode >= 400 {
		return domain.NewProviderError(p.Name(), "response", false,
			fmt.Errorf("daraja returned %d", resp.StatusCode))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return domain.NewProviderError(p.Name(), "response", true,
			fmt.Errorf("decode response: %w", err))
	}
	return nil
}

func callbackMetadata(items []callbackMetadataItem) (receipt string, amount int64) {
	for _, item := range items {
		switch item.Name {
		case "MpesaReceiptNumber":
			receipt = rawString(item.Value)
		case "Amount":
			amount = rawInt(item.Value)
		}
	}
	return receipt, amount
}

func rawString(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}

func rawInt(raw json.RawMessage) int64 {
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return int64(f)
		}
	}
	var f float64
	_ = json.Unmarshal(raw, &f)
	return int64(f)
}

// NormalisePhone converts common Kenyan formats to 2547XXXXXXXX.
func NormalisePhone(phone string) (string, error) {
	phone = strings.TrimSpace(phone)
	phone = strings.ReplaceAll(phone, " ", "")
	phone = strings.ReplaceAll(phone, "-", "")
	phone = strings.TrimPrefix(phone, "+")
	if strings.HasPrefix(phone, "0") && len(phone) == 10 {
		phone = "254" + phone[1:]
	}
	if len(phone) != 12 || !strings.HasPrefix(phone, "254") {
		return "", fmt.Errorf("invalid Kenyan phone number %q", phone)
	}
	for _, r := range phone {
		if r < '0' || r > '9' {
			return "", fmt.Errorf("invalid Kenyan phone number %q", phone)
		}
	}
	return phone, nil
}

func resultReason(code, desc string) string {
	if desc != "" {
		return desc
	}
	switch code {
	case "1032":
		return "cancelled by user"
	case "1037":
		return "timed out waiting for PIN"
	case "1":
		return "insufficient funds"
	case "2001":
		return "wrong PIN"
	default:
		return "payment failed with result code " + code
	}
}

func header(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func allowed(ip string, prefixes []netip.Prefix) bool {
	if i := strings.IndexByte(ip, ','); i >= 0 {
		ip = ip[:i]
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return false
	}
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func shortReference(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "storefront"
	}
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// flexString accepts both JSON strings and numbers. Daraja is inconsistent
// between endpoints.
type flexString string

func (f *flexString) UnmarshalJSON(raw []byte) error {
	s := strings.TrimSpace(string(raw))
	s = strings.Trim(s, `"`)
	*f = flexString(s)
	return nil
}

func (f flexString) String() string { return string(f) }

var _ domain.PaymentProvider = (*Provider)(nil)
