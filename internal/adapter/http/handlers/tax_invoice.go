package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/benkivuva/storefront-backend/internal/adapter/http/dto"
	"github.com/benkivuva/storefront-backend/internal/adapter/http/middleware"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

// TaxInvoiceService is the admin-facing surface of the invoice state machine.
type TaxInvoiceService interface {
	ListByOrder(ctx context.Context, orderID domain.ID) ([]*domain.TaxInvoice, error)
	List(ctx context.Context, filter domain.TaxInvoiceFilter, limit int, cursor time.Time) ([]*domain.TaxInvoice, error)
	Get(ctx context.Context, id domain.ID) (*domain.TaxInvoice, error)
	Retry(ctx context.Context, id, actor domain.ID) (*domain.TaxInvoice, error)
	RetrySale(ctx context.Context, orderID, actor domain.ID) (*domain.TaxInvoice, error)
	OrderETIMSStatus(ctx context.Context, orderID domain.ID) (string, error)
}

type TaxInvoiceHandler struct {
	svc TaxInvoiceService
}

func NewTaxInvoiceHandler(svc TaxInvoiceService) *TaxInvoiceHandler {
	return &TaxInvoiceHandler{svc: svc}
}

// GetByOrder serves GET /api/v1/admin/orders/{id}/tax-invoice.
func (h *TaxInvoiceHandler) GetByOrder(w http.ResponseWriter, r *http.Request) {
	orderID, err := domain.ParseID(chi.URLParam(r, "id"))
	if err != nil {
		dto.WriteProblem(w, http.StatusBadRequest, "INVALID_ID", "invalid order id")
		return
	}

	invoices, err := h.svc.ListByOrder(r.Context(), orderID)
	if err != nil {
		dto.WriteError(w, err)
		return
	}
	var sale *domain.TaxInvoice
	credits := make([]*domain.TaxInvoice, 0, len(invoices))
	for _, inv := range invoices {
		if inv.Kind == domain.TaxInvoiceSale {
			sale = inv
			continue
		}
		credits = append(credits, inv)
	}
	if sale == nil {
		dto.WriteProblem(w, http.StatusNotFound, "TAX_INVOICE_NOT_FOUND", "no tax invoice for this order")
		return
	}
	status, err := h.svc.OrderETIMSStatus(r.Context(), orderID)
	if err != nil {
		dto.WriteError(w, err)
		return
	}

	resp := dto.OrderTaxInvoiceResponse{
		OrderID:     orderID.String(),
		ETIMSStatus: status,
		Sale:        ptr(dto.FromTaxInvoice(sale)),
		CreditNotes: make([]dto.TaxInvoiceResponse, len(credits)),
	}
	for i, inv := range credits {
		resp.CreditNotes[i] = dto.FromTaxInvoice(inv)
	}
	writeJSON(w, http.StatusOK, resp)
}

// RetryOrder serves POST /api/v1/admin/orders/{id}/tax-invoice/retry.
func (h *TaxInvoiceHandler) RetryOrder(w http.ResponseWriter, r *http.Request) {
	u, ok := middleware.UserFrom(r.Context())
	if !ok {
		dto.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
		return
	}
	orderID, err := domain.ParseID(chi.URLParam(r, "id"))
	if err != nil {
		dto.WriteProblem(w, http.StatusBadRequest, "INVALID_ID", "invalid order id")
		return
	}
	inv, err := h.svc.RetrySale(r.Context(), orderID, u.UserID)
	if err != nil {
		h.writeRetryError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, dto.FromTaxInvoice(inv))
}

// List serves GET /api/v1/admin/tax-invoices with keyset pagination.
func (h *TaxInvoiceHandler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := domain.TaxInvoiceFilter{}
	if raw := q.Get("status"); raw != "" {
		status := domain.TaxInvoiceStatus(raw)
		if !status.IsValid() {
			dto.WriteProblem(w, http.StatusBadRequest, "INVALID_STATUS", "unknown tax invoice status")
			return
		}
		filter.Status = status
	}
	if raw := q.Get("kind"); raw != "" {
		kind := domain.TaxInvoiceKind(raw)
		if !kind.IsValid() {
			dto.WriteProblem(w, http.StatusBadRequest, "INVALID_KIND", "unknown tax invoice kind")
			return
		}
		filter.Kind = kind
	}

	limit := 50
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 200 {
			dto.WriteProblem(w, http.StatusBadRequest, "INVALID_LIMIT", "limit must be between 1 and 200")
			return
		}
		limit = n
	}

	var cursor time.Time
	if raw := q.Get("cursor"); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			dto.WriteProblem(w, http.StatusBadRequest, "INVALID_CURSOR", "invalid pagination cursor")
			return
		}
		cursor = t
	}

	invoices, err := h.svc.List(r.Context(), filter, limit, cursor)
	if err != nil {
		dto.WriteError(w, err)
		return
	}
	resp := dto.TaxInvoiceListResponse{Invoices: make([]dto.TaxInvoiceResponse, len(invoices))}
	for i, inv := range invoices {
		resp.Invoices[i] = dto.FromTaxInvoice(inv)
	}
	if len(invoices) == limit {
		resp.NextCursor = invoices[len(invoices)-1].CreatedAt.Format(time.RFC3339Nano)
	}
	writeJSON(w, http.StatusOK, resp)
}

// Retry serves POST /api/v1/admin/tax-invoices/{id}/retry.
func (h *TaxInvoiceHandler) Retry(w http.ResponseWriter, r *http.Request) {
	u, ok := middleware.UserFrom(r.Context())
	if !ok {
		dto.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
		return
	}
	id, err := domain.ParseID(chi.URLParam(r, "id"))
	if err != nil {
		dto.WriteProblem(w, http.StatusBadRequest, "INVALID_ID", "invalid invoice id")
		return
	}
	inv, err := h.svc.Retry(r.Context(), id, u.UserID)
	if err != nil {
		h.writeRetryError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, dto.FromTaxInvoice(inv))
}

func (h *TaxInvoiceHandler) writeRetryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		dto.WriteProblem(w, http.StatusNotFound, "TAX_INVOICE_NOT_FOUND", "tax invoice not found")
	case errors.Is(err, domain.ErrTaxInvoiceAlreadyIssued):
		dto.WriteProblem(w, http.StatusConflict, "TAX_INVOICE_ALREADY_ISSUED", "tax invoice is already issued")
	case errors.Is(err, domain.ErrTaxInvoiceNotRetryable):
		dto.WriteProblem(w, http.StatusConflict, "TAX_INVOICE_NOT_RETRYABLE", "tax invoice is not retryable")
	default:
		dto.WriteError(w, err)
	}
}

func ptr[T any](v T) *T { return &v }
