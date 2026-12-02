package domain

import (
	"context"
	"time"
)

// AnalyticsEvent is one PII-minimised outbox event waiting to be loaded into
// the warehouse. It is written by the datasync consumer and read by the
// loader; neither path is on the checkout critical path.
type AnalyticsEvent struct {
	ID            ID
	EventType     string
	SchemaVersion int
	AggregateType string
	AggregateID   ID
	OccurredAt    time.Time
	Payload       []byte
	LoadedAt      time.Time
	DeadAt        time.Time
	LoadBatchID   ID
	Attempts      int
	NextAttemptAt time.Time
	LastError     string
	CreatedAt     time.Time
}

// AnalyticsEventRepository is the durable Postgres spool. Enqueue is
// idempotent on event_id; ClaimBatch leases rows so two loaders never load the
// same batch.
type AnalyticsEventRepository interface {
	Enqueue(ctx context.Context, e AnalyticsEvent) error
	ClaimBatch(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]AnalyticsEvent, error)
	MarkLoaded(ctx context.Context, ids []ID, at time.Time) error
	MarkFailed(ctx context.Context, e AnalyticsEvent, at, next time.Time, dead bool, reason string) error
	ResetDead(ctx context.Context, from, to time.Time) (int64, error)
	OldestPending(ctx context.Context) (time.Time, error)
	CountPending(ctx context.Context) (int64, error)
	DeleteLoadedBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// LoadResult reports what one warehouse load job did. Bytes is used for cost
// metrics.
type LoadResult struct {
	JobID string
	Bytes int64
	Rows  int
}

// AnalyticsLoader writes a batch of spooled events to the warehouse. It is
// implemented by the BigQuery adapter and by an in-memory mock.
type AnalyticsLoader interface {
	Load(ctx context.Context, batch []AnalyticsEvent) (LoadResult, error)
}

// AnalyticsWindow is a validated query window. Range is one of the allowed
// values; Start and End are UTC dates used for the partition predicate.
type AnalyticsWindow struct {
	Range    string
	Start    time.Time
	End      time.Time
	Currency string
}

// ValidAnalyticsRanges is the only set of ranges the API accepts. It keeps
// partition scans bounded and cost predictable.
var ValidAnalyticsRanges = []string{"1d", "7d", "30d", "90d"}

// AnalyticsRangeDays maps a validated range to its day span.
func AnalyticsRangeDays(r string) (int, bool) {
	switch r {
	case "1d":
		return 1, true
	case "7d":
		return 7, true
	case "30d":
		return 30, true
	case "90d":
		return 90, true
	default:
		return 0, false
	}
}

type SalesPoint struct {
	Date         time.Time `json:"date"`
	OrdersCount  int64     `json:"orders_count"`
	GrossMinor   int64     `json:"gross_minor"`
	TaxMinor     int64     `json:"tax_minor"`
	RefundsMinor int64     `json:"refunds_minor"`
	NetMinor     int64     `json:"net_minor"`
	Currency     string    `json:"currency"`
}

type TopCustomer struct {
	UserID      string `json:"user_id"`
	OrdersCount int64  `json:"orders_count"`
	GrossMinor  int64  `json:"gross_minor"`
	Currency    string `json:"currency"`
}

type TopProduct struct {
	ProductID  string `json:"product_id"`
	SKU        string `json:"sku"`
	Name       string `json:"name"`
	Units      int64  `json:"units"`
	GrossMinor int64  `json:"gross_minor"`
	Currency   string `json:"currency"`
}

// AnalyticsReader is the read side of the warehouse. Implementations only
// query marts and always apply a partition predicate.
type AnalyticsReader interface {
	Sales(ctx context.Context, w AnalyticsWindow) ([]SalesPoint, error)
	TopCustomers(ctx context.Context, w AnalyticsWindow, limit int) ([]TopCustomer, error)
	TopProducts(ctx context.Context, w AnalyticsWindow, limit int) ([]TopProduct, error)
	DataAsOf(ctx context.Context) (time.Time, error)
}

// Result envelope types carry the safety metadata every analytics response
// exposes: the window, the warehouse watermark, generation time, and whether
// Redis served the response.
type SalesResult struct {
	Range       string       `json:"range"`
	Currency    string       `json:"currency"`
	DataAsOf    time.Time    `json:"data_as_of"`
	GeneratedAt time.Time    `json:"generated_at"`
	Cached      bool         `json:"cached"`
	Points      []SalesPoint `json:"points"`
}

type TopCustomersResult struct {
	Range       string        `json:"range"`
	Currency    string        `json:"currency"`
	Limit       int           `json:"limit"`
	DataAsOf    time.Time     `json:"data_as_of"`
	GeneratedAt time.Time     `json:"generated_at"`
	Cached      bool          `json:"cached"`
	Customers   []TopCustomer `json:"customers"`
}

type TopProductsResult struct {
	Range       string       `json:"range"`
	Currency    string       `json:"currency"`
	Limit       int          `json:"limit"`
	DataAsOf    time.Time    `json:"data_as_of"`
	GeneratedAt time.Time    `json:"generated_at"`
	Cached      bool         `json:"cached"`
	Products    []TopProduct `json:"products"`
}
