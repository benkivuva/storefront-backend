package domain

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

var (
	ErrInvalidTaxInvoiceKind     = errors.New("domain: invalid tax invoice kind")
	ErrInvalidTaxInvoiceStatus   = errors.New("domain: invalid tax invoice status")
	ErrInvalidTaxInvoiceState    = errors.New("domain: illegal tax invoice transition")
	ErrTaxInvoiceEmptyError      = errors.New("domain: failed tax invoice requires an error")
	ErrTaxInvoiceEmptyCurrency   = errors.New("domain: tax invoice requires a currency")
	ErrTaxInvoiceNegativeAmount  = errors.New("domain: tax invoice amount must be non-negative")
	ErrTaxInvoiceNotRetryable    = errors.New("domain: tax invoice is not retryable")
	ErrTaxInvoiceAlreadyIssued   = errors.New("domain: tax invoice is already issued")
	ErrCreditNoteWithoutRefund   = errors.New("domain: credit note requires a refund id")
	ErrSaleWithRefund            = errors.New("domain: sale invoice cannot reference a refund")
	ErrCreditNoteExceedsOriginal = errors.New("domain: credit note exceeds creditable amount")
	ErrDuplicateInvoice          = errors.New("domain: provider reports a duplicate invoice")
)

// TaxInvoiceKind distinguishes the sale document from its reversal.
type TaxInvoiceKind string

const (
	TaxInvoiceSale       TaxInvoiceKind = "SALE"
	TaxInvoiceCreditNote TaxInvoiceKind = "CREDIT_NOTE"
)

func (k TaxInvoiceKind) IsValid() bool {
	switch k {
	case TaxInvoiceSale, TaxInvoiceCreditNote:
		return true
	}
	return false
}

// TaxInvoiceStatus is the durable state machine. ISSUED and FAILED are
// terminal for a given attempt; PAUSED means the retry budget was exhausted
// while the provider was still failing transiently (for example a multi-hour
// KRA outage). PAUSED rows are resumed by the retry worker after a long
// cooldown or by an explicit admin retry, so a provider outage cannot convert
// every invoice to a permanent manual failure.
type TaxInvoiceStatus string

const (
	TaxInvoicePending TaxInvoiceStatus = "PENDING"
	TaxInvoiceIssued  TaxInvoiceStatus = "ISSUED"
	TaxInvoiceFailed  TaxInvoiceStatus = "FAILED"
	TaxInvoicePaused  TaxInvoiceStatus = "PAUSED"
)

func (s TaxInvoiceStatus) IsValid() bool {
	switch s {
	case TaxInvoicePending, TaxInvoiceIssued, TaxInvoiceFailed, TaxInvoicePaused:
		return true
	}
	return false
}

// InvoiceLine is one line of a sale invoice or credit note. Amounts are
// integer minor units; the provider mapper converts them to decimal strings
// and never uses floating point.
type InvoiceLine struct {
	ItemCode        string
	Description     string
	Quantity        int
	UnitPriceMinor  int64
	GrossMinor      int64
	TaxClass        TaxClass
	TaxRateBp       int
	VATMinor        int64
	ProductID       ID
	SourceLineIndex int
}

// SaleInvoice is the provider-neutral request to issue a sale invoice.
type SaleInvoice struct {
	OrderID       ID
	OrderNumber   int64
	InvoiceNumber int64
	Currency      string
	Lines         []InvoiceLine
	SubtotalMinor int64
	TaxMinor      int64
	TotalMinor    int64
	IssuedAt      time.Time
}

// CreditNote is the provider-neutral request to reverse part or all of a
// previously issued sale invoice.
type CreditNote struct {
	OrderID           ID
	RefundID          ID
	InvoiceNumber     int64
	OriginalInvoiceNo int64
	Currency          string
	Reason            string
	Lines             []InvoiceLine
	SubtotalMinor     int64
	TaxMinor          int64
	TotalMinor        int64
	IssuedAt          time.Time
}

// IssuedInvoice is the provider's receipt for a successful submission.
type IssuedInvoice struct {
	ProviderRef           string
	ProviderInvoiceNumber string
	ReceiptSignature      string
	QRPayload             string
	IssuedAt              time.Time
	RawResponse           []byte
}

// TaxInvoice is the durable aggregate persisted in Postgres.
type TaxInvoice struct {
	ID                    ID
	InvoiceNumber         int64
	OrderID               ID
	RefundID              ID
	Kind                  TaxInvoiceKind
	Status                TaxInvoiceStatus
	Currency              string
	AmountMinor           int64 // gross, VAT-inclusive, in minor units
	TaxMinor              int64
	ProviderRef           string
	ProviderInvoiceNumber string
	ReceiptSignature      string
	QRPayload             string
	Attempts              int
	NextAttemptAt         time.Time
	LastError             string
	RequestPayload        []byte
	ResponsePayload       []byte
	IssuedAt              time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// NewTaxInvoice creates a PENDING invoice. A SALE has no refund id; a
// CREDIT_NOTE requires one.
func NewTaxInvoice(id, orderID, refundID ID, kind TaxInvoiceKind, currency string, amountMinor, taxMinor int64, at time.Time) (*TaxInvoice, error) {
	if id.IsZero() || orderID.IsZero() {
		return nil, ErrInvalidID
	}
	if !kind.IsValid() {
		return nil, fmt.Errorf("%w: %q", ErrInvalidTaxInvoiceKind, kind)
	}
	if kind == TaxInvoiceSale && !refundID.IsZero() {
		return nil, ErrSaleWithRefund
	}
	if kind == TaxInvoiceCreditNote && refundID.IsZero() {
		return nil, ErrCreditNoteWithoutRefund
	}
	if currency == "" {
		return nil, ErrTaxInvoiceEmptyCurrency
	}
	if amountMinor < 0 || taxMinor < 0 {
		return nil, ErrTaxInvoiceNegativeAmount
	}
	return &TaxInvoice{
		ID: id, OrderID: orderID, RefundID: refundID, Kind: kind,
		Status: TaxInvoicePending, Currency: currency,
		AmountMinor: amountMinor, TaxMinor: taxMinor,
		CreatedAt: at, UpdatedAt: at,
	}, nil
}

// RehydrateTaxInvoice rebuilds an invoice from persistence.
func RehydrateTaxInvoice(inv TaxInvoice) (*TaxInvoice, error) {
	if !inv.Kind.IsValid() {
		return nil, fmt.Errorf("%w: %q", ErrInvalidTaxInvoiceKind, inv.Kind)
	}
	if !inv.Status.IsValid() {
		return nil, fmt.Errorf("%w: %q", ErrInvalidTaxInvoiceStatus, inv.Status)
	}
	return &inv, nil
}

// MarkIssued records a successful provider submission. ISSUED is terminal.
func (t *TaxInvoice) MarkIssued(issued IssuedInvoice, at time.Time) error {
	if t.Status == TaxInvoiceIssued {
		return ErrTaxInvoiceAlreadyIssued
	}
	if t.Status != TaxInvoicePending && t.Status != TaxInvoicePaused && t.Status != TaxInvoiceFailed {
		return fmt.Errorf("%w: %s -> ISSUED", ErrInvalidTaxInvoiceState, t.Status)
	}
	if issued.ProviderRef == "" && issued.ProviderInvoiceNumber == "" {
		return errors.New("domain: issued invoice requires a provider reference")
	}
	t.Status = TaxInvoiceIssued
	t.ProviderRef = issued.ProviderRef
	t.ProviderInvoiceNumber = issued.ProviderInvoiceNumber
	t.ReceiptSignature = issued.ReceiptSignature
	t.QRPayload = issued.QRPayload
	t.ResponsePayload = issued.RawResponse
	if issued.IssuedAt.IsZero() {
		issued.IssuedAt = at
	}
	t.IssuedAt = issued.IssuedAt
	t.LastError = ""
	t.NextAttemptAt = time.Time{}
	t.UpdatedAt = at
	return nil
}

// MarkFailed records a permanent, actionable failure.
func (t *TaxInvoice) MarkFailed(reason string, at time.Time) error {
	if t.Status == TaxInvoiceIssued {
		return ErrTaxInvoiceAlreadyIssued
	}
	if reason == "" {
		return ErrTaxInvoiceEmptyError
	}
	t.Status = TaxInvoiceFailed
	t.LastError = reason
	t.NextAttemptAt = time.Time{}
	t.UpdatedAt = at
	return nil
}

// ScheduleRetry records one transient failure and the next attempt time.
// Attempts always increment so the retry worker can enforce a cap.
func (t *TaxInvoice) ScheduleRetry(reason string, next time.Time, at time.Time) error {
	if t.Status != TaxInvoicePending {
		return fmt.Errorf("%w: %s -> PENDING", ErrInvalidTaxInvoiceState, t.Status)
	}
	if reason == "" {
		return ErrTaxInvoiceEmptyError
	}
	if !next.IsZero() && next.Before(at) {
		return errors.New("domain: next attempt time must not be in the past")
	}
	t.Attempts++
	t.LastError = reason
	t.NextAttemptAt = next
	t.UpdatedAt = at
	return nil
}

// MarkPaused stops automatic retries after the attempt budget is spent while
// the provider is still transiently failing. The next attempt is a long
// cooldown rather than a permanent manual failure.
func (t *TaxInvoice) MarkPaused(reason string, next time.Time, at time.Time) error {
	if t.Status != TaxInvoicePending {
		return fmt.Errorf("%w: %s -> PAUSED", ErrInvalidTaxInvoiceState, t.Status)
	}
	if reason == "" {
		return ErrTaxInvoiceEmptyError
	}
	if !next.IsZero() && next.Before(at) {
		return errors.New("domain: paused next attempt must not be in the past")
	}
	t.Attempts++
	t.Status = TaxInvoicePaused
	t.LastError = reason
	t.NextAttemptAt = next
	t.UpdatedAt = at
	return nil
}

// ResetForRetry re-queues a FAILED or PAUSED invoice for an admin retry.
func (t *TaxInvoice) ResetForRetry(at time.Time) error {
	if t.Status == TaxInvoiceIssued {
		return ErrTaxInvoiceAlreadyIssued
	}
	if t.Status != TaxInvoiceFailed && t.Status != TaxInvoicePaused {
		return ErrTaxInvoiceNotRetryable
	}
	t.Status = TaxInvoicePending
	t.Attempts = 0
	t.NextAttemptAt = at
	t.LastError = ""
	t.UpdatedAt = at
	return nil
}

// Getters. The aggregate is immutable from outside the domain package.
func (t *TaxInvoice) IsTerminal() bool { return t.Status == TaxInvoiceIssued }
func (t *TaxInvoice) IsSale() bool     { return t.Kind == TaxInvoiceSale }

// TaxInvoiceFilter narrows an admin queue read.
type TaxInvoiceFilter struct {
	Status  TaxInvoiceStatus
	Kind    TaxInvoiceKind
	OrderID ID
}

// AllocateCreditLines splits a refund amount across the original invoice lines
// proportionally to each line's gross, using the largest-remainder method so
// the allocations sum exactly to refundAmountMinor. VAT is recomputed from the
// allocated gross with the same ExtractVAT rounding used at checkout. A full
// refund copies the original lines unchanged.
//
// The method is deterministic: ties break by source line order, never by map
// iteration. Finance/Tax must approve it before ETIMS_MODE=live.
func AllocateCreditLines(lines []InvoiceLine, refundAmountMinor int64, currency Currency) ([]InvoiceLine, error) {
	if refundAmountMinor < 0 {
		return nil, ErrTaxInvoiceNegativeAmount
	}
	if len(lines) == 0 {
		return nil, ErrEmptyOrderItems
	}

	var totalGross int64
	for _, l := range lines {
		if l.GrossMinor < 0 {
			return nil, ErrTaxInvoiceNegativeAmount
		}
		totalGross += l.GrossMinor
	}
	if totalGross == 0 {
		return nil, errors.New("domain: cannot allocate a credit note across zero-gross lines")
	}
	if refundAmountMinor >= totalGross {
		out := make([]InvoiceLine, len(lines))
		copy(out, lines)
		return out, nil
	}

	type share struct {
		index     int
		floor     int64
		remainder int64
		order     int
	}
	shares := make([]share, 0, len(lines))
	var assigned int64
	for i, l := range lines {
		numerator := refundAmountMinor * l.GrossMinor
		floor := numerator / totalGross
		rem := numerator % totalGross
		shares = append(shares, share{index: i, floor: floor, remainder: rem, order: i})
		assigned += floor
	}

	sort.SliceStable(shares, func(i, j int) bool {
		if shares[i].remainder != shares[j].remainder {
			return shares[i].remainder > shares[j].remainder
		}
		return shares[i].order < shares[j].order
	})
	left := refundAmountMinor - assigned
	for i := 0; i < len(shares) && left > 0; i++ {
		shares[i].floor++
		left--
	}

	out := make([]InvoiceLine, len(lines))
	copy(out, lines)
	for _, s := range shares {
		line := out[s.index]
		line.GrossMinor = s.floor
		if line.Quantity > 0 {
			// Keep unit price consistent with the allocated gross where the
			// allocation divides evenly.
			if s.floor%int64(line.Quantity) == 0 {
				line.UnitPriceMinor = s.floor / int64(line.Quantity)
			}
		}
		gross, err := New(s.floor, currency)
		if err != nil {
			return nil, err
		}
		_, vat, err := ExtractVAT(gross, line.TaxRateBp)
		if err != nil {
			return nil, err
		}
		line.VATMinor = vat.AmountMinor()
		out[s.index] = line
	}
	return out, nil
}
