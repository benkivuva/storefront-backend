package middleware

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/benkivuva/storefront-backend/internal/adapter/metrics"
)

// HTTPMetrics records RED metrics for every public request. It must run
// outside the route handlers so it can read chi's resolved route pattern
// after the handler returns. Raw paths are never used as labels.
func HTTPMetrics() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m := metrics.HTTP()
			m.IncInFlight()
			defer m.DecInFlight()

			rec := &metricsResponseWriter{ResponseWriter: w, status: http.StatusOK}
			start := time.Now()
			next.ServeHTTP(rec, r)

			route := RoutePattern(r)
			m.Observe(r.Method, route, metrics.StatusClass(rec.status),
				time.Since(start).Seconds(), rec.bytes)
		})
	}
}

// RoutePattern returns the chi route template for a request, or "unmatched"
// when no route matched. It is exported so tests and other middleware can
// share the same collapse rule.
func RoutePattern(r *http.Request) string {
	rc := chi.RouteContext(r.Context())
	if rc == nil {
		return "unmatched"
	}
	pattern := rc.RoutePattern()
	if pattern == "" || pattern == "/*" {
		return "unmatched"
	}
	return pattern
}

type metricsResponseWriter struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (w *metricsResponseWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *metricsResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer without
// this middleware having to implement every optional interface.
func (w *metricsResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
