package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// RetentionMetrics is the observer for the nightly cleanup job.
type RetentionMetrics struct {
	deleted     *prometheus.CounterVec
	failures    *prometheus.CounterVec
	lastSuccess prometheus.Gauge
}

var (
	retentionOnce    sync.Once
	retentionMetrics *RetentionMetrics
)

func NewRetentionObserver() *RetentionMetrics {
	retentionOnce.Do(func() {
		m := &RetentionMetrics{
			deleted: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "retention_deleted_total",
				Help: "Rows deleted by retention by table",
			}, []string{"table"}),
			failures: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "retention_failures_total",
				Help: "Retention job failures by table",
			}, []string{"table"}),
			lastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "retention_last_success_timestamp",
				Help: "Unix timestamp of the last successful retention run",
			}),
		}
		for _, c := range []prometheus.Collector{m.deleted, m.failures, m.lastSuccess} {
			if err := prometheus.Register(c); err != nil {
				if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
					panic(err)
				}
			}
		}
		retentionMetrics = m
	})
	return retentionMetrics
}

func (m *RetentionMetrics) Deleted(table string, rows int64) {
	if rows > 0 {
		m.deleted.WithLabelValues(table).Add(float64(rows))
	}
}

func (m *RetentionMetrics) Failed(table string) {
	m.failures.WithLabelValues(table).Inc()
}

func (m *RetentionMetrics) Success(at time.Time) {
	m.lastSuccess.Set(float64(at.Unix()))
}
