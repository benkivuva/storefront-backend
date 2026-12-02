package bigquery

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"cloud.google.com/go/bigquery"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

const (
	rawTableName = "storefront_events"
	// maxLoadBatch bounds a single job so a bad batch cannot run for minutes.
	maxLoadBatch = 10_000
)

// LoaderConfig selects the warehouse destination and create policy.
type LoaderConfig struct {
	Project  string
	Dataset  string
	Location string
	Mode     string // sandbox creates the table if missing; live never does
	Client   *bigquery.Client
}

// Loader writes NDJSON to raw.storefront_events with an explicit schema. It
// never reads marts and never inspects event semantics beyond the envelope.
type Loader struct {
	client  *bigquery.Client
	dataset string
	mode    string
	now     func() time.Time
}

func NewLoader(ctx context.Context, cfg LoaderConfig) (*Loader, error) {
	if cfg.Project == "" {
		return nil, fmt.Errorf("bigquery: project required")
	}
	if cfg.Dataset == "" {
		return nil, fmt.Errorf("bigquery: raw dataset required")
	}
	client := cfg.Client
	if client == nil {
		var err error
		client, err = bigquery.NewClient(ctx, cfg.Project)
		if err != nil {
			return nil, fmt.Errorf("bigquery client: %w", err)
		}
	}
	return &Loader{client: client, dataset: cfg.Dataset, mode: cfg.Mode, now: time.Now}, nil
}

// rawSchema is the contract with the data platform. Changes are additive and
// must be recorded in docs/analytics/bigquery-setup.md.
func rawSchema() bigquery.Schema {
	return bigquery.Schema{
		{Name: "event_id", Type: bigquery.StringFieldType, Required: true},
		{Name: "event_type", Type: bigquery.StringFieldType, Required: true},
		{Name: "schema_version", Type: bigquery.IntegerFieldType, Required: true},
		{Name: "aggregate_type", Type: bigquery.StringFieldType, Required: true},
		{Name: "aggregate_id", Type: bigquery.StringFieldType, Required: true},
		{Name: "occurred_at", Type: bigquery.TimestampFieldType, Required: true},
		{Name: "payload", Type: bigquery.JSONFieldType},
		{Name: "loaded_at", Type: bigquery.TimestampFieldType},
	}
}

type rawRow struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	SchemaVersion int             `json:"schema_version"`
	AggregateType string          `json:"aggregate_type"`
	AggregateID   string          `json:"aggregate_id"`
	OccurredAt    string          `json:"occurred_at"`
	Payload       json.RawMessage `json:"payload"`
	LoadedAt      string          `json:"loaded_at"`
}

// BuildNDJSON renders a batch exactly as the loader submits it. The contract
// test uses this function so the JSONL shape cannot drift from the loader.
func BuildNDJSON(batch []domain.AnalyticsEvent, loadedAt time.Time) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, e := range batch {
		payload := e.Payload
		if len(payload) == 0 {
			payload = json.RawMessage(`{}`)
		}
		row := rawRow{
			EventID:       e.ID.String(),
			EventType:     e.EventType,
			SchemaVersion: e.SchemaVersion,
			AggregateType: e.AggregateType,
			AggregateID:   e.AggregateID.String(),
			OccurredAt:    e.OccurredAt.UTC().Format(time.RFC3339Nano),
			Payload:       payload,
			LoadedAt:      loadedAt.UTC().Format(time.RFC3339Nano),
		}
		if err := enc.Encode(row); err != nil {
			return nil, fmt.Errorf("bigquery: encode row: %w", err)
		}
	}
	return buf.Bytes(), nil
}

func (l *Loader) Load(ctx context.Context, batch []domain.AnalyticsEvent) (domain.LoadResult, error) {
	if len(batch) == 0 {
		return domain.LoadResult{}, nil
	}
	if len(batch) > maxLoadBatch {
		return domain.LoadResult{}, fmt.Errorf("bigquery: batch of %d exceeds %d", len(batch), maxLoadBatch)
	}
	loadedAt := l.now().UTC()
	ndjson, err := BuildNDJSON(batch, loadedAt)
	if err != nil {
		return domain.LoadResult{}, err
	}

	source := bigquery.NewReaderSource(bytes.NewReader(ndjson))
	source.SourceFormat = bigquery.JSON
	source.Schema = rawSchema()

	table := l.client.Dataset(l.dataset).Table(rawTableName)
	loader := table.LoaderFrom(source)
	loader.WriteDisposition = bigquery.WriteAppend
	if l.mode == "live" {
		loader.CreateDisposition = bigquery.CreateNever
	} else {
		loader.CreateDisposition = bigquery.CreateIfNeeded
	}
	loader.TimePartitioning = &bigquery.TimePartitioning{
		Field: "occurred_at",
	}
	loader.Clustering = &bigquery.Clustering{Fields: []string{"event_type"}}

	job, err := loader.Run(ctx)
	if err != nil {
		return domain.LoadResult{}, fmt.Errorf("bigquery load run: %w", err)
	}
	status, err := job.Wait(ctx)
	if err != nil {
		return domain.LoadResult{JobID: job.ID()}, fmt.Errorf("bigquery load wait: %w", err)
	}
	if status.Err() != nil {
		return domain.LoadResult{JobID: job.ID()}, fmt.Errorf("bigquery load: %w", status.Err())
	}

	result := domain.LoadResult{JobID: job.ID(), Rows: len(batch)}
	if stats, ok := status.Statistics.Details.(*bigquery.LoadStatistics); ok {
		result.Bytes = stats.OutputBytes
	}
	return result, nil
}
