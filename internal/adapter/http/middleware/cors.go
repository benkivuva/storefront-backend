package middleware

import (
	"net/http"
	"strconv"
)

// Headers the browser is allowed to send. Idempotency-Key is required on
// checkout, payment initiation, admin refunds, and anonymisation; traceparent
// is forwarded for distributed tracing.
const corsAllowHeaders = "Authorization, Content-Type, Idempotency-Key, " +
	"X-Idempotency-Key, X-Request-ID, X-Requested-With, traceparent"

// Headers JavaScript may read. Without these, a cross-origin frontend cannot
// see request IDs for support, rate-limit state for backoff, or Retry-After.
const corsExposeHeaders = "X-Request-ID, X-RateLimit-Limit, X-RateLimit-Remaining, Retry-After"

// CORS emits Access-Control-* headers for the exact origins in allowed.
// Preflight from an unlisted origin returns 403 and never reaches the
// handler. Vary: Origin is set so caches don't serve one origin's response
// to another.
func CORS(allowed []string, allowCredentials bool) func(http.Handler) http.Handler {
	set := make(map[string]struct{}, len(allowed))
	for _, o := range allowed {
		set[o] = struct{}{}
	}
	maxAge := strconv.Itoa(12 * 3600)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if _, ok := set[origin]; ok && origin != "" {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", origin)
				h.Set("Vary", "Origin")
				h.Set("Access-Control-Expose-Headers", corsExposeHeaders)
				if allowCredentials {
					h.Set("Access-Control-Allow-Credentials", "true")
				}
			}
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				if _, ok := set[origin]; !ok || origin == "" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", corsAllowHeaders)
				w.Header().Set("Access-Control-Max-Age", maxAge)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
