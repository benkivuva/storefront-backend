package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

var (
	ErrRefundNotAllowed       = errors.New("service: order is not refundable")
	ErrIdempotencyKeyRequired = errors.New("service: Idempotency-Key is required")
)

type RefundObserver interface {
	Refund(provider, outcome string)
}

type RefundService struct {
	orders    domain.OrderRepository
	payments  domain.PaymentRepository
	refunds   domain.RefundRepository
	providers domain.PaymentProviderResolver
	ids       domain.IDGenerator
	clock     domain.Clock
	maxAge    time.Duration
	observer  RefundObserver
}

func NewRefundService(
	orders domain.OrderRepository,
	payments domain.PaymentRepository,
	refunds domain.RefundRepository,
	providers domain.PaymentProviderResolver,
	ids domain.IDGenerator,
	clock domain.Clock,
) *RefundService {
	return &RefundService{
		orders: orders, payments: payments, refunds: refunds,
		providers: providers, ids: ids, clock: clock,
	}
}

func (s *RefundService) SetMaxAge(d time.Duration)    { s.maxAge = d }
func (s *RefundService) SetObserver(o RefundObserver) { s.observer = o }

// Request issues a full or partial refund. The payment row is locked while the
// balance is reserved, so concurrent requests can never over-refund. The
// provider call happens after the reservation commits and is never made for a
// request that lost the balance race.
func (s *RefundService) Request(ctx context.Context, adminID, orderID domain.ID, amountMinor int64, reason, idempotencyKey string) (*domain.Refund, bool, error) {
	if idempotencyKey == "" {
		return nil, false, ErrIdempotencyKeyRequired
	}
	if amountMinor <= 0 {
		return nil, false, fmt.Errorf("%w: refund amount must be positive", domain.ErrNegativeAmount)
	}

	order, err := s.orders.GetByID(ctx, orderID)
	if err != nil {
		return nil, false, err
	}

	payment, err := s.payments.GetLatestSucceededByOrderID(ctx, orderID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, false, fmt.Errorf("%w: no captured payment", ErrRefundNotAllowed)
		}
		return nil, false, err
	}

	// Check idempotency before status validation: a replay of a completed full
	// refund must return the original row even though the order is now
	// REFUNDED.
	if existing, gerr := s.refunds.GetByIdempotencyKey(ctx, payment.ID(), idempotencyKey); gerr == nil {
		return existing, false, nil
	} else if !errors.Is(gerr, domain.ErrNotFound) {
		return nil, false, gerr
	}

	switch order.Status() {
	case domain.StatusPaid, domain.StatusFulfilling, domain.StatusShipped, domain.StatusDelivered:
	default:
		return nil, false, fmt.Errorf("%w: current status %s", ErrRefundNotAllowed, order.Status())
	}
	if payment.Status() == domain.PaymentRefunded {
		return nil, false, fmt.Errorf("%w: payment is already refunded", ErrRefundNotAllowed)
	}

	now := s.clock.Now()
	if s.maxAge > 0 && now.Sub(payment.CreatedAt()) > s.maxAge {
		return nil, false, fmt.Errorf("%w: refund window has elapsed", ErrRefundNotAllowed)
	}

	refund, err := domain.NewRefund(s.ids.NewID(), payment.ID(), order.ID(), amountMinor,
		payment.Currency(), reason, adminID, idempotencyKey, now)
	if err != nil {
		return nil, false, err
	}

	captured, reserved, err := s.refunds.Reserve(ctx, refund)
	if err != nil {
		if errors.Is(err, domain.ErrConflict) {
			// A concurrent request with the same idempotency key won.
			if existing, gerr := s.refunds.GetByIdempotencyKey(ctx, payment.ID(), idempotencyKey); gerr == nil {
				return existing, false, nil
			}
		}
		return nil, false, err
	}

	provider, err := s.providers.ForName(payment.Provider())
	if err != nil {
		s.fail(ctx, refund, "provider is not configured: "+err.Error())
		s.observe(payment.Provider(), "rejected")
		return refund, false, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}

	result, err := provider.Refund(ctx, domain.RefundRequest{
		PaymentID:     payment.ID(),
		AmountMinor:   amountMinor,
		Currency:      payment.Currency(),
		ProviderRef:   payment.ProviderRef(),
		ProviderTxnID: payment.ProviderTxnID(),
		Reason:        reason,
	})
	if err != nil {
		s.fail(ctx, refund, err.Error())
		s.observe(payment.Provider(), "failed")
		switch {
		case errors.Is(err, domain.ErrProviderRefundUnsupported):
			return refund, false, fmt.Errorf("%w: %v", domain.ErrProviderRefundUnsupported, err)
		case domain.IsRetryable(err):
			return refund, false, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
		default:
			var pe *domain.ProviderError
			if !errors.As(err, &pe) {
				// Unknown provider errors are treated as retryable so a
				// network blip does not look like a terminal rejection.
				return refund, false, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
			}
			return refund, false, fmt.Errorf("%w: %v", ErrProviderRejected, err)
		}
	}

	if err := refund.MarkSucceeded(result.ProviderRef, s.clock.Now()); err != nil {
		s.fail(ctx, refund, "invalid refund state: "+err.Error())
		return refund, false, err
	}

	full := reserved >= captured
	completion := domain.RefundCompletion{Refund: refund}
	if full {
		if err := payment.MarkRefunded(s.clock.Now()); err != nil {
			s.fail(ctx, refund, "payment cannot be refunded: "+err.Error())
			return refund, false, err
		}
		completion.Payment = payment
		completion.OrderID = order.ID()
		before := len(order.History())
		if order.Status() == domain.StatusRefundPending {
			if err := order.Transition(domain.StatusRefunded, "refund", reason, s.clock.Now()); err != nil {
				s.fail(ctx, refund, "order refund transition failed: "+err.Error())
				return refund, false, err
			}
		} else {
			if err := order.Transition(domain.StatusRefundPending, "refund", reason, s.clock.Now()); err != nil {
				s.fail(ctx, refund, "order refund transition failed: "+err.Error())
				return refund, false, err
			}
			if err := order.Transition(domain.StatusRefunded, "refund", reason, s.clock.Now()); err != nil {
				s.fail(ctx, refund, "order refund transition failed: "+err.Error())
				return refund, false, err
			}
		}
		completion.OrderStatus = order.Status()
		completion.History = order.History()[before:]
	}

	payload, _ := json.Marshal(map[string]any{
		"refund_id":    refund.ID().String(),
		"order_id":     refund.OrderID().String(),
		"payment_id":   refund.PaymentID().String(),
		"amount_minor": refund.AmountMinor(),
		"currency":     refund.Currency(),
		"full":         full,
	})
	completion.Outbox = &domain.OutboxEvent{
		ID: s.ids.NewID(), AggregateType: "refund", AggregateID: refund.ID(),
		EventType: "RefundIssued", Payload: payload, CreatedAt: s.clock.Now(),
	}

	if err := s.refunds.Complete(ctx, completion); err != nil {
		return refund, false, err
	}
	s.observe(payment.Provider(), "success")
	return refund, true, nil
}

func (s *RefundService) ListByOrder(ctx context.Context, orderID domain.ID) ([]*domain.Refund, error) {
	return s.refunds.ListByOrder(ctx, orderID)
}

func (s *RefundService) ListByOrderForUser(ctx context.Context, userID, orderID domain.ID) ([]*domain.Refund, error) {
	order, err := s.orders.GetByID(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if order.UserID() != userID {
		return nil, domain.ErrNotFound
	}
	return s.refunds.ListByOrder(ctx, orderID)
}

func (s *RefundService) fail(ctx context.Context, refund *domain.Refund, reason string) {
	now := s.clock.Now()
	_ = refund.MarkFailed(reason, now)
	payload, _ := json.Marshal(map[string]any{
		"refund_id":  refund.ID().String(),
		"order_id":   refund.OrderID().String(),
		"payment_id": refund.PaymentID().String(),
		"reason":     reason,
	})
	outbox := &domain.OutboxEvent{
		ID: s.ids.NewID(), AggregateType: "refund", AggregateID: refund.ID(),
		EventType: "RefundFailed", Payload: payload, CreatedAt: now,
	}
	if err := s.refunds.Fail(ctx, refund, outbox); err != nil {
		// The refund row remains PENDING until the next reconciliation. It
		// still counts against the balance, so it cannot cause an over-refund.
		return
	}
}

func (s *RefundService) observe(provider, outcome string) {
	if s.observer != nil {
		s.observer.Refund(provider, outcome)
	}
}
