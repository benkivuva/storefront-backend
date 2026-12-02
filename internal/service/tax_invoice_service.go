package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// TaxInvoiceConfig carries the retry and mapping policy for the eTIMS state
// machine. Values come from ETIMS_* configuration and are validated at start.
type TaxInvoiceConfig struct {
	IssueForAll       bool
	MaxAttempts       int
	RetryBase         time.Duration
	RetryMax          time.Duration
	PauseAfter        time.Duration
	CreditWait        time.Duration
	DeliveryItemCode  string
	DeliveryTaxClass  domain.TaxClass
	DeliveryTaxRateBp int
}

// TaxInvoiceObserver receives low-cardinality outcome counters. The metrics
// adapter implements it; tests can leave it nil.
type TaxInvoiceObserver interface {
	InvoiceAttempt(provider, kind, outcome string)
	CreditClamped(orderID string, remainderMinor int64)
}

// TaxInvoiceService owns the durable invoice state machine. Its methods never
// block checkout, payment confirmation, or refund completion: those paths only
// write outbox events. Provider downtime therefore cannot fail a payment.
type TaxInvoiceService struct {
	invoices domain.TaxInvoiceRepository
	orders   domain.OrderRepository
	refunds  domain.RefundRepository
	provider domain.TaxInvoiceProvider
	ids      domain.IDGenerator
	clock    domain.Clock
	audit    domain.AuditLog
	cfg      TaxInvoiceConfig
	observer TaxInvoiceObserver
}

func NewTaxInvoiceService(
	invoices domain.TaxInvoiceRepository,
	orders domain.OrderRepository,
	refunds domain.RefundRepository,
	provider domain.TaxInvoiceProvider,
	ids domain.IDGenerator,
	clock domain.Clock,
	cfg TaxInvoiceConfig,
) *TaxInvoiceService {
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 8
	}
	if cfg.RetryBase <= 0 {
		cfg.RetryBase = 30 * time.Second
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = 30 * time.Minute
	}
	if cfg.PauseAfter <= 0 {
		cfg.PauseAfter = time.Hour
	}
	if cfg.CreditWait <= 0 {
		cfg.CreditWait = 30 * time.Second
	}
	if cfg.DeliveryItemCode == "" {
		cfg.DeliveryItemCode = "DELIVERY"
	}
	if cfg.DeliveryTaxClass == "" {
		cfg.DeliveryTaxClass = domain.TaxZeroRated
	}
	return &TaxInvoiceService{
		invoices: invoices, orders: orders, refunds: refunds,
		provider: provider, ids: ids, clock: clock, cfg: cfg,
	}
}

func (s *TaxInvoiceService) SetObserver(o TaxInvoiceObserver) { s.observer = o }

// SetAuditLog records manual admin retries. It is optional so local tests do
// not need a database-backed audit trail.
func (s *TaxInvoiceService) SetAuditLog(a domain.AuditLog) { s.audit = a }

// Handle is the domain.EventHandler entry point. It is an alias for
// HandleEvent so the consumer can use the service without an adapter.
func (s *TaxInvoiceService) Handle(ctx context.Context, event domain.OutboxEvent) error {
	return s.HandleEvent(ctx, event)
}

// HandleEvent is the consumer entry point. Only OrderPaid and RefundIssued
// create work; every other event is acknowledged as a no-op.
func (s *TaxInvoiceService) HandleEvent(ctx context.Context, event domain.OutboxEvent) error {
	switch event.EventType {
	case "OrderPaid":
		orderID, err := payloadID(event.Payload, "order_id")
		if err != nil {
			return err
		}
		_, err = s.EnsureSaleInvoice(ctx, orderID)
		return err
	case "RefundIssued":
		refundID, err := payloadID(event.Payload, "refund_id")
		if err != nil {
			return err
		}
		_, err = s.EnsureCreditNote(ctx, refundID)
		return err
	default:
		return nil
	}
}

func payloadID(raw []byte, key string) (domain.ID, error) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return domain.ID{}, fmt.Errorf("tax invoice: decode payload: %w", err)
	}
	value, _ := payload[key].(string)
	id, err := domain.ParseID(value)
	if err != nil {
		return domain.ID{}, fmt.Errorf("tax invoice: payload %s: %w", key, err)
	}
	return id, nil
}

// EnsureSaleInvoice creates the single sale invoice for an order and makes a
// first issue attempt. It is idempotent across duplicate OrderPaid events and
// safe to call from the backfill command.
func (s *TaxInvoiceService) EnsureSaleInvoice(ctx context.Context, orderID domain.ID) (*domain.TaxInvoice, error) {
	order, err := s.orders.GetByID(ctx, orderID)
	if err != nil {
		return nil, err
	}
	switch order.Status() {
	case domain.StatusPendingPayment, domain.StatusCancelled:
		return nil, nil
	}
	if !s.cfg.IssueForAll && order.TaxMinor() == 0 {
		return nil, nil
	}

	if existing, err := s.invoices.GetByOrderKind(ctx, orderID, domain.TaxInvoiceSale); err == nil {
		return existing, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}

	inv, err := domain.NewTaxInvoice(s.ids.NewID(), order.ID(), domain.ID{},
		domain.TaxInvoiceSale, "KES", order.TotalMinor(), order.TaxMinor(), s.clock.Now())
	if err != nil {
		return nil, err
	}
	if err := s.invoices.Create(ctx, inv); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return s.invoices.GetByOrderKind(ctx, orderID, domain.TaxInvoiceSale)
		}
		return nil, err
	}
	s.attempt(ctx, inv)
	return inv, nil
}

// EnsureCreditNote creates the single credit note for a succeeded refund.
// Cumulative active credit notes are capped at the order total so a second
// captured payment on the same order cannot produce a duplicate full credit.
func (s *TaxInvoiceService) EnsureCreditNote(ctx context.Context, refundID domain.ID) (*domain.TaxInvoice, error) {
	refund, err := s.refunds.GetByID(ctx, refundID)
	if err != nil {
		return nil, err
	}
	if refund.Status() != domain.RefundSucceeded {
		return nil, nil
	}
	if existing, err := s.invoices.GetByRefund(ctx, refundID); err == nil {
		return existing, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}

	order, err := s.orders.GetByID(ctx, refund.OrderID())
	if err != nil {
		return nil, err
	}

	credited, err := s.invoices.SumActiveCreditNotesByOrder(ctx, order.ID())
	if err != nil {
		return nil, err
	}
	remaining := order.TotalMinor() - credited
	amount := refund.AmountMinor()
	if remaining <= 0 {
		inv, err := domain.NewTaxInvoice(s.ids.NewID(), order.ID(), refund.ID(),
			domain.TaxInvoiceCreditNote, refund.Currency(), 0, 0, s.clock.Now())
		if err != nil {
			return nil, err
		}
		if err := s.invoices.Create(ctx, inv); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return s.invoices.GetByRefund(ctx, refundID)
			}
			return nil, err
		}
		if err := inv.MarkFailed(fmt.Sprintf("CREDIT_EXCEEDS_SALE: refund %s has no uncredited balance on order %s; verify the captured payment",
			refund.ID(), order.ID()), s.clock.Now()); err != nil {
			return nil, err
		}
		if err := s.invoices.MarkFailed(ctx, inv); err != nil {
			return nil, err
		}
		if s.observer != nil {
			s.observer.CreditClamped(order.ID().String(), 0)
		}
		return inv, nil
	}
	if amount > remaining {
		amount = remaining
		if s.observer != nil {
			s.observer.CreditClamped(order.ID().String(), amount)
		}
		slog.WarnContext(ctx, "credit note clamped to uncredited order balance",
			"order_id", order.ID(), "refund_id", refund.ID(),
			"refund_minor", refund.AmountMinor(), "credited_minor", amount)
	}

	inv, err := domain.NewTaxInvoice(s.ids.NewID(), order.ID(), refund.ID(),
		domain.TaxInvoiceCreditNote, refund.Currency(), amount, 0, s.clock.Now())
	if err != nil {
		return nil, err
	}
	if err := s.invoices.Create(ctx, inv); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return s.invoices.GetByRefund(ctx, refundID)
		}
		return nil, err
	}
	s.attempt(ctx, inv)
	return inv, nil
}

// attempt builds the provider request for one invoice and records the outcome.
// It is called by the consumer for a fast first try and by the retry worker.
// It never returns a transient provider error upward: the row owns the retry.
func (s *TaxInvoiceService) attempt(ctx context.Context, inv *domain.TaxInvoice) {
	now := s.clock.Now()

	switch inv.Kind {
	case domain.TaxInvoiceCreditNote:
		sale, err := s.invoices.GetByOrderKind(ctx, inv.OrderID, domain.TaxInvoiceSale)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			s.deferAttempt(ctx, inv, now.Add(s.cfg.CreditWait), "sale lookup failed: "+err.Error())
			return
		}
		if errors.Is(err, domain.ErrNotFound) || sale.Status != domain.TaxInvoiceIssued {
			if sale != nil && sale.Status == domain.TaxInvoiceFailed {
				s.fail(ctx, inv, "SALE_INVOICE_FAILED: retry the sale invoice before the credit note", now)
				return
			}
			s.deferAttempt(ctx, inv, now.Add(s.cfg.CreditWait), "waiting for sale invoice to issue")
			return
		}
	}

	issued, err := s.issue(ctx, inv, now)
	if err != nil && errors.Is(err, domain.ErrDuplicateInvoice) {
		// The provider may have accepted an earlier attempt whose response was
		// lost. Adopt the already-issued invoice instead of creating a second
		// statutory document. The internal invoice number is stable across
		// retries, so Status is an exact lookup.
		adopted, statusErr := s.provider.Status(ctx, strconv.FormatInt(inv.InvoiceNumber, 10))
		if statusErr == nil {
			issued, err = adopted, nil
		} else {
			err = statusErr
		}
	}
	if err != nil {
		s.recordFailure(ctx, inv, err, now)
		return
	}
	if err := inv.MarkIssued(issued, now); err != nil {
		s.recordFailure(ctx, inv, err, now)
		return
	}
	if err := s.invoices.MarkIssued(ctx, inv); err != nil {
		slog.ErrorContext(ctx, "failed to persist issued tax invoice", "invoice_id", inv.ID, "error", err)
		if s.observer != nil {
			s.observer.InvoiceAttempt(s.provider.Name(), string(inv.Kind), "persist_error")
		}
		return
	}
	if s.observer != nil {
		s.observer.InvoiceAttempt(s.provider.Name(), string(inv.Kind), "issued")
	}
}

func (s *TaxInvoiceService) issue(ctx context.Context, inv *domain.TaxInvoice, now time.Time) (domain.IssuedInvoice, error) {
	order, err := s.orders.GetByID(ctx, inv.OrderID)
	if err != nil {
		return domain.IssuedInvoice{}, err
	}
	lines, err := s.saleLines(order)
	if err != nil {
		return domain.IssuedInvoice{}, err
	}
	if inv.Kind == domain.TaxInvoiceSale {
		sale := domain.SaleInvoice{
			OrderID: inv.OrderID, OrderNumber: order.OrderNumber(),
			InvoiceNumber: inv.InvoiceNumber, Currency: inv.Currency,
			Lines: lines, SubtotalMinor: sumGross(lines), TaxMinor: sumVAT(lines),
			TotalMinor: sumGross(lines), IssuedAt: now,
		}
		return s.provider.IssueSale(ctx, sale)
	}

	sale, err := s.invoices.GetByOrderKind(ctx, inv.OrderID, domain.TaxInvoiceSale)
	if err != nil {
		return domain.IssuedInvoice{}, err
	}
	if inv.AmountMinor == 0 {
		return domain.IssuedInvoice{}, fmt.Errorf("credit note has zero amount")
	}
	allocated, err := domain.AllocateCreditLines(lines, inv.AmountMinor, domain.KES)
	if err != nil {
		return domain.IssuedInvoice{}, err
	}
	credit := domain.CreditNote{
		OrderID: inv.OrderID, RefundID: inv.RefundID,
		InvoiceNumber: inv.InvoiceNumber, OriginalInvoiceNo: sale.InvoiceNumber,
		Currency: inv.Currency, Reason: "refund " + inv.RefundID.String(),
		Lines: allocated, SubtotalMinor: sumGross(allocated), TaxMinor: sumVAT(allocated),
		TotalMinor: sumGross(allocated), IssuedAt: now,
	}
	return s.provider.IssueCreditNote(ctx, credit)
}

// saleLines maps the immutable order snapshot to provider lines. A missing
// item code is permanent and actionable: Finance fixes the product mapping and
// uses the admin retry endpoint. It is never silently replaced with the SKU.
func (s *TaxInvoiceService) saleLines(order *domain.Order) ([]domain.InvoiceLine, error) {
	items := order.Items()
	lines := make([]domain.InvoiceLine, 0, len(items)+1)
	for i, item := range items {
		if item.ETIMSItemCode == "" {
			return nil, fmt.Errorf("ITEM_CODE_MISSING: sku %s has no eTIMS item code", item.SKU)
		}
		lines = append(lines, domain.InvoiceLine{
			ItemCode: item.ETIMSItemCode, Description: item.ProductName,
			Quantity: item.Quantity, UnitPriceMinor: item.UnitPrice.AmountMinor(),
			GrossMinor: item.LineGrossMinor, TaxClass: item.TaxClass,
			TaxRateBp: item.TaxRateBp, VATMinor: item.LineVat.AmountMinor(),
			ProductID: item.ProductID, SourceLineIndex: i,
		})
	}
	if fee := order.DeliveryFee().AmountMinor(); fee > 0 {
		lines = append(lines, domain.InvoiceLine{
			ItemCode: s.cfg.DeliveryItemCode, Description: "Delivery",
			Quantity: 1, UnitPriceMinor: fee, GrossMinor: fee,
			TaxClass: s.cfg.DeliveryTaxClass, TaxRateBp: s.cfg.DeliveryTaxRateBp,
			VATMinor: 0, SourceLineIndex: len(lines),
		})
	}
	if sumGross(lines) != order.TotalMinor() {
		return nil, fmt.Errorf("INVOICE_TOTAL_MISMATCH: lines sum to %d but order total is %d",
			sumGross(lines), order.TotalMinor())
	}
	return lines, nil
}

func (s *TaxInvoiceService) recordFailure(ctx context.Context, inv *domain.TaxInvoice, cause error, now time.Time) {
	switch {
	case domain.IsRetryable(cause):
		if s.cfg.PauseAfter > 0 && inv.Attempts+1 >= s.cfg.MaxAttempts {
			next := now.Add(s.cfg.PauseAfter)
			if err := inv.MarkPaused(cause.Error(), next, now); err != nil {
				slog.ErrorContext(ctx, "failed to pause tax invoice in memory", "invoice_id", inv.ID, "error", err)
				return
			}
			if err := s.invoices.Pause(ctx, inv); err != nil {
				slog.ErrorContext(ctx, "failed to pause tax invoice", "invoice_id", inv.ID, "error", err)
			}
			if s.observer != nil {
				s.observer.InvoiceAttempt(s.provider.Name(), string(inv.Kind), "paused")
			}
			return
		}
		next := now.Add(s.backoff(inv.Attempts + 1))
		if err := inv.ScheduleRetry(cause.Error(), next, now); err != nil {
			slog.ErrorContext(ctx, "failed to schedule tax invoice retry in memory", "invoice_id", inv.ID, "error", err)
			return
		}
		if err := s.invoices.ScheduleRetry(ctx, inv); err != nil {
			slog.ErrorContext(ctx, "failed to schedule tax invoice retry", "invoice_id", inv.ID, "error", err)
		}
		if s.observer != nil {
			s.observer.InvoiceAttempt(s.provider.Name(), string(inv.Kind), "retry")
		}
	default:
		s.fail(ctx, inv, cause.Error(), now)
	}
}

func (s *TaxInvoiceService) fail(ctx context.Context, inv *domain.TaxInvoice, reason string, now time.Time) {
	_ = inv.MarkFailed(reason, now)
	if err := s.invoices.MarkFailed(ctx, inv); err != nil {
		slog.ErrorContext(ctx, "failed to mark tax invoice failed", "invoice_id", inv.ID, "error", err)
	}
	if s.observer != nil {
		s.observer.InvoiceAttempt(s.provider.Name(), string(inv.Kind), "failed")
	}
}

// deferAttempt postpones a credit note without spending its retry budget. The
// sale invoice must issue before its credit note; waiting is not a failure.
func (s *TaxInvoiceService) deferAttempt(ctx context.Context, inv *domain.TaxInvoice, next time.Time, reason string) {
	if err := s.invoices.Defer(ctx, inv, next, reason); err != nil {
		slog.ErrorContext(ctx, "failed to defer tax invoice", "invoice_id", inv.ID, "error", err)
	}
}

func (s *TaxInvoiceService) backoff(attempt int) time.Duration {
	d := s.cfg.RetryBase
	for i := 1; i < attempt && d < s.cfg.RetryMax; i++ {
		d *= 2
	}
	if d > s.cfg.RetryMax {
		d = s.cfg.RetryMax
	}
	return d
}

// RetryDue claims due invoices and makes one attempt each. Paused rows are
// retried after their long cooldown, so a multi-hour KRA outage does not turn
// every invoice into a permanent manual failure.
func (s *TaxInvoiceService) RetryDue(ctx context.Context, limit int) (int, error) {
	now := s.clock.Now()
	due, err := s.invoices.ClaimDue(ctx, now, 2*time.Minute, limit)
	if err != nil {
		return 0, err
	}
	for _, inv := range due {
		s.attempt(ctx, inv)
	}
	return len(due), nil
}

// Retry resets a FAILED or PAUSED invoice so the retry worker picks it up.
// The actor is recorded in the audit log because a manual retry changes a
// statutory document's state.
func (s *TaxInvoiceService) Retry(ctx context.Context, id, actor domain.ID) (*domain.TaxInvoice, error) {
	inv, err := s.invoices.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if inv.Status == domain.TaxInvoicePending {
		// Already queued: the retry worker will pick it up. This is not an
		// error and must not reset the backoff.
		return inv, nil
	}
	before := string(inv.Status)
	now := s.clock.Now()
	if err := inv.ResetForRetry(now); err != nil {
		return nil, err
	}
	if err := s.invoices.ResetForRetry(ctx, inv); err != nil {
		return nil, err
	}
	if s.audit != nil {
		_ = s.audit.Append(ctx, domain.AuditEntry{
			Actor: actor, Action: "tax_invoice.retry", EntityType: "tax_invoice",
			EntityID: inv.ID.String(), Before: []byte(`"` + before + `"`),
			After: []byte(`"PENDING"`), At: now,
		})
	}
	return inv, nil
}

// RetrySale re-queues the sale invoice for an order. It is the admin
// order-scoped variant of Retry.
func (s *TaxInvoiceService) RetrySale(ctx context.Context, orderID, actor domain.ID) (*domain.TaxInvoice, error) {
	inv, err := s.invoices.GetByOrderKind(ctx, orderID, domain.TaxInvoiceSale)
	if err != nil {
		return nil, err
	}
	return s.Retry(ctx, inv.ID, actor)
}

func (s *TaxInvoiceService) Get(ctx context.Context, id domain.ID) (*domain.TaxInvoice, error) {
	return s.invoices.GetByID(ctx, id)
}

// OrderETIMSStatus returns the order-level projection maintained by the
// invoice repository. It is read-only and never triggers a provider call.
func (s *TaxInvoiceService) OrderETIMSStatus(ctx context.Context, orderID domain.ID) (string, error) {
	order, err := s.orders.GetByID(ctx, orderID)
	if err != nil {
		return "", err
	}
	return order.ETIMSStatus(), nil
}

func (s *TaxInvoiceService) List(ctx context.Context, filter domain.TaxInvoiceFilter, limit int, cursor time.Time) ([]*domain.TaxInvoice, error) {
	return s.invoices.List(ctx, filter, limit, cursor)
}

func (s *TaxInvoiceService) ListByOrder(ctx context.Context, orderID domain.ID) ([]*domain.TaxInvoice, error) {
	return s.invoices.List(ctx, domain.TaxInvoiceFilter{OrderID: orderID}, 200, time.Time{})
}

func sumGross(lines []domain.InvoiceLine) int64 {
	var total int64
	for _, l := range lines {
		total += l.GrossMinor
	}
	return total
}

func sumVAT(lines []domain.InvoiceLine) int64 {
	var total int64
	for _, l := range lines {
		total += l.VATMinor
	}
	return total
}
