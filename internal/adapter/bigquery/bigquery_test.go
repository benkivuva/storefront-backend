package bigquery

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

func TestBuildNDJSONContract(t *testing.T) {
	id, _ := domain.ParseID("11111111-1111-1111-1111-111111111111")
	agg, _ := domain.ParseID("22222222-2222-2222-2222-222222222222")
	batch := []domain.AnalyticsEvent{{
		ID: id, EventType: "OrderPaid", SchemaVersion: 1,
		AggregateType: "order", AggregateID: agg,
		OccurredAt: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
		Payload:    []byte(`{"order_id":"22222222-2222-2222-2222-222222222222","total_minor":116}`),
	}}
	encoded, err := BuildNDJSON(batch, time.Date(2026, 1, 15, 10, 5, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(encoded), []byte("\n"))
	if len(lines) != 1 {
		t.Fatalf("lines = %d", len(lines))
	}
	var row map[string]any
	if err := json.Unmarshal(lines[0], &row); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"event_id", "event_type", "schema_version", "aggregate_type",
		"aggregate_id", "occurred_at", "payload", "loaded_at",
	} {
		if _, ok := row[key]; !ok {
			t.Errorf("missing field %q", key)
		}
	}
	if row["event_id"] != id.String() || row["event_type"] != "OrderPaid" {
		t.Fatalf("row = %v", row)
	}
	payload, ok := row["payload"].(map[string]any)
	if !ok || payload["total_minor"] != float64(116) {
		t.Fatalf("payload = %v", row["payload"])
	}
}

func TestAnalyticsSQLAlwaysUsesPartitionPredicate(t *testing.T) {
	r := &Reader{project: "p", dataset: "marts"}
	for name, sql := range map[string]string{
		"sales":         r.SalesSQL(),
		"top_customers": r.TopCustomersSQL(),
		"top_products":  r.TopProductsSQL(),
	} {
		if !strings.Contains(sql, "DATE(@start_date)") || !strings.Contains(sql, "DATE(@end_date)") {
			t.Errorf("%s lacks a parameterised date predicate: %s", name, sql)
		}
		if strings.Contains(sql, "'2026") {
			t.Errorf("%s interpolates a date literal", name)
		}
	}
	if !strings.Contains(r.SalesSQL(), "`p.marts.metrics_daily`") {
		t.Fatal("sales reads the wrong table")
	}
	if !strings.Contains(r.TopCustomersSQL(), "`p.marts.fct_orders`") {
		t.Fatal("top customers reads the wrong table")
	}
	if !SQLHasPartitionPredicate(r.TopProductsSQL()) {
		t.Fatal("partition predicate helper disagrees with the SQL")
	}
}
