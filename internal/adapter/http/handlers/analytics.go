package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/benkivuva/storefront-backend/internal/adapter/http/dto"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/service"
)

// AnalyticsService is the admin analytics read surface.
type AnalyticsService interface {
	Sales(ctx context.Context, rangeRaw string) (*domain.SalesResult, error)
	TopCustomers(ctx context.Context, rangeRaw string, limit int) (*domain.TopCustomersResult, error)
	TopProducts(ctx context.Context, rangeRaw string, limit int) (*domain.TopProductsResult, error)
}

type AnalyticsHandler struct {
	svc AnalyticsService
}

func NewAnalyticsHandler(svc AnalyticsService) *AnalyticsHandler {
	return &AnalyticsHandler{svc: svc}
}

// Sales serves GET /api/v1/admin/analytics/sales?range=7d.
func (h *AnalyticsHandler) Sales(w http.ResponseWriter, r *http.Request) {
	out, err := h.svc.Sales(r.Context(), r.URL.Query().Get("range"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.SalesAnalyticsResponse(*out))
}

// TopCustomers serves GET /api/v1/admin/analytics/customers/top.
func (h *AnalyticsHandler) TopCustomers(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseAnalyticsLimit(w, r)
	if !ok {
		return
	}
	out, err := h.svc.TopCustomers(r.Context(), r.URL.Query().Get("range"), limit)
	if err != nil {
		h.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.TopCustomersResponse(*out))
}

// TopProducts serves GET /api/v1/admin/analytics/products/top.
func (h *AnalyticsHandler) TopProducts(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseAnalyticsLimit(w, r)
	if !ok {
		return
	}
	out, err := h.svc.TopProducts(r.Context(), r.URL.Query().Get("range"), limit)
	if err != nil {
		h.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.TopProductsResponse(*out))
}

func parseAnalyticsLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		if _, present := r.URL.Query()["limit"]; present {
			dto.WriteProblem(w, http.StatusBadRequest, "ANALYTICS_LIMIT_INVALID", "limit must be between 1 and 50")
			return 0, false
		}
		return 0, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		dto.WriteProblem(w, http.StatusBadRequest, "ANALYTICS_LIMIT_INVALID", "limit must be an integer")
		return 0, false
	}
	if limit < 1 || limit > 50 {
		dto.WriteProblem(w, http.StatusBadRequest, "ANALYTICS_LIMIT_INVALID", "limit must be between 1 and 50")
		return 0, false
	}
	return limit, true
}

func (h *AnalyticsHandler) writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrAnalyticsRangeInvalid):
		dto.WriteProblem(w, http.StatusBadRequest, "ANALYTICS_RANGE_INVALID", "range must be one of 1d, 7d, 30d, 90d")
	case errors.Is(err, service.ErrAnalyticsLimitInvalid):
		dto.WriteProblem(w, http.StatusBadRequest, "ANALYTICS_LIMIT_INVALID", "limit must be between 1 and 50")
	case errors.Is(err, service.ErrAnalyticsUnavailable):
		w.Header().Set("Retry-After", "30")
		dto.WriteProblem(w, http.StatusServiceUnavailable, "ANALYTICS_UNAVAILABLE", "analytics is temporarily unavailable")
	default:
		dto.WriteError(w, err)
	}
}
