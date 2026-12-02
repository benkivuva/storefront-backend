package bigquery

import (
	"context"
	"fmt"
	"time"

	"github.com/benkivuva/storefront-backend/internal/config"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

// FromConfig selects the write adapter named by DATASYNC_MODE. Mock mode never
// touches the network. Sandbox and live mode construct a real client; sandbox
// degrades to a loader that reports the error on each attempt so the worker
// starts and the spool retains the rows.
func FromConfig(cfg *config.Config) (domain.AnalyticsLoader, error) {
	switch cfg.DataSyncMode {
	case "mock":
		return NewMockLoader(), nil
	case "sandbox", "live":
		loader, err := NewLoader(context.Background(), LoaderConfig{
			Project:  cfg.BigQueryProject,
			Dataset:  cfg.BigQueryRawDataset,
			Location: cfg.BigQueryLocation,
			Mode:     cfg.DataSyncMode,
		})
		if err != nil {
			if cfg.DataSyncMode == "sandbox" {
				return unavailableLoader{err: err}, nil
			}
			return nil, err
		}
		return loader, nil
	default:
		return nil, fmt.Errorf("datasync: unknown mode %q", cfg.DataSyncMode)
	}
}

// unavailableLoader keeps a sandbox worker alive when credentials are not yet
// present. Every load fails, so the spool grows and the backlog alert fires
// instead of rows being dropped.
type unavailableLoader struct {
	err error
}

func (u unavailableLoader) Load(context.Context, []domain.AnalyticsEvent) (domain.LoadResult, error) {
	return domain.LoadResult{}, fmt.Errorf("bigquery unavailable: %w", u.err)
}

var _ domain.AnalyticsLoader = (*Loader)(nil)
var _ domain.AnalyticsLoader = (*MockLoader)(nil)
var _ domain.AnalyticsLoader = unavailableLoader{}

// ReaderFromConfig selects the read adapter. Sandbox without credentials
// yields a reader whose calls fail, so analytics returns 503 rather than
// pretending the warehouse is empty.
func ReaderFromConfig(ctx context.Context, cfg *config.Config) (domain.AnalyticsReader, error) {
	switch cfg.AnalyticsMode {
	case "mock":
		return NewMockReader(), nil
	case "sandbox", "live":
		reader, err := NewReader(ctx, ReaderConfig{
			Project:        cfg.BigQueryProject,
			Dataset:        cfg.BigQueryMartsDataset,
			Location:       cfg.BigQueryLocation,
			MaxBytesBilled: cfg.BigQueryMaxBytesBilled,
		})
		if err != nil {
			if cfg.AnalyticsMode == "sandbox" {
				return unavailableReader{err: err}, nil
			}
			return nil, err
		}
		return reader, nil
	default:
		return nil, fmt.Errorf("analytics: unknown mode %q", cfg.AnalyticsMode)
	}
}

type unavailableReader struct {
	err error
}

func (u unavailableReader) Sales(context.Context, domain.AnalyticsWindow) ([]domain.SalesPoint, error) {
	return nil, fmt.Errorf("bigquery unavailable: %w", u.err)
}

func (u unavailableReader) TopCustomers(context.Context, domain.AnalyticsWindow, int) ([]domain.TopCustomer, error) {
	return nil, fmt.Errorf("bigquery unavailable: %w", u.err)
}

func (u unavailableReader) TopProducts(context.Context, domain.AnalyticsWindow, int) ([]domain.TopProduct, error) {
	return nil, fmt.Errorf("bigquery unavailable: %w", u.err)
}

func (u unavailableReader) DataAsOf(context.Context) (time.Time, error) {
	return time.Time{}, fmt.Errorf("bigquery unavailable: %w", u.err)
}

var _ domain.AnalyticsReader = unavailableReader{}
