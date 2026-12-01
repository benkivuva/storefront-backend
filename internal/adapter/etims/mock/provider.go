// Package mock is the default eTIMS adapter and the contract-test harness.
// It never opens a network connection: every response is scripted in memory.
// Production code cannot reach it unless ETIMS_MODE=mock.
package mock

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// Script is one queued provider outcome. Err takes precedence over Result.
type Script struct {
	Result domain.IssuedInvoice
	Err    error
}

type Provider struct {
	mu       sync.Mutex
	queue    []Script
	issued   map[string]domain.IssuedInvoice
	requests int
	now      func() time.Time
}

func NewProvider() *Provider {
	return &Provider{issued: make(map[string]domain.IssuedInvoice), now: time.Now}
}

func (p *Provider) Name() string { return "etims-mock" }

func (p *Provider) SetNext(s Script) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = append([]Script{s}, p.queue...)
}

func (p *Provider) Enqueue(s Script) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = append(p.queue, s)
}

// Requests reports how many provider calls were made. Tests use it to prove
// idempotency (one call for duplicate events).
func (p *Provider) Requests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests
}

func (p *Provider) IssueSale(ctx context.Context, inv domain.SaleInvoice) (domain.IssuedInvoice, error) {
	return p.issue("sale", inv.InvoiceNumber, ctx)
}

func (p *Provider) IssueCreditNote(ctx context.Context, cn domain.CreditNote) (domain.IssuedInvoice, error) {
	return p.issue("credit_note", cn.InvoiceNumber, ctx)
}

func (p *Provider) issue(kind string, invoiceNumber int64, ctx context.Context) (domain.IssuedInvoice, error) {
	if err := ctx.Err(); err != nil {
		return domain.IssuedInvoice{}, domain.NewProviderError("etims-mock", kind, true, err)
	}
	p.mu.Lock()
	p.requests++
	var script Script
	if len(p.queue) > 0 {
		script = p.queue[0]
		p.queue = p.queue[1:]
	}
	p.mu.Unlock()

	if script.Err != nil {
		return domain.IssuedInvoice{}, script.Err
	}
	if script.Result.ProviderRef != "" || script.Result.ProviderInvoiceNumber != "" {
		p.remember(script.Result)
		return script.Result, nil
	}

	ref := fmt.Sprintf("MOCK-%s-%d", kind, invoiceNumber)
	result := domain.IssuedInvoice{
		ProviderRef:           ref,
		ProviderInvoiceNumber: fmt.Sprintf("ETIMS-%d", invoiceNumber),
		ReceiptSignature:      "mock-signature-" + ref,
		QRPayload:             "https://etims.mock/receipt/" + ref,
		IssuedAt:              p.now().UTC(),
		RawResponse:           []byte(`{"provider":"etims-mock","result":"ok"}`),
	}
	p.remember(result)
	return result, nil
}

func (p *Provider) Status(ctx context.Context, ref string) (domain.IssuedInvoice, error) {
	if err := ctx.Err(); err != nil {
		return domain.IssuedInvoice{}, domain.NewProviderError("etims-mock", "status", true, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	result, ok := p.issued[ref]
	if !ok {
		return domain.IssuedInvoice{}, domain.NewProviderError("etims-mock", "status", false, errors.New("unknown reference"))
	}
	return result, nil
}

func (p *Provider) remember(result domain.IssuedInvoice) {
	if result.ProviderRef == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.issued[result.ProviderRef] = result
}

// Retryable builds a scripted transient failure. op is sale, credit_note, or
// status.
func Retryable(op, message string) Script {
	return Script{Err: domain.NewProviderError("etims-mock", op, true, errors.New(message))}
}

// Permanent builds a scripted permanent failure.
func Permanent(op, message string) Script {
	return Script{Err: domain.NewProviderError("etims-mock", op, false, errors.New(message))}
}

// Duplicate builds a scripted duplicate-submission failure. The service maps
// it to Status and adopts an already-issued invoice when one exists.
func Duplicate(invoiceNumber int64) Script {
	return Script{Err: &DuplicateError{InvoiceNumber: invoiceNumber}}
}

type DuplicateError struct{ InvoiceNumber int64 }

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("etims-mock: duplicate invoice %d", e.InvoiceNumber)
}

func (e *DuplicateError) Unwrap() error { return domain.ErrDuplicateInvoice }

// IsDuplicate reports whether err represents an already-submitted invoice.
func IsDuplicate(err error) bool {
	var d *DuplicateError
	return errors.As(err, &d) || strings.Contains(strings.ToLower(errString(err)), "duplicate")
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
