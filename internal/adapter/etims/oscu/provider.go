// Package oscu implements the domain.TaxInvoiceProvider port for KRA eTIMS
// using the OSCU/VSCU HTTP shape. Field names live in mapper.go because the
// public specification is still unverified against KRA onboarding docs.
package oscu

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type Config struct {
	BaseURL      string
	TIN          string
	BranchID     string
	DeviceSerial string
	CommKey      string
	ClientID     string
	ClientSecret string
	Timeout      time.Duration
	HTTPClient   *http.Client
	TaxCodes     TaxCodes
}

// TaxCodes maps the internal tax class to the KRA item tax code. The defaults
// are provisional and must be confirmed by Finance/Tax before live mode.
type TaxCodes struct {
	Standard string
	Zero     string
	Exempt   string
}

func (c TaxCodes) For(class domain.TaxClass) string {
	switch class {
	case domain.TaxStandard16:
		return c.Standard
	case domain.TaxZeroRated:
		return c.Zero
	case domain.TaxExempt:
		return c.Exempt
	default:
		return ""
	}
}

type Provider struct {
	transport *transport
	codes     TaxCodes
	now       func() time.Time
}

func NewProvider(cfg Config) (*Provider, error) {
	if cfg.BaseURL == "" {
		return nil, errors.New("oscu: base URL required")
	}
	if cfg.TIN == "" || cfg.BranchID == "" || cfg.DeviceSerial == "" || cfg.CommKey == "" {
		return nil, errors.New("oscu: TIN, branch id, device serial, and communication key are required")
	}
	codes := cfg.TaxCodes
	if codes.Standard == "" {
		codes.Standard = "A"
	}
	if codes.Zero == "" {
		codes.Zero = "B"
	}
	if codes.Exempt == "" {
		codes.Exempt = "C"
	}
	return &Provider{transport: newTransport(cfg), codes: codes, now: time.Now}, nil
}

func (p *Provider) Name() string { return "etims-oscu" }

func (p *Provider) IssueSale(ctx context.Context, inv domain.SaleInvoice) (domain.IssuedInvoice, error) {
	raw, err := p.transport.postJSON(ctx, "issue_sale", endpointSale, buildSaleRequest(inv, p.codes))
	if err != nil {
		if IsDuplicate(err) {
			return p.reconcile(ctx, "issue_sale", inv.InvoiceNumber)
		}
		return domain.IssuedInvoice{}, err
	}
	return parseIssued(raw, p.now())
}

func (p *Provider) IssueCreditNote(ctx context.Context, cn domain.CreditNote) (domain.IssuedInvoice, error) {
	raw, err := p.transport.postJSON(ctx, "issue_credit_note", endpointCreditNote, buildCreditNoteRequest(cn, p.codes))
	if err != nil {
		if IsDuplicate(err) {
			return p.reconcile(ctx, "issue_credit_note", cn.InvoiceNumber)
		}
		return domain.IssuedInvoice{}, err
	}
	return parseIssued(raw, p.now())
}

// Status looks an invoice up by the stable internal invoice number.
func (p *Provider) Status(ctx context.Context, ref string) (domain.IssuedInvoice, error) {
	raw, err := p.transport.postJSON(ctx, "status", endpointStatus, statusRequestJSON{Reference: ref})
	if err != nil {
		return domain.IssuedInvoice{}, err
	}
	return parseIssued(raw, p.now())
}

// reconcile resolves a duplicate submission by asking for the already-issued
// invoice. If KRA cannot find it, the duplicate is treated as a permanent
// failure so the admin queue surfaces it instead of retrying forever.
func (p *Provider) reconcile(ctx context.Context, op string, invoiceNumber int64) (domain.IssuedInvoice, error) {
	ref := strconv.FormatInt(invoiceNumber, 10)
	issued, err := p.Status(ctx, ref)
	if err == nil {
		return issued, nil
	}
	if domain.IsRetryable(err) {
		return domain.IssuedInvoice{}, err
	}
	return domain.IssuedInvoice{}, domain.NewProviderError("etims", op, false,
		fmt.Errorf("duplicate submission but status lookup failed: %w", err))
}
