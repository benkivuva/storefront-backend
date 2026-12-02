package contract_test

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/bigquery"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

// TestBigQueryJSONLContract pins the raw.storefront_events shape the loader
// submits. It always runs locally; the real sandbox layer is gated by
// BIGQUERY_SANDBOX=1 and is reported EXTERNAL until the project exists.
func TestBigQueryJSONLContract(t *testing.T) {
	id, err := domain.ParseID("11111111-1111-1111-1111-111111111111")
	if err != nil {
		t.Fatal(err)
	}
	agg, err := domain.ParseID("22222222-2222-2222-2222-222222222222")
	if err != nil {
		t.Fatal(err)
	}
	occurred := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	encoded, err := bigquery.BuildNDJSON([]domain.AnalyticsEvent{{
		ID: id, EventType: "OrderPaid", SchemaVersion: 1,
		AggregateType: "order", AggregateID: agg, OccurredAt: occurred,
		Payload: []byte(`{"order_id":"22222222-2222-2222-2222-222222222222","total_minor":116}`),
	}}, occurred.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(encoded), []byte("\n"))
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(lines))
	}
	var row map[string]any
	if err := json.Unmarshal(lines[0], &row); err != nil {
		t.Fatal(err)
	}
	required := []string{
		"event_id", "event_type", "schema_version", "aggregate_type",
		"aggregate_id", "occurred_at", "payload", "loaded_at",
	}
	for _, key := range required {
		if _, ok := row[key]; !ok {
			t.Errorf("contract violation: missing %q", key)
		}
	}
	for _, key := range []string{"email", "phone", "address", "trace_context"} {
		if _, ok := row[key]; ok {
			t.Errorf("contract violation: forbidden top-level field %q", key)
		}
	}
}

func TestBigQuerySandboxLayer(t *testing.T) {
	if os.Getenv("BIGQUERY_SANDBOX") != "1" {
		t.Skip("EXTERNAL: BigQuery sandbox pending project, datasets, and ADC")
	}
	t.Skip("EXTERNAL: sandbox load job wiring is added when the data platform project exists")
}
