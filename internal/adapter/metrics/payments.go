package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/service"
)

// PaymentMetrics implements service.PaymentObserver and service.RefundObserver.
// It is a process-wide singleton so multiple services share one registry entry.
type PaymentMetrics struct {
	initiated         *prometheus.CounterVec
	webhooks          *prometheus.CounterVec
	webhookDuration   *prometheus.HistogramVec
	signatureFailures *prometheus.CounterVec
	reconciled        *prometheus.CounterVec
	refunds           *prometheus.CounterVec

	reconciliationLag      *prometheus.GaugeVec
	reconciliationStuck    *prometheus.GaugeVec
	reconciliationDrift    *prometheus.GaugeVec
	reconciliationLastPass *prometheus.GaugeVec
}

var (
	paymentOnce    sync.Once
	paymentMetrics *PaymentMetrics
)

func NewPaymentObserver() *PaymentMetrics {
	paymentOnce.Do(func() {
		m := &PaymentMetrics{
			initiated: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "payment_initiated_total",
				Help: "Payment initiations by provider, method, and outcome",
			}, []string{"provider", "method", "outcome"}),
			webhooks: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "payment_webhooks_total",
				Help: "Webhook deliveries by provider and outcome",
			}, []string{"provider", "outcome"}),
			webhookDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
				Name:    "payment_webhook_duration_seconds",
				Help:    "Webhook processing duration",
				Buckets: prometheus.DefBuckets,
			}, []string{"provider"}),
			signatureFailures: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "payment_webhook_signature_failures_total",
				Help: "Webhooks rejected for an invalid signature or token",
			}, []string{"provider"}),
			reconciled: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "payment_reconciled_total",
				Help: "Reconciler outcomes by provider",
			}, []string{"provider", "outcome"}),
			refunds: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "refund_total",
				Help: "Refund attempts by provider and outcome",
			}, []string{"provider", "outcome"}),
			reconciliationLag: prometheus.NewGaugeVec(prometheus.GaugeOpts{
				Name: "payment_reconciliation_lag_seconds",
				Help: "Age of the oldest payment considered by the last reconciler sweep",
			}, []string{"provider"}),
			reconciliationStuck: prometheus.NewGaugeVec(prometheus.GaugeOpts{
				Name: "payment_reconciliation_stuck_total",
				Help: "Payments still pending after the last reconciler sweep",
			}, []string{"provider"}),
			reconciliationDrift: prometheus.NewGaugeVec(prometheus.GaugeOpts{
				Name: "payment_reconciliation_drift_minor",
				Help: "Captured funds not attached to an order, in minor units",
			}, []string{"provider"}),
			reconciliationLastPass: prometheus.NewGaugeVec(prometheus.GaugeOpts{
				Name: "payment_reconciliation_last_success_timestamp",
				Help: "Unix timestamp of the last successful reconciler sweep",
			}, []string{"provider"}),
		}
		for _, c := range []prometheus.Collector{
			m.initiated, m.webhooks, m.webhookDuration,
			m.signatureFailures, m.reconciled, m.refunds,
			m.reconciliationLag, m.reconciliationStuck,
			m.reconciliationDrift, m.reconciliationLastPass,
		} {
			if err := prometheus.Register(c); err != nil {
				if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
					panic(err)
				}
			}
		}
		paymentMetrics = m
	})
	return paymentMetrics
}

func (m *PaymentMetrics) PaymentInitiated(provider string, method domain.PaymentMethod, outcome string) {
	m.initiated.WithLabelValues(provider, string(method), outcome).Inc()
}

func (m *PaymentMetrics) PaymentWebhook(provider, outcome string, d time.Duration) {
	m.webhooks.WithLabelValues(provider, outcome).Inc()
	m.webhookDuration.WithLabelValues(provider).Observe(d.Seconds())
}

func (m *PaymentMetrics) PaymentSignatureFailure(provider string) {
	m.signatureFailures.WithLabelValues(provider).Inc()
}

func (m *PaymentMetrics) PaymentReconciled(provider, outcome string) {
	m.reconciled.WithLabelValues(provider, outcome).Inc()
}

func (m *PaymentMetrics) Refund(provider, outcome string) {
	m.refunds.WithLabelValues(provider, outcome).Inc()
}

func (m *PaymentMetrics) PaymentReconciliation(snap service.ReconciliationSnapshot) {
	m.reconciliationLag.WithLabelValues(snap.Provider).Set(snap.Lag.Seconds())
	m.reconciliationStuck.WithLabelValues(snap.Provider).Set(float64(snap.Pending))
	m.reconciliationDrift.WithLabelValues(snap.Provider).Set(float64(snap.DriftMinor))
	m.reconciliationLastPass.WithLabelValues(snap.Provider).Set(float64(snap.At.Unix()))
}
