package dto

import (
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type CreateRefundRequest struct {
	AmountMinor int64  `json:"amount_minor"`
	Reason      string `json:"reason"`
}

type RefundResponse struct {
	RefundID      string    `json:"refund_id"`
	PaymentID     string    `json:"payment_id"`
	OrderID       string    `json:"order_id"`
	AmountMinor   int64     `json:"amount_minor"`
	Currency      string    `json:"currency"`
	Status        string    `json:"status"`
	ProviderRef   string    `json:"provider_reference,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	FailureReason string    `json:"failure_reason,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func FromRefund(r *domain.Refund) RefundResponse {
	return RefundResponse{
		RefundID:      r.ID().String(),
		PaymentID:     r.PaymentID().String(),
		OrderID:       r.OrderID().String(),
		AmountMinor:   r.AmountMinor(),
		Currency:      r.Currency(),
		Status:        string(r.Status()),
		ProviderRef:   r.ProviderRef(),
		Reason:        r.Reason(),
		FailureReason: r.FailureReason(),
		CreatedAt:     r.CreatedAt(),
		UpdatedAt:     r.UpdatedAt(),
	}
}

func FromRefunds(refunds []*domain.Refund) []RefundResponse {
	out := make([]RefundResponse, len(refunds))
	for i, r := range refunds {
		out[i] = FromRefund(r)
	}
	return out
}

type ReconciliationRunResponse struct {
	ID           string    `json:"id"`
	Provider     string    `json:"provider"`
	WindowStart  time.Time `json:"window_start"`
	WindowEnd    time.Time `json:"window_end"`
	MatchedCount int       `json:"matched_count"`
	MissingCount int       `json:"missing_count"`
	DriftMinor   int64     `json:"drift_minor"`
	Details      string    `json:"details,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

func FromReconciliationRun(r *domain.ReconciliationRun) ReconciliationRunResponse {
	return ReconciliationRunResponse{
		ID:           r.ID.String(),
		Provider:     r.Provider,
		WindowStart:  r.WindowStart,
		WindowEnd:    r.WindowEnd,
		MatchedCount: r.MatchedCount,
		MissingCount: r.MissingCount,
		DriftMinor:   r.DriftMinor,
		Details:      string(r.Details),
		CreatedAt:    r.CreatedAt,
	}
}
