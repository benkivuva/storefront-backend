package apitest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSprint8_AnalyticsSalesAndCache(t *testing.T) {
	s := newTestServer(t, serverOpts{})
	f := setupOrderNoPayment(t, s)

	rec := rawDo(t, s, "GET", "/api/v1/admin/analytics/sales?range=7d", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusOK {
		t.Fatalf("sales = %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Range    string `json:"range"`
		Currency string `json:"currency"`
		Cached   bool   `json:"cached"`
		DataAsOf string `json:"data_as_of"`
		Points   []struct {
			Date        string `json:"date"`
			OrdersCount int64  `json:"orders_count"`
			GrossMinor  int64  `json:"gross_minor"`
		} `json:"points"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Range != "7d" || body.Currency != "KES" || body.Cached {
		t.Fatalf("envelope = %+v", body)
	}
	if len(body.Points) != 7 || body.DataAsOf == "" {
		t.Fatalf("points = %d data_as_of = %q", len(body.Points), body.DataAsOf)
	}

	rec = rawDo(t, s, "GET", "/api/v1/admin/analytics/sales?range=7d", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cached":true`) {
		t.Fatalf("cached response = %d %s", rec.Code, rec.Body.String())
	}
}

func TestSprint8_AnalyticsValidationAndAuth(t *testing.T) {
	s := newTestServer(t, serverOpts{})
	f := setupOrderNoPayment(t, s)

	for _, tc := range []struct {
		path string
		code string
	}{
		{"/api/v1/admin/analytics/sales?range=2d", "ANALYTICS_RANGE_INVALID"},
		{"/api/v1/admin/analytics/sales?range=365d", "ANALYTICS_RANGE_INVALID"},
		{"/api/v1/admin/analytics/customers/top?limit=0", "ANALYTICS_LIMIT_INVALID"},
		{"/api/v1/admin/analytics/products/top?limit=51", "ANALYTICS_LIMIT_INVALID"},
		{"/api/v1/admin/analytics/products/top?limit=abc", "ANALYTICS_LIMIT_INVALID"},
	} {
		rec := rawDo(t, s, "GET", tc.path, "", f.adminToken, "", f.adminXFF)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.code) {
			t.Fatalf("%s = %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}

	rec := rawDo(t, s, "GET", "/api/v1/admin/analytics/sales?range=7d", "", f.customerToken, "", f.customerXFF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("customer analytics = %d, want 403", rec.Code)
	}

	rec = rawDo(t, s, "GET", "/api/v1/admin/analytics/customers/top?range=30d&limit=10", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"customers"`) {
		t.Fatalf("top customers = %d %s", rec.Code, rec.Body.String())
	}
	rec = rawDo(t, s, "GET", "/api/v1/admin/analytics/products/top?range=30d&limit=10", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"products"`) {
		t.Fatalf("top products = %d %s", rec.Code, rec.Body.String())
	}
}

func TestSprint8_AnalyticsCircuitBreaker(t *testing.T) {
	s := newTestServer(t, serverOpts{})
	f := setupOrderNoPayment(t, s)

	for i := 0; i < 3; i++ {
		s.AnalyticsRead.FailNext(errors.New("bigquery unavailable"))
	}
	for i := 0; i < 3; i++ {
		rec := rawDo(t, s, "GET", "/api/v1/admin/analytics/sales?range=90d", "", f.adminToken, "", f.adminXFF)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "ANALYTICS_UNAVAILABLE") {
			t.Fatalf("failure %d = %d %s", i, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Fatal("missing Retry-After")
		}
	}

	// The breaker is open, so the next call fails without touching BigQuery.
	rec := rawDo(t, s, "GET", "/api/v1/admin/analytics/sales?range=90d", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("open breaker = %d", rec.Code)
	}

	time.Sleep(600 * time.Millisecond)
	rec = rawDo(t, s, "GET", "/api/v1/admin/analytics/sales?range=90d", "", f.adminToken, "", f.adminXFF)
	if rec.Code != http.StatusOK {
		t.Fatalf("half-open probe = %d %s", rec.Code, rec.Body.String())
	}
}
