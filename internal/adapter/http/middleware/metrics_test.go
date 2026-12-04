package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/benkivuva/storefront-backend/internal/adapter/http/middleware"
)

const testUUID = "123e4567-e89b-12d3-a456-426614174000"

func TestHTTPMetrics_UsesTemplatedRoute(t *testing.T) {
	r := chi.NewRouter()
	r.Use(middleware.HTTPMetrics())
	r.Get("/api/v1/products/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/products/"+testUUID, nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}

	labels := metricLabels(t, "http_requests_total")
	found := false
	for _, set := range labels {
		if set["route"] != "/api/v1/products/{id}" {
			continue
		}
		found = true
		if set["method"] != http.MethodGet || set["status"] != "2xx" {
			t.Errorf("labels = %v, want GET/2xx", set)
		}
	}
	if !found {
		t.Fatalf("no http_requests_total series for the templated route: %v", labels)
	}
	for _, set := range labels {
		if strings.Contains(set["route"], testUUID) {
			t.Fatalf("raw UUID leaked into route label: %v", set)
		}
	}
}

func TestHTTPMetrics_UnmatchedRouteCollapses(t *testing.T) {
	r := chi.NewRouter()
	r.Use(middleware.HTTPMetrics())
	r.Get("/known", func(w http.ResponseWriter, _ *http.Request) {})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/does-not-exist/"+testUUID, nil))

	found := false
	for _, set := range metricLabels(t, "http_requests_total") {
		if set["route"] == "unmatched" {
			found = true
		}
		if strings.Contains(set["route"], testUUID) {
			t.Fatalf("raw UUID leaked into unmatched route label: %v", set)
		}
	}
	if !found {
		t.Fatal("unmatched request did not collapse to route=unmatched")
	}
}

func TestHTTPMetrics_InFlightReturnsToZero(t *testing.T) {
	r := chi.NewRouter()
	r.Use(middleware.HTTPMetrics())
	r.Get("/", func(w http.ResponseWriter, _ *http.Request) {})

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != "http_requests_in_flight" {
			continue
		}
		if got := f.GetMetric()[0].GetGauge().GetValue(); got != 0 {
			t.Fatalf("in-flight = %v, want 0 after request", got)
		}
		return
	}
	t.Fatal("http_requests_in_flight not registered")
}

func metricLabels(t *testing.T, name string) []map[string]string {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		out := make([]map[string]string, 0, len(f.GetMetric()))
		for _, m := range f.GetMetric() {
			set := map[string]string{}
			for _, l := range m.GetLabel() {
				set[l.GetName()] = l.GetValue()
			}
			out = append(out, set)
		}
		return out
	}
	t.Fatalf("%s not registered", name)
	return nil
}
