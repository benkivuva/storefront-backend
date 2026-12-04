package handlers

import (
	"context"
	"net/http"
	"net/netip"

	"github.com/go-chi/chi/v5"

	"github.com/benkivuva/storefront-backend/internal/adapter/http/dto"
	"github.com/benkivuva/storefront-backend/internal/adapter/http/middleware"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/service"
)

// DataSubjectService is the admin surface for exports and erasure.
type DataSubjectService interface {
	Export(ctx context.Context, userID domain.ID) (*service.DataSubjectExport, error)
	Anonymise(ctx context.Context, userID, actor domain.ID, ip netip.Addr) (bool, error)
}

type DataSubjectHandler struct {
	svc     DataSubjectService
	trusted []netip.Prefix
}

func NewDataSubjectHandler(svc DataSubjectService, trusted []netip.Prefix) *DataSubjectHandler {
	return &DataSubjectHandler{svc: svc, trusted: trusted}
}

// Export serves GET /api/v1/admin/users/{id}/export.
func (h *DataSubjectHandler) Export(w http.ResponseWriter, r *http.Request) {
	userID, err := domain.ParseID(chi.URLParam(r, "id"))
	if err != nil {
		dto.WriteProblem(w, http.StatusBadRequest, "INVALID_ID", "invalid user id")
		return
	}
	export, err := h.svc.Export(r.Context(), userID)
	if err != nil {
		dto.WriteError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, dto.FromDataSubjectExport(export))
}

// Anonymise serves POST /api/v1/admin/users/{id}/anonymise. The route is
// wrapped in Idempotency middleware, so a retry with the same key returns the
// stored response instead of erasing twice.
func (h *DataSubjectHandler) Anonymise(w http.ResponseWriter, r *http.Request) {
	u, ok := requireUser(w, r)
	if !ok {
		return
	}
	userID, err := domain.ParseID(chi.URLParam(r, "id"))
	if err != nil {
		dto.WriteProblem(w, http.StatusBadRequest, "INVALID_ID", "invalid user id")
		return
	}

	ip := middleware.ClientIP(r, h.trusted)
	changed, err := h.svc.Anonymise(r.Context(), userID, u.UserID, ip)
	if err != nil {
		dto.WriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.AnonymiseResponse{
		UserID:     userID.String(),
		Anonymised: changed,
	})
}
