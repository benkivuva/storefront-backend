package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/benkivuva/storefront-backend/internal/service"
)

// ComplianceMetrics implements service.TaxInvoiceObserver and carries the
// eTIMS backlog gauges. It is a process-wide singleton so the API and the
// worker register one collector each.
type ComplianceMetrics struct {
	invoices    *prometheus.CounterVec
	attempts    *prometheus.CounterVec
	clamped     prometheus.Counter
	backlogAge  prometheus.Gauge
	lastSuccess prometheus.Gauge
}

var (
	complianceOnce    sync.Once
	complianceMetrics *ComplianceMetrics
)

func NewComplianceObserver() *ComplianceMetrics {
	complianceOnce.Do(func() {
		m := &ComplianceMetrics{
			invoices: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "etims_invoice_total",
				Help: "eTIMS invoice outcomes by kind and status",
			}, []string{"provider", "kind", "outcome"}),
			attempts: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "etims_invoice_attempts_total",
				Help: "eTIMS provider attempts by kind and outcome",
			}, []string{"kind", "outcome"}),
			clamped: prometheus.NewCounter(prometheus.CounterOpts{
				Name: "etims_credit_clamped_total",
				Help: "Credit notes clamped to the uncredited order balance",
			}),
			backlogAge: prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "etims_backlog_age_seconds",
				Help: "Age of the oldest open eTIMS invoice",
			}),
			lastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "etims_last_success_timestamp",
				Help: "Unix timestamp of the last successfully issued invoice",
			}),
		}
		for _, c := range []prometheus.Collector{
			m.invoices, m.attempts, m.clamped, m.backlogAge, m.lastSuccess,
		} {
			if err := prometheus.Register(c); err != nil {
				if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
					panic(err)
				}
			}
		}
		complianceMetrics = m
	})
	return complianceMetrics
}

func (m *ComplianceMetrics) InvoiceAttempt(provider, kind, outcome string) {
	m.attempts.WithLabelValues(kind, outcome).Inc()
	switch outcome {
	case "issued":
		m.invoices.WithLabelValues(provider, kind, "ISSUED").Inc()
		m.lastSuccess.SetToCurrentTime()
	case "failed":
		m.invoices.WithLabelValues(provider, kind, "FAILED").Inc()
	case "paused":
		m.invoices.WithLabelValues(provider, kind, "PAUSED").Inc()
	}
}

func (m *ComplianceMetrics) CreditClamped(_ string, _ int64) {
	// The order id is intentionally not a label: it is high cardinality and
	// the caller already logs it.
	m.clamped.Inc()
}

// SetBacklog publishes the age of the oldest open invoice. A zero time means
// the queue is empty.
func (m *ComplianceMetrics) SetBacklog(oldest time.Time) {
	if oldest.IsZero() {
		m.backlogAge.Set(0)
		return
	}
	m.backlogAge.Set(time.Since(oldest).Seconds())
}

var _ service.TaxInvoiceObserver = (*ComplianceMetrics)(nil)
