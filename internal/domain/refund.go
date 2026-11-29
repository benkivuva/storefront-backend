package domain

import (
	"errors"
	"time"
)

var ErrInvalidRefundStatus = errors.New("domain: invalid refund status transition")

type RefundStatus string

const (
	RefundRequested RefundStatus = "REQUESTED"
	RefundPending   RefundStatus = "PENDING"
	RefundSucceeded RefundStatus = "SUCCEEDED"
	RefundFailed    RefundStatus = "FAILED"
)

func (s RefundStatus) IsValid() bool {
	switch s {
	case RefundRequested, RefundPending, RefundSucceeded, RefundFailed:
		return true
	}
	return false
}

// Active reports whether the refund still consumes the payment's refundable
// balance. FAILED refunds release their reservation.
func (s RefundStatus) Active() bool {
	return s == RefundRequested || s == RefundPending || s == RefundSucceeded
}

type Refund struct {
	id             ID
	paymentID      ID
	orderID        ID
	amountMinor    int64
	currency       string
	status         RefundStatus
	providerRef    string
	reason         string
	requestedBy    ID
	idempotencyKey string
	failureReason  string
	createdAt      time.Time
	updatedAt      time.Time
}

func NewRefund(
	id, paymentID, orderID ID,
	amountMinor int64,
	currency string,
	reason string,
	requestedBy ID,
	idempotencyKey string,
	at time.Time,
) (*Refund, error) {
	if id.IsZero() || paymentID.IsZero() || orderID.IsZero() {
		return nil, ErrInvalidID
	}
	if amountMinor <= 0 {
		return nil, ErrNegativeAmount
	}
	if currency == "" {
		return nil, ErrInvalidCurrency
	}
	return &Refund{
		id:             id,
		paymentID:      paymentID,
		orderID:        orderID,
		amountMinor:    amountMinor,
		currency:       currency,
		status:         RefundPending,
		reason:         reason,
		requestedBy:    requestedBy,
		idempotencyKey: idempotencyKey,
		createdAt:      at,
		updatedAt:      at,
	}, nil
}

func (r *Refund) MarkSucceeded(providerRef string, at time.Time) error {
	if r.status == RefundSucceeded {
		return nil
	}
	if r.status != RefundRequested && r.status != RefundPending {
		return ErrInvalidRefundStatus
	}
	r.status = RefundSucceeded
	r.providerRef = providerRef
	r.updatedAt = at
	return nil
}

func (r *Refund) MarkFailed(reason string, at time.Time) error {
	if r.status == RefundSucceeded {
		return ErrInvalidRefundStatus
	}
	r.status = RefundFailed
	r.failureReason = reason
	r.updatedAt = at
	return nil
}

func (r *Refund) ID() ID                 { return r.id }
func (r *Refund) PaymentID() ID          { return r.paymentID }
func (r *Refund) OrderID() ID            { return r.orderID }
func (r *Refund) AmountMinor() int64     { return r.amountMinor }
func (r *Refund) Currency() string       { return r.currency }
func (r *Refund) Status() RefundStatus   { return r.status }
func (r *Refund) ProviderRef() string    { return r.providerRef }
func (r *Refund) Reason() string         { return r.reason }
func (r *Refund) RequestedBy() ID        { return r.requestedBy }
func (r *Refund) IdempotencyKey() string { return r.idempotencyKey }
func (r *Refund) FailureReason() string  { return r.failureReason }
func (r *Refund) CreatedAt() time.Time   { return r.createdAt }
func (r *Refund) UpdatedAt() time.Time   { return r.updatedAt }

type RefundRecord struct {
	ID             ID
	PaymentID      ID
	OrderID        ID
	AmountMinor    int64
	Currency       string
	Status         RefundStatus
	ProviderRef    string
	Reason         string
	RequestedBy    ID
	IdempotencyKey string
	FailureReason  string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func RehydrateRefund(r RefundRecord) *Refund {
	return &Refund{
		id:             r.ID,
		paymentID:      r.PaymentID,
		orderID:        r.OrderID,
		amountMinor:    r.AmountMinor,
		currency:       r.Currency,
		status:         r.Status,
		providerRef:    r.ProviderRef,
		reason:         r.Reason,
		requestedBy:    r.RequestedBy,
		idempotencyKey: r.IdempotencyKey,
		failureReason:  r.FailureReason,
		createdAt:      r.CreatedAt,
		updatedAt:      r.UpdatedAt,
	}
}
