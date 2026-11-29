package domain

import (
	"errors"
	"time"
)

var (
	ErrPaymentNotFound      = errors.New("domain: payment not found")
	ErrInvalidPaymentStatus = errors.New("domain: invalid payment status transition")
	ErrPaymentAlreadyOpen   = errors.New("domain: an open payment already exists for this order")
	ErrAmountMismatch       = errors.New("domain: payment amount does not match order total")

	ErrRefundExceedsPayment      = errors.New("domain: refund exceeds the captured amount")
	ErrRefundNotAllowed          = errors.New("domain: order is not refundable")
	ErrRefundNotFound            = errors.New("domain: refund not found")
	ErrProviderRefundUnsupported = errors.New("domain: payment provider does not support refunds")
	ErrInvalidWebhookSignature   = errors.New("domain: invalid webhook signature")
	ErrWebhookIPNotAllowed       = errors.New("domain: webhook source IP is not allowed")
)

// ProviderError classifies an adapter failure. Callers use Retryable to decide
// whether to leave a payment INITIATED (so a later reconciliation can recover
// it) or to mark it FAILED. Unknown errors are treated as retryable by the
// payment service because a timeout may hide a successful charge.
type ProviderError struct {
	Provider  string
	Op        string
	Retryable bool
	Err       error
}

func NewProviderError(provider, op string, retryable bool, err error) *ProviderError {
	return &ProviderError{Provider: provider, Op: op, Retryable: retryable, Err: err}
}

func (e *ProviderError) Error() string {
	if e == nil {
		return "payment provider error"
	}
	if e.Err == nil {
		return e.Provider + ": " + e.Op
	}
	return e.Provider + ": " + e.Op + ": " + e.Err.Error()
}

func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// IsRetryable reports whether err is a provider failure that may succeed if
// retried. Non-ProviderError values return false so callers must make an
// explicit conservative choice.
func IsRetryable(err error) bool {
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Retryable
	}
	return false
}

type PaymentStatus string

const (
	PaymentInitiated PaymentStatus = "INITIATED"
	PaymentPending   PaymentStatus = "PENDING"
	PaymentSucceeded PaymentStatus = "SUCCEEDED"
	PaymentFailed    PaymentStatus = "FAILED"
	PaymentExpired   PaymentStatus = "EXPIRED"
	PaymentOrphaned  PaymentStatus = "ORPHANED"
	PaymentRefunded  PaymentStatus = "REFUNDED"
)

func (s PaymentStatus) IsValid() bool {
	switch s {
	case PaymentInitiated, PaymentPending, PaymentSucceeded, PaymentFailed,
		PaymentExpired, PaymentOrphaned, PaymentRefunded:
		return true
	}
	return false
}

type PaymentMethod string

const (
	MethodCard        PaymentMethod = "card"
	MethodAirtelMoney PaymentMethod = "airtel_money"
	MethodMpesa       PaymentMethod = "mpesa"
)

func (m PaymentMethod) IsValid() bool {
	switch m {
	case MethodCard, MethodAirtelMoney, MethodMpesa:
		return true
	}
	return false
}

type Payment struct {
	id            ID
	orderID       ID
	provider      string
	method        PaymentMethod
	status        PaymentStatus
	amountMinor   int64
	currency      string
	providerRef   string
	providerTxnID string
	failureReason string
	createdAt     time.Time
	updatedAt     time.Time
}

func NewPayment(id, orderID ID, provider string, method PaymentMethod, amountMinor int64, currency string, at time.Time) (*Payment, error) {
	if id.IsZero() || orderID.IsZero() {
		return nil, ErrZeroUserID
	}
	if amountMinor < 0 {
		return nil, ErrAmountMismatch
	}
	return &Payment{
		id:          id,
		orderID:     orderID,
		provider:    provider,
		method:      method,
		status:      PaymentInitiated,
		amountMinor: amountMinor,
		currency:    currency,
		createdAt:   at,
		updatedAt:   at,
	}, nil
}

func (p *Payment) MarkPending(providerRef string, at time.Time) error {
	if p.status != PaymentInitiated {
		return ErrInvalidPaymentStatus
	}
	p.status = PaymentPending
	p.providerRef = providerRef
	p.updatedAt = at
	return nil
}

func (p *Payment) MarkSucceeded(providerTxnID string, at time.Time) error {
	if p.status != PaymentPending && p.status != PaymentInitiated {
		return ErrInvalidPaymentStatus
	}
	p.status = PaymentSucceeded
	p.providerTxnID = providerTxnID
	p.updatedAt = at
	return nil
}

func (p *Payment) MarkFailed(reason string, at time.Time) error {
	p.status = PaymentFailed
	p.failureReason = reason
	p.updatedAt = at
	return nil
}

func (p *Payment) MarkExpired(at time.Time) error {
	if p.status != PaymentInitiated && p.status != PaymentPending {
		return ErrInvalidPaymentStatus
	}
	p.status = PaymentExpired
	p.updatedAt = at
	return nil
}

func (p *Payment) MarkOrphaned(reason string, at time.Time) error {
	p.status = PaymentOrphaned
	p.failureReason = reason
	p.updatedAt = at
	return nil
}

// MarkRefunded moves a captured payment to REFUNDED. It is idempotent so a
// concurrent full-refund completion cannot fail on an already-refunded row.
func (p *Payment) MarkRefunded(at time.Time) error {
	if p.status == PaymentRefunded {
		return nil
	}
	if p.status != PaymentSucceeded {
		return ErrInvalidPaymentStatus
	}
	p.status = PaymentRefunded
	p.updatedAt = at
	return nil
}

// Getters
func (p *Payment) ID() ID                { return p.id }
func (p *Payment) OrderID() ID           { return p.orderID }
func (p *Payment) Provider() string      { return p.provider }
func (p *Payment) Method() PaymentMethod { return p.method }
func (p *Payment) Status() PaymentStatus { return p.status }
func (p *Payment) AmountMinor() int64    { return p.amountMinor }
func (p *Payment) Currency() string      { return p.currency }
func (p *Payment) ProviderRef() string   { return p.providerRef }
func (p *Payment) ProviderTxnID() string { return p.providerTxnID }
func (p *Payment) FailureReason() string { return p.failureReason }
func (p *Payment) CreatedAt() time.Time  { return p.createdAt }
func (p *Payment) UpdatedAt() time.Time  { return p.updatedAt }

type PaymentRecord struct {
	ID            ID
	OrderID       ID
	Provider      string
	Method        PaymentMethod
	Status        PaymentStatus
	AmountMinor   int64
	Currency      string
	ProviderRef   string
	ProviderTxnID string
	FailureReason string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func RehydratePayment(r PaymentRecord) *Payment {
	return &Payment{
		id:            r.ID,
		orderID:       r.OrderID,
		provider:      r.Provider,
		method:        r.Method,
		status:        r.Status,
		amountMinor:   r.AmountMinor,
		currency:      r.Currency,
		providerRef:   r.ProviderRef,
		providerTxnID: r.ProviderTxnID,
		failureReason: r.FailureReason,
		createdAt:     r.CreatedAt,
		updatedAt:     r.UpdatedAt,
	}
}
