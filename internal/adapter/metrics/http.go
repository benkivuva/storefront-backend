package metrics

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
)

// HTTPMetrics owns the request-level RED series. Labels are deliberately
// bounded: the route label is the chi template, never the raw URL, and the
// status label is the class (2xx/3xx/4xx/5xx), not every code.
type HTTPMetrics struct {
	requests      *prometheus.CounterVec
	duration      *prometheus.HistogramVec
	inFlight      prometheus.Gauge
	responseBytes *prometheus.CounterVec
}

var (
	httpOnce    sync.Once
	httpMetrics *HTTPMetrics
)

// HTTP returns the process-wide HTTP collector. Every router shares it so a
// test or a second server cannot register the same series twice.
func HTTP() *HTTPMetrics {
	httpOnce.Do(func() {
		m := &HTTPMetrics{
			requests: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "http_requests_total",
				Help: "HTTP requests by templated route, method, and status class",
			}, []string{"method", "route", "status"}),
			duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
				Name:    "http_request_duration_seconds",
				Help:    "HTTP request duration by templated route and method",
				Buckets: prometheus.DefBuckets,
			}, []string{"method", "route"}),
			inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "http_requests_in_flight",
				Help: "HTTP requests currently being served",
			}),
			responseBytes: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "http_response_size_bytes_total",
				Help: "Response body bytes written by templated route and method",
			}, []string{"method", "route"}),
		}
		for _, c := range []prometheus.Collector{
			m.requests, m.duration, m.inFlight, m.responseBytes,
		} {
			if err := prometheus.Register(c); err != nil {
				if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
					panic(err)
				}
			}
		}
		httpMetrics = m
	})
	return httpMetrics
}

// IncInFlight and DecInFlight bracket a request. They are separate calls so
// the middleware can defer the decrement before invoking the handler.
func (m *HTTPMetrics) IncInFlight() { m.inFlight.Inc() }
func (m *HTTPMetrics) DecInFlight() { m.inFlight.Dec() }

// Observe records one completed request.
func (m *HTTPMetrics) Observe(method, route, statusClass string, seconds float64, bytes int64) {
	m.requests.WithLabelValues(method, route, statusClass).Inc()
	m.duration.WithLabelValues(method, route).Observe(seconds)
	if bytes > 0 {
		m.responseBytes.WithLabelValues(method, route).Add(float64(bytes))
	}
}

// StatusClass maps an HTTP status to a bounded label value.
func StatusClass(code int) string {
	switch {
	case code >= 500:
		return "5xx"
	case code >= 400:
		return "4xx"
	case code >= 300:
		return "3xx"
	case code >= 200:
		return "2xx"
	default:
		return "1xx"
	}
}
