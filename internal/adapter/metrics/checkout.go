package metrics

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
)

// CheckoutMetrics exports the checkout funnel. result is a small fixed
// vocabulary; order ids never become labels.
type CheckoutMetrics struct {
	total    *prometheus.CounterVec
	oversell prometheus.Counter
	drift    prometheus.Counter
}

var (
	checkoutOnce    sync.Once
	checkoutMetrics *CheckoutMetrics
)

func NewCheckoutObserver() *CheckoutMetrics {
	checkoutOnce.Do(func() {
		m := &CheckoutMetrics{
			total: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "checkout_total",
				Help: "Checkout attempts by result",
			}, []string{"result"}),
			oversell: prometheus.NewCounter(prometheus.CounterOpts{
				Name: "checkout_oversell_rejects_total",
				Help: "Checkout attempts rejected because stock was reserved concurrently",
			}),
			drift: prometheus.NewCounter(prometheus.CounterOpts{
				Name: "inventory_drift_total",
				Help: "Inventory ledger mismatches detected by reconciliation",
			}),
		}
		for _, c := range []prometheus.Collector{m.total, m.oversell, m.drift} {
			if err := prometheus.Register(c); err != nil {
				if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
					panic(err)
				}
			}
		}
		checkoutMetrics = m
	})
	return checkoutMetrics
}

func (m *CheckoutMetrics) Checkout(result string) {
	m.total.WithLabelValues(result).Inc()
}

func (m *CheckoutMetrics) Oversell() {
	m.oversell.Inc()
}

// InventoryDrift is called by a detector when the stock ledger and the
// inventory table disagree. No detector runs in Sprint 9, so the series
// stays at zero until one does; it is defined now so the alert is stable.
func (m *CheckoutMetrics) InventoryDrift() {
	m.drift.Inc()
}
