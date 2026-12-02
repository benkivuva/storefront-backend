package oscu

import (
	"bytes"
	"context"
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

const (
	endpointSale       = "/api/v1/invoices/sale"
	endpointCreditNote = "/api/v1/invoices/credit-note" //nolint:gosec // static URL path, not a credential
	endpointStatus     = "/api/v1/invoices/status"
)

// transport owns HTTP mechanics and status classification. It deliberately
// knows nothing about domain totals or invoice lines.
type transport struct {
	baseURL      string
	tin          string
	branchID     string
	deviceSerial string
	commKey      string
	clientID     string
	clientSecret string
	client       *http.Client
}

func newTransport(cfg Config) *transport {
	base := strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		client = &http.Client{Timeout: timeout}
	}
	// Never follow a redirect to a different host: a KRA endpoint must not
	// be able to bounce credentials to an attacker-controlled host.
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) == 0 {
			return nil
		}
		if req.URL.Host != via[0].URL.Host {
			return http.ErrUseLastResponse
		}
		if len(via) >= 3 {
			return errors.New("oscu: too many redirects")
		}
		return nil
	}
	return &transport{
		baseURL: base, tin: cfg.TIN, branchID: cfg.BranchID,
		deviceSerial: cfg.DeviceSerial, commKey: cfg.CommKey,
		clientID: cfg.ClientID, clientSecret: cfg.ClientSecret, client: client,
	}
}

// postJSON sends a JSON body to a fixed endpoint. The path is never built from
// user input, and parameters travel in the body rather than string
// interpolation.
func (t *transport) postJSON(ctx context.Context, op, endpoint string, body any) ([]byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, domain.NewProviderError("etims", op, false, fmt.Errorf("encode request: %w", err))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, domain.NewProviderError("etims", op, false, fmt.Errorf("build request: %w", err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-KRA-TIN", t.tin)
	req.Header.Set("X-KRA-Branch-Id", t.branchID)
	req.Header.Set("X-KRA-Device-Serial", t.deviceSerial)
	req.Header.Set("X-KRA-Comm-Key", t.commKey)
	if t.clientID != "" {
		req.SetBasicAuth(url.QueryEscape(t.clientID), url.QueryEscape(t.clientSecret))
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, classifyNetworkError(op, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, domain.NewProviderError("etims", op, true, fmt.Errorf("read response: %w", err))
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	return nil, classifyStatus(op, resp.StatusCode, raw)
}

func classifyNetworkError(op string, err error) error {
	// Unknown network failures are retryable: a timeout may hide a successful
	// submission, and the internal invoice number makes a retry safe.
	return domain.NewProviderError("etims", op, true, err)
}

func classifyStatus(op string, status int, body []byte) error {
	msg := responseMessage(body)
	switch {
	case status == http.StatusConflict:
		return &DuplicateError{Op: op, Message: msg}
	case status == http.StatusTooManyRequests:
		return domain.NewProviderError("etims", op, true, fmt.Errorf("429 rate limited: %s", msg))
	case status >= 500:
		return domain.NewProviderError("etims", op, true, fmt.Errorf("%d temporarily unavailable: %s", status, msg))
	case status == http.StatusBadRequest, status == http.StatusUnauthorized,
		status == http.StatusForbidden, status == http.StatusUnprocessableEntity:
		return domain.NewProviderError("etims", op, false, fmt.Errorf("%d rejected: %s", status, msg))
	default:
		return domain.NewProviderError("etims", op, false, fmt.Errorf("unexpected status %d: %s", status, msg))
	}
}

// DuplicateError means KRA reports that this internal invoice number was
// already accepted. The provider reconciles through Status rather than
// creating a second statutory invoice.
type DuplicateError struct {
	Op      string
	Message string
}

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("etims: %s: duplicate submission: %s", e.Op, e.Message)
}

func (e *DuplicateError) Unwrap() error { return domain.ErrDuplicateInvoice }

// IsDuplicate reports whether err is a duplicate submission.
func IsDuplicate(err error) bool {
	var d *DuplicateError
	return errors.As(err, &d)
}
