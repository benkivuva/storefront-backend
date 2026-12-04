package metrics

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestServerHandler_Healthz(t *testing.T) {
	s := NewServer(nil, nil, ":0")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestServerHandler_Metrics(t *testing.T) {
	s := NewServer(nil, nil, ":0")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got == "" {
		t.Fatal("metrics response has no content type")
	}
}
