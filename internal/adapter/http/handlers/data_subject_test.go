package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/benkivuva/storefront-backend/internal/adapter/http/dto"
	"github.com/benkivuva/storefront-backend/internal/adapter/http/middleware"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/service"
)

type fakeDataSubjectSvc struct {
	export  *service.DataSubjectExport
	changed bool
	err     error
	userID  domain.ID
	actor   domain.ID
	ip      netip.Addr
}

func (f *fakeDataSubjectSvc) Export(context.Context, domain.ID) (*service.DataSubjectExport, error) {
	return f.export, f.err
}

func (f *fakeDataSubjectSvc) Anonymise(_ context.Context, userID, actor domain.ID, ip netip.Addr) (bool, error) {
	f.userID, f.actor, f.ip = userID, actor, ip
	return f.changed, f.err
}

func TestDataSubjectHandler_Export(t *testing.T) {
	userID := mustHandlerID(t, "00000000-0000-0000-0000-000000000001")
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	user, err := domain.NewUser(userID, "buyer@example.com", "hash", "Buyer", domain.RoleCustomer, "", now)
	if err != nil {
		t.Fatal(err)
	}
	svc := &fakeDataSubjectSvc{export: &service.DataSubjectExport{User: user}}
	h := NewDataSubjectHandler(svc, nil)

	r := chi.NewRouter()
	r.Get("/users/{id}/export", h.Export)
	req := httptest.NewRequest(http.MethodGet, "/users/"+userID.String()+"/export", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	var body dto.DataSubjectExport
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.User.Email != "buyer@example.com" {
		t.Errorf("email = %q", body.User.Email)
	}
}

func TestDataSubjectHandler_AnonymiseUsesAdminActor(t *testing.T) {
	userID := mustHandlerID(t, "00000000-0000-0000-0000-000000000003")
	actorID := mustHandlerID(t, "00000000-0000-0000-0000-000000000004")
	svc := &fakeDataSubjectSvc{changed: true}
	h := NewDataSubjectHandler(svc, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")})

	r := chi.NewRouter()
	r.With(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := middleware.WithUser(req.Context(), middleware.Token{UserID: actorID, Role: domain.RoleAdmin})
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	}).Post("/users/{id}/anonymise", h.Anonymise)

	req := httptest.NewRequest(http.MethodPost, "/users/"+userID.String()+"/anonymise", nil)
	req.RemoteAddr = "10.1.2.3:54321"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if svc.userID != userID || svc.actor != actorID {
		t.Errorf("user=%v actor=%v", svc.userID, svc.actor)
	}
	if svc.ip.String() != "10.1.2.3" {
		t.Errorf("ip = %s", svc.ip)
	}
	var body dto.AnonymiseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Anonymised || body.UserID != userID.String() {
		t.Errorf("body = %+v", body)
	}
}

func TestDataSubjectHandler_InvalidID(t *testing.T) {
	h := NewDataSubjectHandler(&fakeDataSubjectSvc{}, nil)
	r := chi.NewRouter()
	r.Get("/users/{id}/export", h.Export)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/not-a-uuid/export", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func mustHandlerID(t *testing.T, raw string) domain.ID {
	t.Helper()
	id, err := domain.ParseID(raw)
	if err != nil {
		t.Fatalf("ParseID(%q): %v", raw, err)
	}
	return id
}
