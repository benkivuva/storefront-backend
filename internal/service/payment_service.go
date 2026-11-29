package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

var (
	ErrOrderNotPayable          = errors.New("service: order is not awaiting payment")
	ErrOrderExpired             = errors.New("service: order payment window has expired")
	ErrInvalidWebhook           = errors.New("service: invalid webhook payload")
	ErrInvalidPaymentMethod     = errors.New("service: unsupported payment method")
	ErrPaymentMethodUnavailable = errors.New("service: payment method is not available")
	ErrProviderUnavailable      = errors.New("service: payment provider is unavailable")
	ErrProviderRejected         = errors.New("service: payment provider rejected the request")
)

// PaymentObserver is implemented by the metrics adapter. Keeping it as an
// interface avoids a service -> adapter dependency.
type PaymentObserver interface {
	PaymentInitiated(provider string, method domain.PaymentMethod, outcome string)
	PaymentWebhook(provider, outcome string, duration time.Duration)
	PaymentSignatureFailure(provider string)
	PaymentReconciled(provider, outcome string)
	PaymentReconciliation(snap ReconciliationSnapshot)
}

// ReconciliationSnapshot is emitted once per provider after each sweep so the
// metrics adapter can expose lag, stuck payments, and settlement drift without
// the service importing Prometheus.
type ReconciliationSnapshot struct {
	Provider   string
	Scanned    int
	Paid       int
	Orphaned   int
	Pending    int
	DriftMinor int64
	Lag        time.Duration
	At         time.Time
}

type PaymentService struct {
	orders      domain.OrderRepository
	payments    domain.PaymentRepository
	webhookRepo domain.WebhookRepository
	providers   domain.PaymentProviderResolver
	users       domain.UserRepository
	ids         domain.IDGenerator
	clock       domain.Clock

	reconcileAfter time.Duration
	reconcileBatch int
	observer       PaymentObserver
}

func NewPaymentService(
	orders domain.OrderRepository,
	payments domain.PaymentRepository,
	providers domain.PaymentProviderResolver,
	ids domain.IDGenerator,
	clock domain.Clock,
) *PaymentService {
	return &PaymentService{
		orders:         orders,
		payments:       payments,
		providers:      providers,
		ids:            ids,
		clock:          clock,
		reconcileAfter: 10 * time.Minute,
		reconcileBatch: 100,
	}
}

func (s *PaymentService) SetWebhookRepo(repo domain.WebhookRepository) { s.webhookRepo = repo }
func (s *PaymentService) SetUserRepo(repo domain.UserRepository)       { s.users = repo }
func (s *PaymentService) SetObserver(o PaymentObserver)                { s.observer = o }

func (s *PaymentService) SetReconcileConfig(after time.Duration, batch int) {
	if after > 0 {
		s.reconcileAfter = after
	}
	if batch > 0 {
		s.reconcileBatch = batch
	}
}

func (s *PaymentService) InitiatePayment(ctx context.Context, userID, orderID domain.ID, method domain.PaymentMethod, customerPhone string) (domain.InitiateResult, error) {
	order, err := s.orders.GetByID(ctx, orderID)
	if err != nil {
		return domain.InitiateResult{}, fmt.Errorf("fetch order: %w", err)
	}
	if order.UserID() != userID {
		return domain.InitiateResult{}, fmt.Errorf("%w: order does not belong to user", domain.ErrNotFound)
	}
	if !method.IsValid() {
		return domain.InitiateResult{}, fmt.Errorf("%w: %q", ErrInvalidPaymentMethod, method)
	}

	provider, err := s.providers.ForMethod(method)
	if err != nil {
		return domain.InitiateResult{}, fmt.Errorf("%w: %v", ErrPaymentMethodUnavailable, err)
	}

	if order.Status() != domain.StatusPendingPayment {
		return domain.InitiateResult{}, fmt.Errorf("%w: current status %s", ErrOrderNotPayable, order.Status())
	}

	now := s.clock.Now()
	if now.After(order.PaymentExpiresAt()) {
		return domain.InitiateResult{}, ErrOrderExpired
	}

	email := ""
	if s.users != nil {
		if u, uerr := s.users.FindByID(ctx, userID); uerr == nil {
			email = u.Email()
		}
	}

	paymentID := s.ids.NewID()
	payment, err := domain.NewPayment(paymentID, order.ID(), provider.Name(), method, order.TotalMinor(), string(order.DeliveryFee().Currency()), now)
	if err != nil {
		return domain.InitiateResult{}, fmt.Errorf("create payment: %w", err)
	}
	if err := s.payments.Create(ctx, payment); err != nil {
		return domain.InitiateResult{}, fmt.Errorf("save payment: %w", err)
	}

	req := domain.InitiateRequest{
		PaymentID:     payment.ID(),
		OrderID:       order.ID(),
		AmountMinor:   order.TotalMinor(),
		Currency:      string(order.DeliveryFee().Currency()),
		Method:        method,
		CustomerPhone: customerPhone,
		Email:         email,
		Reference:     payment.ID().String(),
	}

	result, err := provider.Initiate(ctx, req)
	if err != nil {
		terminal := false
		var pe *domain.ProviderError
		if errors.As(err, &pe) {
			terminal = !pe.Retryable
		}
		if terminal {
			_ = payment.MarkFailed(err.Error(), s.clock.Now())
			_ = s.payments.UpdateStatus(ctx, payment)
			s.observeInitiated(provider.Name(), method, "rejected")
			return domain.InitiateResult{}, fmt.Errorf("%w: %v", ErrProviderRejected, err)
		}
		// A 429/5xx/timeout may hide a successful charge. Leave the payment
		// INITIATED so the reconciler can recover it instead of marking it
		// FAILED and losing money.
		s.observeInitiated(provider.Name(), method, "retryable")
		return domain.InitiateResult{}, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}

	if err := payment.MarkPending(result.ProviderRef, s.clock.Now()); err != nil {
		return domain.InitiateResult{}, fmt.Errorf("transition to pending: %w", err)
	}
	if err := s.payments.UpdateStatus(ctx, payment); err != nil {
		return domain.InitiateResult{}, fmt.Errorf("save pending payment: %w", err)
	}

	result.PaymentID = payment.ID()
	result.Provider = provider.Name()
	s.observeInitiated(provider.Name(), method, "success")
	return result, nil
}

func (s *PaymentService) ProcessWebhook(ctx context.Context, providerName string, rawBody []byte, headers map[string]string) error {
	provider, err := s.providers.ForWebhook(providerName)
	if err != nil {
		return fmt.Errorf("%w: unknown provider %q", domain.ErrNotFound, providerName)
	}
	started := time.Now()
	now := s.clock.Now()

	evt, err := provider.VerifyWebhook(ctx, rawBody, headers)
	if err != nil {
		s.observeWebhook(provider.Name(), "invalid", time.Since(started))
		if errors.Is(err, domain.ErrInvalidWebhookSignature) {
			s.observeSignatureFailure(provider.Name())
		}
		s.recordInvalidWebhook(ctx, provider.Name(), rawBody, now)
		switch {
		case errors.Is(err, domain.ErrWebhookIPNotAllowed):
			return domain.ErrWebhookIPNotAllowed
		case errors.Is(err, domain.ErrInvalidWebhookSignature):
			return fmt.Errorf("%w: %v", ErrInvalidWebhook, err)
		case domain.IsRetryable(err):
			return fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
		default:
			return fmt.Errorf("%w: %v", ErrInvalidWebhook, err)
		}
	}

	if !evt.SignatureValid {
		s.observeSignatureFailure(provider.Name())
		s.observeWebhook(provider.Name(), "invalid", time.Since(started))
		rec := domain.WebhookRecord{
			ID: s.ids.NewID(), Provider: provider.Name(),
			ProviderEventID: webhookEventID(evt, s.ids.NewID()),
			SignatureValid:  false, RawBody: rawBody, ReceivedAt: now,
		}
		_ = s.webhookRepo.ProcessWebhookTx(ctx, rec, nil, nil, nil)
		return fmt.Errorf("%w: invalid signature", ErrInvalidWebhook)
	}

	processed, err := s.webhookRepo.IsProcessed(ctx, provider.Name(), evt.ProviderEventID)
	if err != nil {
		return fmt.Errorf("check idempotency: %w", err)
	}
	if processed {
		s.observeWebhook(provider.Name(), "duplicate", time.Since(started))
		return nil
	}

	rec := domain.WebhookRecord{
		ID: s.ids.NewID(), Provider: provider.Name(),
		ProviderEventID: webhookEventID(evt, s.ids.NewID()),
		SignatureValid:  true, RawBody: rawBody, ReceivedAt: now,
	}

	if evt.Ignored {
		if err := s.webhookRepo.ProcessWebhookTx(ctx, rec, nil, nil, nil); err != nil && !errors.Is(err, domain.ErrConflict) {
			return fmt.Errorf("record ignored webhook: %w", err)
		}
		s.observeWebhook(provider.Name(), "ignored", time.Since(started))
		return nil
	}

	payment, err := s.payments.GetByProviderRef(ctx, provider.Name(), evt.ProviderRef)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("fetch payment: %w", err)
		}
		id, parseErr := domain.ParseID(evt.ProviderRef)
		if parseErr != nil {
			// Record the unmatched event with a unique ID so provider retries
			// keep returning 404 instead of being deduplicated as processed.
			rec.ProviderEventID = "unmatched-" + s.ids.NewID().String()
			_ = s.webhookRepo.ProcessWebhookTx(ctx, rec, nil, nil, nil)
			s.observeWebhook(provider.Name(), "unmatched", time.Since(started))
			return fmt.Errorf("%w: payment not found for reference %s", domain.ErrNotFound, evt.ProviderRef)
		}
		payment, err = s.payments.GetByID(ctx, id)
		if err != nil {
			rec.ProviderEventID = "unmatched-" + s.ids.NewID().String()
			_ = s.webhookRepo.ProcessWebhookTx(ctx, rec, nil, nil, nil)
			s.observeWebhook(provider.Name(), "unmatched", time.Since(started))
			return fmt.Errorf("fetch payment by id: %w", err)
		}
	}

	res, applyErr := s.applyEvent(ctx, payment, evt, now)
	if err := s.webhookRepo.ProcessWebhookTx(ctx, rec, res.payment, res.order, res.outbox); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			s.observeWebhook(provider.Name(), "duplicate", time.Since(started))
			return nil
		}
		return fmt.Errorf("persist webhook: %w", err)
	}
	if applyErr != nil {
		s.observeWebhook(provider.Name(), "rejected", time.Since(started))
		return applyErr
	}
	s.observeWebhook(provider.Name(), "processed", time.Since(started))
	return nil
}

func (s *PaymentService) recordInvalidWebhook(ctx context.Context, provider string, rawBody []byte, now time.Time) {
	rec := domain.WebhookRecord{
		ID: s.ids.NewID(), Provider: provider,
		ProviderEventID: "invalid-" + s.ids.NewID().String(),
		SignatureValid:  false, RawBody: rawBody, ReceivedAt: now,
	}
	_ = s.webhookRepo.ProcessWebhookTx(ctx, rec, nil, nil, nil)
}

func webhookEventID(evt domain.WebhookEvent, fallback domain.ID) string {
	if evt.ProviderEventID != "" {
		return evt.ProviderEventID
	}
	return "event-" + fallback.String()
}

type appliedEvent struct {
	payment *domain.Payment
	order   *domain.Order
	outbox  *domain.OutboxEvent
}

// applyEvent is the single payment state machine used by webhooks, the expiry
// reaper, and the reconciler. Keeping one implementation prevents the three
// paths from drifting.
func (s *PaymentService) applyEvent(ctx context.Context, payment *domain.Payment, evt domain.WebhookEvent, now time.Time) (appliedEvent, error) {
	if !evt.Status.IsValid() {
		return appliedEvent{}, fmt.Errorf("%w: unknown payment status %q", ErrInvalidWebhook, evt.Status)
	}

	if payment.Status() == domain.PaymentSucceeded || payment.Status() == domain.PaymentRefunded {
		// A duplicate success or a late failure must never flip a captured
		// payment. The webhook is still recorded for audit.
		return appliedEvent{payment: payment}, nil
	}

	if payment.AmountMinor() != evt.AmountMinor || payment.Currency() != evt.Currency {
		_ = payment.MarkFailed("amount/currency mismatch from provider", now)
		return appliedEvent{payment: payment}, fmt.Errorf("%w: expected %d %s, got %d %s",
			domain.ErrAmountMismatch,
			payment.AmountMinor(), payment.Currency(), evt.AmountMinor, evt.Currency)
	}

	order, err := s.orders.GetByID(ctx, payment.OrderID())
	if err != nil {
		return appliedEvent{}, fmt.Errorf("fetch order for payment: %w", err)
	}

	switch evt.Status {
	case domain.PaymentSucceeded:
		if order.Status() == domain.StatusCancelled ||
			order.Status() == domain.StatusRefundPending ||
			order.Status() == domain.StatusRefunded ||
			now.After(order.PaymentExpiresAt()) {
			_ = payment.MarkOrphaned("payment confirmed after the order closed", now)
			return appliedEvent{payment: payment, outbox: s.paymentOrphanedEvent(payment, order, now)}, nil
		}

		if order.Status() == domain.StatusPendingPayment {
			_ = payment.MarkSucceeded(evt.ProviderTxnID, now)
			if err := order.Transition(domain.StatusPaid, "payment_provider", "provider confirmed", now); err != nil {
				return appliedEvent{}, fmt.Errorf("order transition: %w", err)
			}
			payload, _ := json.Marshal(map[string]any{
				"order_id":    order.ID().String(),
				"payment_id":  payment.ID().String(),
				"total_minor": order.TotalMinor(),
			})
			return appliedEvent{
				payment: payment,
				order:   order,
				outbox: &domain.OutboxEvent{
					ID: s.ids.NewID(), AggregateType: "order", AggregateID: order.ID(),
					EventType: "OrderPaid", Payload: payload, CreatedAt: now,
				},
			}, nil
		}

		// The order is already paid or further along. Record the capture but
		// do not emit a second OrderPaid.
		_ = payment.MarkSucceeded(evt.ProviderTxnID, now)
		return appliedEvent{payment: payment}, nil

	case domain.PaymentFailed:
		_ = payment.MarkFailed(evt.FailureReason, now)
		return appliedEvent{payment: payment}, nil

	case domain.PaymentPending:
		if payment.Status() == domain.PaymentInitiated && evt.ProviderRef != "" {
			_ = payment.MarkPending(evt.ProviderRef, now)
		}
		return appliedEvent{payment: payment}, nil

	case domain.PaymentExpired:
		_ = payment.MarkExpired(now)
		return appliedEvent{payment: payment}, nil

	case domain.PaymentRefunded:
		_ = payment.MarkRefunded(now)
		return appliedEvent{payment: payment}, nil

	default:
		return appliedEvent{}, fmt.Errorf("%w: unsupported payment status %q", ErrInvalidWebhook, evt.Status)
	}
}

func (s *PaymentService) paymentOrphanedEvent(payment *domain.Payment, order *domain.Order, now time.Time) *domain.OutboxEvent {
	payload, _ := json.Marshal(map[string]any{
		"payment_id": payment.ID().String(),
		"order_id":   order.ID().String(),
		"amount":     payment.AmountMinor(),
	})
	return &domain.OutboxEvent{
		ID: s.ids.NewID(), AggregateType: "payment", AggregateID: payment.ID(),
		EventType: "PaymentOrphaned", Payload: payload, CreatedAt: now,
	}
}

// GetPaymentStatus returns the latest payment for an order owned by userID.
func (s *PaymentService) GetPaymentStatus(ctx context.Context, userID, orderID domain.ID) (*domain.Payment, error) {
	order, err := s.orders.GetByID(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if order.UserID() != userID {
		return nil, fmt.Errorf("%w: order does not belong to user", domain.ErrNotFound)
	}
	return s.payments.GetLatestByOrderID(ctx, orderID)
}

// ListOrphanedPayments returns payments that arrived after their order was
// cancelled or expired and need manual reconciliation.
func (s *PaymentService) ListOrphanedPayments(ctx context.Context, limit int) ([]*domain.Payment, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	return s.payments.ListByStatus(ctx, domain.PaymentOrphaned, limit)
}

// ReconcileStats summarises one reconciler sweep. DriftMinor is the value of
// captures that the provider confirmed but that did not become order
// payments (orphans); it is the number finance reconciles against settlement.
type ReconcileStats struct {
	Scanned    int
	Paid       int
	Orphaned   int
	Pending    int
	DriftMinor int64
}

// ReconcilePayments queries every open payment past the threshold, regardless
// of the order's status, and routes the provider result through applyEvent.
// The state machine decides whether to mark the payment PAID, ORPHANED, or
// leave it pending. There is deliberately no order-status filter here.
func (s *PaymentService) ReconcilePayments(ctx context.Context) (ReconcileStats, error) {
	var stats ReconcileStats
	perProvider := make(map[string]*ReconcileStats)
	before := s.clock.Now().Add(-s.reconcileAfter)
	payments, err := s.payments.ListStaleOpen(ctx, before, s.reconcileBatch)
	if err != nil {
		return stats, fmt.Errorf("list stale payments: %w", err)
	}
	stats.Scanned = len(payments)
	for _, payment := range payments {
		ps := perProvider[payment.Provider()]
		if ps == nil {
			ps = &ReconcileStats{}
			perProvider[payment.Provider()] = ps
		}
		ps.Scanned++
		provider, perr := s.providers.ForName(payment.Provider())
		if perr != nil {
			slog.Warn("reconciler: provider unavailable", "provider", payment.Provider(), "payment_id", payment.ID().String(), "error", perr)
			continue
		}
		if payment.ProviderRef() == "" {
			continue
		}
		evt, serr := provider.Status(ctx, payment.ProviderRef())
		if serr != nil {
			// A provider 5xx or timeout is not evidence that the payment
			// failed. Leave it open for the next cycle.
			slog.Warn("reconciler: status check failed", "payment_id", payment.ID().String(), "error", serr)
			s.observeReconciled(payment.Provider(), "retryable")
			continue
		}
		if evt.ProviderRef == "" {
			evt.ProviderRef = payment.ProviderRef()
		}
		if evt.Currency == "" {
			evt.Currency = payment.Currency()
		}
		if evt.AmountMinor == 0 {
			evt.AmountMinor = payment.AmountMinor()
		}
		evt.SignatureValid = true

		now := s.clock.Now()
		res, applyErr := s.applyEvent(ctx, payment, evt, now)
		rec := domain.WebhookRecord{
			ID: s.ids.NewID(), Provider: provider.Name(),
			ProviderEventID: fmt.Sprintf("reconciler-%s-%s", payment.ID().String(), evt.Status),
			SignatureValid:  true, RawBody: []byte(`{"source":"reconciler"}`), ReceivedAt: now,
		}
		if err := s.webhookRepo.ProcessWebhookTx(ctx, rec, res.payment, res.order, res.outbox); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				continue
			}
			slog.Error("reconciler: persist failed", "payment_id", payment.ID().String(), "error", err)
			continue
		}
		if applyErr != nil {
			slog.Warn("reconciler: event rejected", "payment_id", payment.ID().String(), "error", applyErr)
			s.observeReconciled(payment.Provider(), "rejected")
			continue
		}
		if res.payment != nil {
			switch res.payment.Status() {
			case domain.PaymentSucceeded:
				stats.Paid++
				ps.Paid++
			case domain.PaymentOrphaned:
				stats.Orphaned++
				ps.Orphaned++
				stats.DriftMinor += res.payment.AmountMinor()
				ps.DriftMinor += res.payment.AmountMinor()
			default:
				stats.Pending++
				ps.Pending++
			}
		}
		s.observeReconciled(payment.Provider(), "processed")
	}
	if s.observer != nil {
		at := s.clock.Now()
		for name, ps := range perProvider {
			s.observer.PaymentReconciliation(ReconciliationSnapshot{
				Provider: name, Scanned: ps.Scanned, Paid: ps.Paid,
				Orphaned: ps.Orphaned, Pending: ps.Pending,
				DriftMinor: ps.DriftMinor, Lag: at.Sub(before), At: at,
			})
		}
	}
	return stats, nil
}

// ReapExpiredOrders cancels expired orders and releases their stock. A late
// provider success is quarantined as ORPHANED rather than resurrecting an
// order whose payment window has closed.
func (s *PaymentService) ReapExpiredOrders(ctx context.Context) (int, error) {
	now := s.clock.Now()
	orders, err := s.orders.ListExpiredPending(ctx, now, 100)
	if err != nil {
		return 0, fmt.Errorf("list expired orders: %w", err)
	}
	slog.Info("reaper: found expired orders", "count", len(orders))

	reaped := 0
	for _, order := range orders {
		orphaned := false
		payment, perr := s.payments.GetLatestByOrderID(ctx, order.ID())
		if perr == nil && (payment.Status() == domain.PaymentPending || payment.Status() == domain.PaymentInitiated) && payment.ProviderRef() != "" {
			if provider, rerr := s.providers.ForName(payment.Provider()); rerr == nil {
				if evt, serr := provider.Status(ctx, payment.ProviderRef()); serr == nil && evt.Status == domain.PaymentSucceeded {
					_ = payment.MarkOrphaned("payment confirmed after the order expired", now)
					if uerr := s.payments.UpdateStatus(ctx, payment); uerr != nil {
						slog.Error("reaper: persist orphan failed", "order_id", order.ID().String(), "error", uerr)
						continue
					}
					orphaned = true
				}
			}
		}

		if err := order.Transition(domain.StatusCancelled, "reaper", "payment expired", now); err != nil {
			slog.Error("reaper: order cancel transition failed", "order_id", order.ID().String(), "error", err)
			continue
		}
		if err := s.orders.Cancel(ctx, order); err != nil {
			slog.Error("reaper: order cancel failed", "order_id", order.ID().String(), "error", err)
			continue
		}

		if orphaned {
			payload, _ := json.Marshal(map[string]any{
				"payment_id": payment.ID().String(),
				"order_id":   order.ID().String(),
				"amount":     payment.AmountMinor(),
			})
			outbox := &domain.OutboxEvent{
				ID: s.ids.NewID(), AggregateType: "payment", AggregateID: payment.ID(),
				EventType: "PaymentOrphaned", Payload: payload, CreatedAt: now,
			}
			rec := domain.WebhookRecord{
				ID: s.ids.NewID(), Provider: payment.Provider(),
				ProviderEventID: "reaper-orphan-" + payment.ID().String(),
				SignatureValid:  true, RawBody: []byte(`{"source":"reaper"}`), ReceivedAt: now,
			}
			if err := s.webhookRepo.ProcessWebhookTx(ctx, rec, nil, nil, outbox); err != nil {
				slog.Error("reaper: persist orphan event failed", "payment_id", payment.ID().String(), "error", err)
			}
		}
		reaped++
	}
	return reaped, nil
}

func (s *PaymentService) observeInitiated(provider string, method domain.PaymentMethod, outcome string) {
	if s.observer != nil {
		s.observer.PaymentInitiated(provider, method, outcome)
	}
}

func (s *PaymentService) observeWebhook(provider, outcome string, d time.Duration) {
	if s.observer != nil {
		s.observer.PaymentWebhook(provider, outcome, d)
	}
}

func (s *PaymentService) observeSignatureFailure(provider string) {
	if s.observer != nil {
		s.observer.PaymentSignatureFailure(provider)
	}
}

func (s *PaymentService) observeReconciled(provider, outcome string) {
	if s.observer != nil {
		s.observer.PaymentReconciled(provider, outcome)
	}
}
