package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

func project(t *testing.T, eventType string, payload map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	out, ok, err := ProjectEvent(domain.OutboxEvent{EventType: eventType, Payload: raw})
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("%s was not projected", eventType)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestDataSyncProjectionDropsPII(t *testing.T) {
	forbidden := []string{
		"email", "phone", "customer_name", "name", "address", "shipping_address",
		"token", "password", "authorization", "raw_body", "request_payload", "response_payload",
		"trace_context",
	}
	payload := map[string]any{
		"id": "order-1", "user_id": "user-1", "status": "PAID",
		"subtotal_minor": 100, "total_minor": 116, "currency": "KES",
		"email": "a@example.com", "phone": "+254700000000", "customer_name": "A",
		"address": "x", "shipping_address": "y", "token": "t", "password": "p",
		"authorization": "z", "raw_body": "b", "trace_context": map[string]any{"t": "v"},
	}
	projected := project(t, "OrderCreated", payload)
	if projected["id"] != "order-1" {
		t.Fatalf("kept id = %v", projected["id"])
	}
	for _, key := range forbidden {
		if _, exists := projected[key]; exists {
			t.Errorf("projection kept forbidden key %q", key)
		}
	}
}

func TestDataSyncProjectionUnknownAndMalformed(t *testing.T) {
	if _, ok, err := ProjectEvent(domain.OutboxEvent{EventType: "Mystery"}); err != nil || ok {
		t.Fatalf("unknown event = ok %v err %v", ok, err)
	}
	if _, _, err := ProjectEvent(domain.OutboxEvent{
		EventType: "OrderPaid", Payload: []byte(`{"broken":`),
	}); err == nil {
		t.Fatal("malformed payload must be an error")
	}
}

func TestDataSyncProjectionProductDeactivatedUsesAggregateID(t *testing.T) {
	id, err := domain.ParseID("11111111-1111-1111-1111-111111111111")
	if err != nil {
		t.Fatal(err)
	}
	payload, ok, err := ProjectEvent(domain.OutboxEvent{
		EventType: "ProductDeactivated", AggregateID: id,
	})
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	var decoded map[string]string
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["product_id"] != id.String() {
		t.Fatalf("product_id = %q", decoded["product_id"])
	}
}

func TestDataSyncProjectionOrderStatusChanged(t *testing.T) {
	projected := project(t, "OrderStatusChanged", map[string]any{
		"order_id": "o1", "from": "PAID", "to": "CANCELLED",
		"actor": "system", "reason": "expired", "occurred_at": time.Now().UTC().Format(time.RFC3339),
	})
	for _, key := range []string{"order_id", "from", "to", "actor", "reason", "occurred_at"} {
		if _, ok := projected[key]; !ok {
			t.Errorf("missing %q", key)
		}
	}
}
