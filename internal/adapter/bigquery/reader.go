package bigquery

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"cloud.google.com/go/bigquery"
	"google.golang.org/api/iterator"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

var identPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// ReaderConfig selects the read-only marts dataset. The API service account is
// expected to have dataViewer on this dataset and jobUser on the project.
type ReaderConfig struct {
	Project        string
	Dataset        string
	Location       string
	MaxBytesBilled int64
	Client         *bigquery.Client
}

// Reader queries marts only. It never reads raw and never writes.
type Reader struct {
	client         *bigquery.Client
	project        string
	dataset        string
	location       string
	maxBytesBilled int64
}

func NewReader(ctx context.Context, cfg ReaderConfig) (*Reader, error) {
	if cfg.Project == "" {
		return nil, fmt.Errorf("bigquery reader: project required")
	}
	if cfg.Dataset == "" {
		return nil, fmt.Errorf("bigquery reader: marts dataset required")
	}
	if !identPattern.MatchString(cfg.Dataset) {
		return nil, fmt.Errorf("bigquery reader: invalid dataset %q", cfg.Dataset)
	}
	client := cfg.Client
	if client == nil {
		var err error
		client, err = bigquery.NewClient(ctx, cfg.Project)
		if err != nil {
			return nil, fmt.Errorf("bigquery reader client: %w", err)
		}
	}
	return &Reader{
		client: client, project: cfg.Project, dataset: cfg.Dataset,
		location: cfg.Location, maxBytesBilled: cfg.MaxBytesBilled,
	}, nil
}

func (r *Reader) table(name string) string {
	return fmt.Sprintf("`%s.%s.%s`", r.project, r.dataset, name)
}

// SalesSQL is exported for the contract test so the partition predicate and
// parameter names cannot drift from the reader.
func (r *Reader) SalesSQL() string {
	return `SELECT metric_date, orders_count, gross_minor, tax_minor, refunds_minor, net_minor, currency
FROM ` + r.table("metrics_daily") + `
WHERE metric_date >= DATE(@start_date) AND metric_date <= DATE(@end_date)
  AND currency = @currency
ORDER BY metric_date ASC`
}

func (r *Reader) TopCustomersSQL() string {
	return `SELECT CAST(user_id AS STRING) AS user_id, COUNT(*) AS orders_count,
       SUM(total_minor) AS gross_minor, ANY_VALUE(currency) AS currency
FROM ` + r.table("fct_orders") + `
WHERE DATE(created_at) >= DATE(@start_date) AND DATE(created_at) <= DATE(@end_date)
  AND currency = @currency
  AND status NOT IN ('CANCELLED', 'PENDING_PAYMENT', 'EXPIRED')
GROUP BY user_id
ORDER BY gross_minor DESC, user_id ASC
LIMIT @row_limit`
}

func (r *Reader) TopProductsSQL() string {
	return `SELECT CAST(i.product_id AS STRING) AS product_id, i.sku,
       COALESCE(ANY_VALUE(p.name), '') AS product_name,
       SUM(i.quantity) AS units, SUM(i.line_gross_minor) AS gross_minor,
       ANY_VALUE(o.currency) AS currency
FROM ` + r.table("fct_order_items") + ` AS i
JOIN ` + r.table("fct_orders") + ` AS o ON o.order_id = i.order_id
LEFT JOIN ` + r.table("dim_products") + ` AS p ON p.product_id = i.product_id
WHERE DATE(o.created_at) >= DATE(@start_date) AND DATE(o.created_at) <= DATE(@end_date)
  AND o.currency = @currency
  AND o.status NOT IN ('CANCELLED', 'PENDING_PAYMENT', 'EXPIRED')
GROUP BY i.product_id, i.sku
ORDER BY units DESC, gross_minor DESC
LIMIT @row_limit`
}

func (r *Reader) DataAsOfSQL() string {
	return `SELECT MAX(metric_date) AS data_as_of FROM ` + r.table("metrics_daily")
}

func (r *Reader) query(sql string, params ...bigquery.QueryParameter) *bigquery.Query {
	q := r.client.Query(sql)
	q.DefaultProjectID = r.project
	q.DefaultDatasetID = r.dataset
	q.Location = r.location
	q.UseLegacySQL = false
	q.MaxBytesBilled = r.maxBytesBilled
	q.Parameters = params
	return q
}

func (r *Reader) Sales(ctx context.Context, w domain.AnalyticsWindow) ([]domain.SalesPoint, error) {
	it, err := r.query(r.SalesSQL(),
		bigquery.QueryParameter{Name: "start_date", Value: w.Start},
		bigquery.QueryParameter{Name: "end_date", Value: w.End},
		bigquery.QueryParameter{Name: "currency", Value: w.Currency},
	).Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("bigquery sales: %w", err)
	}
	var out []domain.SalesPoint
	for {
		var row struct {
			MetricDate   time.Time `bigquery:"metric_date"`
			OrdersCount  int64     `bigquery:"orders_count"`
			GrossMinor   int64     `bigquery:"gross_minor"`
			TaxMinor     int64     `bigquery:"tax_minor"`
			RefundsMinor int64     `bigquery:"refunds_minor"`
			NetMinor     int64     `bigquery:"net_minor"`
			Currency     string    `bigquery:"currency"`
		}
		if err := it.Next(&row); err == iterator.Done {
			break
		} else if err != nil {
			return nil, fmt.Errorf("bigquery sales row: %w", err)
		}
		out = append(out, domain.SalesPoint{
			Date: row.MetricDate, OrdersCount: row.OrdersCount, GrossMinor: row.GrossMinor,
			TaxMinor: row.TaxMinor, RefundsMinor: row.RefundsMinor, NetMinor: row.NetMinor,
			Currency: row.Currency,
		})
	}
	return out, nil
}

func (r *Reader) TopCustomers(ctx context.Context, w domain.AnalyticsWindow, limit int) ([]domain.TopCustomer, error) {
	it, err := r.query(r.TopCustomersSQL(),
		bigquery.QueryParameter{Name: "start_date", Value: w.Start},
		bigquery.QueryParameter{Name: "end_date", Value: w.End},
		bigquery.QueryParameter{Name: "currency", Value: w.Currency},
		bigquery.QueryParameter{Name: "row_limit", Value: limit},
	).Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("bigquery top customers: %w", err)
	}
	var out []domain.TopCustomer
	for {
		var row struct {
			UserID      string `bigquery:"user_id"`
			OrdersCount int64  `bigquery:"orders_count"`
			GrossMinor  int64  `bigquery:"gross_minor"`
			Currency    string `bigquery:"currency"`
		}
		if err := it.Next(&row); err == iterator.Done {
			break
		} else if err != nil {
			return nil, fmt.Errorf("bigquery top customers row: %w", err)
		}
		out = append(out, domain.TopCustomer{
			UserID: row.UserID, OrdersCount: row.OrdersCount,
			GrossMinor: row.GrossMinor, Currency: row.Currency,
		})
	}
	return out, nil
}

func (r *Reader) TopProducts(ctx context.Context, w domain.AnalyticsWindow, limit int) ([]domain.TopProduct, error) {
	it, err := r.query(r.TopProductsSQL(),
		bigquery.QueryParameter{Name: "start_date", Value: w.Start},
		bigquery.QueryParameter{Name: "end_date", Value: w.End},
		bigquery.QueryParameter{Name: "currency", Value: w.Currency},
		bigquery.QueryParameter{Name: "row_limit", Value: limit},
	).Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("bigquery top products: %w", err)
	}
	var out []domain.TopProduct
	for {
		var row struct {
			ProductID   string `bigquery:"product_id"`
			SKU         string `bigquery:"sku"`
			ProductName string `bigquery:"product_name"`
			Units       int64  `bigquery:"units"`
			GrossMinor  int64  `bigquery:"gross_minor"`
			Currency    string `bigquery:"currency"`
		}
		if err := it.Next(&row); err == iterator.Done {
			break
		} else if err != nil {
			return nil, fmt.Errorf("bigquery top products row: %w", err)
		}
		out = append(out, domain.TopProduct{
			ProductID: row.ProductID, SKU: row.SKU, Name: row.ProductName,
			Units: row.Units, GrossMinor: row.GrossMinor, Currency: row.Currency,
		})
	}
	return out, nil
}

func (r *Reader) DataAsOf(ctx context.Context) (time.Time, error) {
	it, err := r.query(r.DataAsOfSQL()).Read(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("bigquery data as of: %w", err)
	}
	var row struct {
		DataAsOf *time.Time `bigquery:"data_as_of"`
	}
	if err := it.Next(&row); err == iterator.Done {
		return time.Time{}, nil
	} else if err != nil {
		return time.Time{}, fmt.Errorf("bigquery data as of row: %w", err)
	}
	if row.DataAsOf == nil {
		return time.Time{}, nil
	}
	return *row.DataAsOf, nil
}

// SQLHasPartitionPredicate is a guard used by tests. It asserts the statement
// constrains the date column rather than scanning the whole table.
func SQLHasPartitionPredicate(sql string) bool {
	upper := strings.ToUpper(sql)
	return strings.Contains(upper, "DATE(@START_DATE)") && strings.Contains(upper, "DATE(@END_DATE)")
}

var _ domain.AnalyticsReader = (*Reader)(nil)
