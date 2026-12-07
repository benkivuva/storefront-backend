package httpsrv

import (
	"bytes"
	"net/http"
	"net/netip"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/benkivuva/storefront-backend/api"
	"github.com/benkivuva/storefront-backend/internal/adapter/http/dto"
	"github.com/benkivuva/storefront-backend/internal/adapter/http/handlers"
	"github.com/benkivuva/storefront-backend/internal/adapter/http/middleware"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

const (
	authBodyLimit    = 64 << 10
	webhookBodyLimit = 64 << 10
	defaultBodyLimit = 1 << 20
)

type RouterConfig struct {
	AuthHandler        *handlers.AuthHandler
	MeHandler          *handlers.MeHandler
	CatalogHandler     *handlers.CatalogHandler
	CartHandler        *handlers.CartHandler
	CheckoutHandler    *handlers.CheckoutHandler
	OrderHandler       *handlers.OrderHandler
	PaymentHandler     *handlers.PaymentHandler
	RefundHandler      *handlers.RefundHandler
	ReconcileHandler   *handlers.ReconciliationHandler
	TaxInvoiceHandler  *handlers.TaxInvoiceHandler
	AnalyticsHandler   *handlers.AnalyticsHandler
	DataSubjectHandler *handlers.DataSubjectHandler
	JWTVerifier        middleware.TokenVerifier
	IdempotencyRepo    domain.IdempotencyRepository
	AuthLimiter        middleware.RateLimiter
	AuthFallback       middleware.RateLimiter
	GlobalLimiter      middleware.RateLimiter
	GlobalFallback     middleware.RateLimiter
	TrustedProxies     []netip.Prefix
	AllowedOrigins     []string
	AuthCapacity       int
	GlobalCapacity     int
	Prod               bool
}

func NewPublicRouter(cfg RouterConfig) chi.Router {
	r := chi.NewRouter()

	r.Use(middleware.RequestID())
	r.Use(middleware.HTTPMetrics())
	r.Use(middleware.Tracing())
	r.Use(middleware.SecurityHeaders(middleware.SecurityHeadersConfig{Prod: cfg.Prod}))
	r.Use(middleware.CORS(cfg.AllowedOrigins, true))
	r.Use(middleware.BodyLimit(defaultBodyLimit))

	r.Route("/api/v1/auth", func(r chi.Router) {
		r.Use(middleware.NoStore())
		r.Use(middleware.BodyLimit(authBodyLimit))
		r.Use(middleware.RateLimit(middleware.RateLimitConfig{
			Limiter:  cfg.AuthLimiter,
			Fallback: cfg.AuthFallback,
			Prefix:   "rl:auth",
			Capacity: cfg.AuthCapacity,
			Key:      middleware.AccountIPKey(cfg.TrustedProxies),
		}))
		r.Post("/register", cfg.AuthHandler.Register)
		r.Post("/login", cfg.AuthHandler.Login)
		r.Group(func(r chi.Router) {
			r.Use(middleware.OriginCheck(cfg.AllowedOrigins))
			r.Post("/refresh", cfg.AuthHandler.Refresh)
			r.Post("/logout", cfg.AuthHandler.Logout)
		})
	})

	r.Route("/api/v1/me", func(r chi.Router) {
		r.Use(middleware.NoStore())
		r.Use(middleware.Auth(cfg.JWTVerifier))
		r.Use(middleware.RequireRole())
		r.Use(middleware.RateLimit(middleware.RateLimitConfig{
			Limiter:  cfg.GlobalLimiter,
			Fallback: cfg.GlobalFallback,
			Prefix:   "rl:global",
			Capacity: cfg.GlobalCapacity,
			Key:      middleware.AccountIPKey(cfg.TrustedProxies),
		}))
		r.Get("/", cfg.MeHandler.GetMe)
		r.Patch("/", cfg.MeHandler.UpdateMe)
		r.Get("/addresses", cfg.MeHandler.ListAddresses)
		r.Post("/addresses", cfg.MeHandler.CreateAddress)
		r.Get("/sessions", cfg.MeHandler.ListSessions)
		r.Delete("/sessions/{id}", cfg.MeHandler.RevokeSession)
	})

	r.Route("/api/v1/cart", func(r chi.Router) {
		r.Use(middleware.NoStore())
		r.Use(middleware.Auth(cfg.JWTVerifier))
		r.Use(middleware.RequireRole())
		r.Use(middleware.RateLimit(middleware.RateLimitConfig{
			Limiter:  cfg.GlobalLimiter,
			Fallback: cfg.GlobalFallback,
			Prefix:   "rl:cart",
			Capacity: cfg.GlobalCapacity,
			Key:      middleware.AccountIPKey(cfg.TrustedProxies),
		}))
		r.Get("/", cfg.CartHandler.GetCart)
		r.Post("/items", cfg.CartHandler.AddItem)
		r.Patch("/items/{id}", cfg.CartHandler.UpdateQuantity)
		r.Delete("/items/{id}", cfg.CartHandler.RemoveItem)
	})

	r.Route("/api/v1/checkout", func(r chi.Router) {
		r.Use(middleware.NoStore())
		r.Use(middleware.Auth(cfg.JWTVerifier))
		r.Use(middleware.RequireRole())
		r.Use(middleware.RateLimit(middleware.RateLimitConfig{
			Limiter:  cfg.GlobalLimiter,
			Fallback: cfg.GlobalFallback,
			Prefix:   "rl:checkout",
			Capacity: cfg.GlobalCapacity,
			Key:      middleware.AccountIPKey(cfg.TrustedProxies),
		}))
		r.Use(middleware.Idempotency(cfg.IdempotencyRepo))
		r.Post("/", cfg.CheckoutHandler.Checkout)
	})

	r.Route("/api/v1/orders", func(r chi.Router) {
		r.Use(middleware.NoStore())
		r.Use(middleware.Auth(cfg.JWTVerifier))
		r.Use(middleware.RequireRole())
		r.Use(middleware.RateLimit(middleware.RateLimitConfig{
			Limiter:  cfg.GlobalLimiter,
			Fallback: cfg.GlobalFallback,
			Prefix:   "rl:orders",
			Capacity: cfg.GlobalCapacity,
			Key:      middleware.AccountIPKey(cfg.TrustedProxies),
		}))
		r.Get("/", cfg.OrderHandler.ListOrders)
		r.Get("/{id}", cfg.OrderHandler.GetOrder)
		r.Post("/{id}/cancel", cfg.OrderHandler.CancelOrder)
		r.Get("/{id}/payments/status", cfg.PaymentHandler.GetStatus)
		r.Get("/{id}/refunds", cfg.RefundHandler.ListMine)

		r.With(middleware.Idempotency(cfg.IdempotencyRepo)).
			Post("/{id}/payments", cfg.PaymentHandler.InitiatePayment)
	})

	r.Route("/api/v1/webhooks", func(r chi.Router) {
		r.Use(middleware.BodyLimit(webhookBodyLimit))
		r.Use(middleware.RateLimit(middleware.RateLimitConfig{
			Limiter:  cfg.GlobalLimiter,
			Fallback: cfg.GlobalFallback,
			Prefix:   "rl:webhook",
			Capacity: cfg.GlobalCapacity,
			Key:      middleware.IPKey(cfg.TrustedProxies),
		}))
		// /mock is a deprecated alias kept for one release. It behaves
		// exactly like /paystack but names the mock adapter explicitly.
		r.Post("/mock", cfg.PaymentHandler.HandleWebhook)
		r.Post("/{provider}", cfg.PaymentHandler.HandleWebhook)
		r.Post("/daraja/{token}/stk", cfg.PaymentHandler.HandleDarajaWebhook)
		r.Post("/daraja/{token}/reversal-result", cfg.PaymentHandler.HandleDarajaWebhook)
		r.Post("/daraja/{token}/reversal-timeout", cfg.PaymentHandler.HandleDarajaWebhook)
	})

	r.Route("/api/v1/products", func(r chi.Router) {
		r.Use(middleware.RateLimit(middleware.RateLimitConfig{
			Limiter:  cfg.GlobalLimiter,
			Fallback: cfg.GlobalFallback,
			Prefix:   "rl:catalog",
			Capacity: cfg.GlobalCapacity,
			Key:      middleware.IPKey(cfg.TrustedProxies),
		}))
		r.Get("/", cfg.CatalogHandler.ListProducts)
		r.Get("/{id}", cfg.CatalogHandler.GetProduct)
	})

	r.Route("/api/v1/categories", func(r chi.Router) {
		r.Use(middleware.RateLimit(middleware.RateLimitConfig{
			Limiter:  cfg.GlobalLimiter,
			Fallback: cfg.GlobalFallback,
			Prefix:   "rl:catalog",
			Capacity: cfg.GlobalCapacity,
			Key:      middleware.IPKey(cfg.TrustedProxies),
		}))
		r.Get("/", cfg.CatalogHandler.ListCategories)
	})

	r.Route("/api/v1/admin", func(r chi.Router) {
		r.Use(middleware.NoStore())
		r.Use(middleware.Auth(cfg.JWTVerifier))
		r.Use(middleware.RequireRole(domain.RoleAdmin))
		r.Use(middleware.RateLimit(middleware.RateLimitConfig{
			Limiter:  cfg.GlobalLimiter,
			Fallback: cfg.GlobalFallback,
			Prefix:   "rl:admin",
			Capacity: cfg.GlobalCapacity,
			Key:      middleware.AccountIPKey(cfg.TrustedProxies),
		}))
		r.Route("/products", func(r chi.Router) {
			r.Post("/", cfg.CatalogHandler.CreateProduct)
			r.Put("/{id}", cfg.CatalogHandler.UpdateProduct)
			r.Delete("/{id}", cfg.CatalogHandler.DeleteProduct)
			r.Post("/{id}/inventory", cfg.CatalogHandler.AdjustStock)
			r.Get("/low-stock", cfg.CatalogHandler.ListLowStock)
		})
		r.Get("/payments/orphaned", cfg.PaymentHandler.ListOrphaned)
		r.Route("/orders/{id}/refunds", func(r chi.Router) {
			r.Get("/", cfg.RefundHandler.ListByOrder)
			r.With(middleware.Idempotency(cfg.IdempotencyRepo)).Post("/", cfg.RefundHandler.Create)
		})
		r.Get("/reconciliation/runs", cfg.ReconcileHandler.ListRuns)
		r.Get("/orders/{id}/tax-invoice", cfg.TaxInvoiceHandler.GetByOrder)
		r.Post("/orders/{id}/tax-invoice/retry", cfg.TaxInvoiceHandler.RetryOrder)
		r.Get("/tax-invoices", cfg.TaxInvoiceHandler.List)
		r.Post("/tax-invoices/{id}/retry", cfg.TaxInvoiceHandler.Retry)
		r.Get("/analytics/sales", cfg.AnalyticsHandler.Sales)
		r.Get("/analytics/customers/top", cfg.AnalyticsHandler.TopCustomers)
		r.Get("/analytics/products/top", cfg.AnalyticsHandler.TopProducts)
		r.Get("/users/{id}/export", cfg.DataSubjectHandler.Export)
		r.With(middleware.Idempotency(cfg.IdempotencyRepo)).
			Post("/users/{id}/anonymise", cfg.DataSubjectHandler.Anonymise)
	})

	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		dto.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "not found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		dto.WriteProblem(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	})
	return r
}

func NewInternalRouter(ready *Ready) chi.Router {
	var openapiYaml, _ = api.FS.ReadFile("openapi.yaml")
	var docsHtml, _ = api.FS.ReadFile("docs.html")
	r := chi.NewRouter()
	r.Method(http.MethodGet, "/healthz", HealthHandler())
	r.Method(http.MethodGet, "/readyz", ready.Handler())
	r.Method(http.MethodGet, "/metrics", promhttp.Handler())
	r.Get("/api/v1/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "openapi.yaml", time.Now(), bytes.NewReader(openapiYaml))
	})
	r.Get("/api/v1/docs", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "docs.html", time.Now(), bytes.NewReader(docsHtml))
	})
	return r
}
