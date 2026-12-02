package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// DataSyncHandler projects outbox events into the warehouse allowlist and
// writes them to the durable spool. A repository error is returned so the
// consumer dead-letters the message; the outbox replay path recovers it after
// the database is healthy again.
type DataSyncHandler struct {
	repo  domain.AnalyticsEventRepository
	clock domain.Clock
}

func NewDataSyncHandler(repo domain.AnalyticsEventRepository, clock domain.Clock) *DataSyncHandler {
	return &DataSyncHandler{repo: repo, clock: clock}
}

// allowlist is the only set of fields that may reach the warehouse. It is
// intentionally explicit: a new field on an event payload is dropped unless it
// is added here after review. Customer email, phone, address, names, tokens,
// and raw provider payloads are never present.
var allowlist = map[string][]string{
	"OrderCreated": {
		"id", "user_id", "status", "subtotal_minor", "delivery_fee_minor",
		"tax_minor", "total_minor", "currency", "item_count", "created_at",
	},
	"OrderPaid":          {"order_id", "payment_id", "total_minor"},
	"OrderStatusChanged": {"order_id", "from", "to", "actor", "reason", "occurred_at"},
	"PaymentOrphaned":    {"payment_id", "order_id", "amount"},
	"RefundIssued":       {"refund_id", "order_id", "payment_id", "amount_minor", "currency", "full"},
	"RefundFailed":       {"refund_id", "order_id", "payment_id", "reason"},
	"ProductUpserted":    {"id", "sku", "name", "category_id", "price", "tax_class", "etims_item_code", "is_active", "version", "created_at", "updated_at"},
	"ProductDeactivated": {},
}

func (h *DataSyncHandler) Handle(ctx context.Context, event domain.OutboxEvent) error {
	payload, ok, err := ProjectEvent(event)
	if err != nil {
		return err
	}
	if !ok {
		// Unknown event types are acknowledged: the contract is additive and
		// old consumers must not dead-letter a new producer.
		return nil
	}
	now := h.clock.Now()
	return h.repo.Enqueue(ctx, domain.AnalyticsEvent{
		ID:            event.ID,
		EventType:     event.EventType,
		SchemaVersion: event.EffectiveSchemaVersion(),
		AggregateType: event.AggregateType,
		AggregateID:   event.AggregateID,
		OccurredAt:    event.CreatedAt,
		Payload:       payload,
		CreatedAt:     now,
	})
}

// ProjectEvent returns the PII-minimised payload. ok is false for an event
// type outside the allowlist. Malformed JSON is an error because it indicates
// a broken producer and belongs in the DLQ, not the warehouse.
func ProjectEvent(event domain.OutboxEvent) ([]byte, bool, error) {
	fields, ok := allowlist[event.EventType]
	if !ok {
		return nil, false, nil
	}
	raw := map[string]json.RawMessage{}
	if len(event.Payload) > 0 {
		if err := json.Unmarshal(event.Payload, &raw); err != nil {
			return nil, false, fmt.Errorf("datasync: decode %s payload: %w", event.EventType, err)
		}
	}
	out := make(map[string]json.RawMessage, len(fields)+1)
	for _, name := range fields {
		if value, exists := raw[name]; exists {
			out[name] = value
		}
	}
	if event.EventType == "ProductDeactivated" {
		id, _ := json.Marshal(event.AggregateID.String())
		out["product_id"] = id
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, false, fmt.Errorf("datasync: encode %s projection: %w", event.EventType, err)
	}
	return encoded, true, nil
}
