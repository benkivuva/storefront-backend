package handlers

import (
	"context"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/benkivuva/storefront-backend/internal/adapter/http/dto"
	"github.com/benkivuva/storefront-backend/internal/adapter/http/middleware"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

type RefundService interface {
	Request(ctx context.Context, adminID, orderID domain.ID, amountMinor int64, reason, idempotencyKey string) (*domain.Refund, bool, error)
	ListByOrder(ctx context.Context, orderID domain.ID) ([]*domain.Refund, error)
	ListByOrderForUser(ctx context.Context, userID, orderID domain.ID) ([]*domain.Refund, error)
}

type RefundHandler struct {
	svc RefundService
}

func NewRefundHandler(svc RefundService) *RefundHandler {
	return &RefundHandler{svc: svc}
}

// Create handles POST /api/v1/admin/orders/{id}/refunds. Refunds are
// idempotent on the Idempotency-Key header; the middleware stores the replay.
func (h *RefundHandler) Create(w http.ResponseWriter, r *http.Request) {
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

	var req dto.CreateRefundRequest
	if err := decodeJSON(r, &req); err != nil {
		handleDecodeError(w, err)
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		key = r.Header.Get("X-Idempotency-Key")
	}

	refund, created, err := h.svc.Request(r.Context(), u.UserID, orderID, req.AmountMinor, req.Reason, key)
	if err != nil {
		dto.WriteError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, dto.FromRefund(refund))
}

func (h *RefundHandler) ListByOrder(w http.ResponseWriter, r *http.Request) {
	orderID, err := domain.ParseID(chi.URLParam(r, "id"))
	if err != nil {
		dto.WriteProblem(w, http.StatusBadRequest, "INVALID_ID", "invalid order id")
		return
	}
	refunds, err := h.svc.ListByOrder(r.Context(), orderID)
	if err != nil {
		dto.WriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"refunds": dto.FromRefunds(refunds)})
}

func (h *RefundHandler) ListMine(w http.ResponseWriter, r *http.Request) {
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
	refunds, err := h.svc.ListByOrderForUser(r.Context(), u.UserID, orderID)
	if err != nil {
		dto.WriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"refunds": dto.FromRefunds(refunds)})
}

// ListRuns serves the reconciliation history for operations.
type ReconciliationReader interface {
	ListRuns(ctx context.Context, limit int) ([]*domain.ReconciliationRun, error)
}

type ReconciliationHandler struct {
	repo ReconciliationReader
}

func NewReconciliationHandler(repo ReconciliationReader) *ReconciliationHandler {
	return &ReconciliationHandler{repo: repo}
}

func (h *ReconciliationHandler) ListRuns(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	runs, err := h.repo.ListRuns(r.Context(), limit)
	if err != nil {
		dto.WriteError(w, err)
		return
	}
	resp := make([]dto.ReconciliationRunResponse, len(runs))
	for i, run := range runs {
		resp[i] = dto.FromReconciliationRun(run)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": resp})
}
