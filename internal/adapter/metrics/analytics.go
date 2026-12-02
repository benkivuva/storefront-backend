package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/service"
)

// AnalyticsMetrics implements the datasync loader and analytics query
// observers. One singleton keeps the API and worker processes from
// registering the same collector twice.
type AnalyticsMetrics struct {
	datasyncEvents    *prometheus.CounterVec
	datasyncBatchSize prometheus.Histogram
	datasyncBatchTime prometheus.Histogram
	datasyncLag       prometheus.Gauge
	datasyncFailures  prometheus.Counter
	datasyncUnloaded  prometheus.Gauge

	queryTotal    *prometheus.CounterVec
	queryDuration *prometheus.HistogramVec
	bytesBilled   *prometheus.CounterVec
	cacheHits     *prometheus.CounterVec
	circuitState  *prometheus.GaugeVec
	dataAge       prometheus.Gauge
}

var (
	analyticsOnce    sync.Once
	analyticsMetrics *AnalyticsMetrics
)

func NewAnalyticsObserver() *AnalyticsMetrics {
	analyticsOnce.Do(func() {
		m := &AnalyticsMetrics{
			datasyncEvents: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "datasync_events_total",
				Help: "Events spooled or loaded by type",
			}, []string{"event_type", "outcome"}),
			datasyncBatchSize: prometheus.NewHistogram(prometheus.HistogramOpts{
				Name: "datasync_batch_size", Help: "Rows per load batch",
				Buckets: []float64{1, 10, 50, 100, 250, 500, 1000},
			}),
			datasyncBatchTime: prometheus.NewHistogram(prometheus.HistogramOpts{
				Name: "datasync_batch_duration_seconds", Help: "Warehouse load duration",
				Buckets: prometheus.DefBuckets,
			}),
			datasyncLag: prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "datasync_lag_seconds", Help: "Age of the oldest unloaded spool row",
			}),
			datasyncFailures: prometheus.NewCounter(prometheus.CounterOpts{
				Name: "datasync_load_failures_total", Help: "Failed warehouse load attempts",
			}),
			datasyncUnloaded: prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "datasync_unloaded_events", Help: "Rows waiting to be loaded",
			}),
			queryTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "analytics_query_total", Help: "Analytics queries by endpoint and outcome",
			}, []string{"endpoint", "outcome"}),
			queryDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
				Name: "analytics_query_duration_seconds", Help: "Analytics query duration",
				Buckets: prometheus.DefBuckets,
			}, []string{"endpoint"}),
			bytesBilled: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "analytics_bytes_billed_total", Help: "Bytes billed by analytics queries",
			}, []string{"endpoint"}),
			cacheHits: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "analytics_cache_hits_total", Help: "Analytics result cache hits",
			}, []string{"endpoint"}),
			circuitState: prometheus.NewGaugeVec(prometheus.GaugeOpts{
				Name: "analytics_circuit_state", Help: "Circuit breaker state: 0 closed, 1 half-open, 2 open",
			}, []string{"endpoint"}),
			dataAge: prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "analytics_data_age_seconds", Help: "Age of data_as_of",
			}),
		}
		for _, c := range []prometheus.Collector{
			m.datasyncEvents, m.datasyncBatchSize, m.datasyncBatchTime, m.datasyncLag,
			m.datasyncFailures, m.datasyncUnloaded, m.queryTotal, m.queryDuration,
			m.bytesBilled, m.cacheHits, m.circuitState, m.dataAge,
		} {
			if err := prometheus.Register(c); err != nil {
				if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
					panic(err)
				}
			}
		}
		analyticsMetrics = m
	})
	return analyticsMetrics
}

func (m *AnalyticsMetrics) Batch(size int, d time.Duration, result domain.LoadResult, err error) {
	m.datasyncBatchSize.Observe(float64(size))
	m.datasyncBatchTime.Observe(d.Seconds())
	if err != nil {
		m.datasyncFailures.Inc()
	}
}

func (m *AnalyticsMetrics) Backlog(count int64, oldest time.Time) {
	m.datasyncUnloaded.Set(float64(count))
	if oldest.IsZero() {
		m.datasyncLag.Set(0)
		return
	}
	m.datasyncLag.Set(time.Since(oldest).Seconds())
}

// Query records one analytics read. state maps the breaker to the gauge.
func (m *AnalyticsMetrics) Query(endpoint, outcome string, d time.Duration, bytes int64) {
	m.queryTotal.WithLabelValues(endpoint, outcome).Inc()
	m.queryDuration.WithLabelValues(endpoint).Observe(d.Seconds())
	if bytes > 0 {
		m.bytesBilled.WithLabelValues(endpoint).Add(float64(bytes))
	}
}

func (m *AnalyticsMetrics) CacheHit(endpoint string) {
	m.cacheHits.WithLabelValues(endpoint).Inc()
}

func (m *AnalyticsMetrics) Circuit(endpoint string, state int) {
	m.circuitState.WithLabelValues(endpoint).Set(float64(state))
}

func (m *AnalyticsMetrics) DataAsOf(at time.Time) {
	if at.IsZero() {
		return
	}
	m.dataAge.Set(time.Since(at).Seconds())
}

var _ service.DataSyncObserver = (*AnalyticsMetrics)(nil)
