package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	goredis "github.com/redis/go-redis/v9"
	_ "go.uber.org/automaxprocs"

	"github.com/benkivuva/storefront-backend/internal/adapter/bigquery"
	"github.com/benkivuva/storefront-backend/internal/adapter/etims"
	"github.com/benkivuva/storefront-backend/internal/adapter/hashingadapter"
	httpsrv "github.com/benkivuva/storefront-backend/internal/adapter/http"
	"github.com/benkivuva/storefront-backend/internal/adapter/http/handlers"
	"github.com/benkivuva/storefront-backend/internal/adapter/http/middleware"
	"github.com/benkivuva/storefront-backend/internal/adapter/metrics"
	"github.com/benkivuva/storefront-backend/internal/adapter/payments"
	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	adapterredis "github.com/benkivuva/storefront-backend/internal/adapter/redis"
	"github.com/benkivuva/storefront-backend/internal/config"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/clock"
	"github.com/benkivuva/storefront-backend/internal/pkg/hashing"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
	pkggjwt "github.com/benkivuva/storefront-backend/internal/pkg/jwt"
	"github.com/benkivuva/storefront-backend/internal/pkg/logging"
	"github.com/benkivuva/storefront-backend/internal/service"
)

func main() {
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	logger := slog.New(logging.NewJSON(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	ctx := context.Background()

	pool, err := postgres.NewPool(ctx, cfg.DatabaseURL, postgres.PoolConfig{
		MaxConns: cfg.DBMaxConns,
		MinConns: cfg.DBMinConns,
	})
	if err != nil {
		return fmt.Errorf("pgxpool: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("database ping: %w", err)
	}
	metrics.RegisterDBPool("api", pool)
	logger.Info("database connected")

	cacheClient, err := parseRedis(cfg.RedisCacheURL)
	if err != nil {
		return fmt.Errorf("redis cache: %w", err)
	}
	defer func() { _ = cacheClient.Close() }()
	if err := cacheClient.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("redis cache ping: %w", err)
	}

	streamsClient, err := parseRedis(cfg.RedisStreamsURL)
	if err != nil {
		return fmt.Errorf("redis streams: %w", err)
	}
	defer func() { _ = streamsClient.Close() }()
	if err := streamsClient.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("redis streams ping: %w", err)
	}
	logger.Info("redis connected")

	signingKey, err := cfg.ParseJWTSigningKey()
	if err != nil {
		return fmt.Errorf("jwt signing key: %w", err)
	}
	cfgPrev, err := cfg.ParseJWTPreviousKeys()
	if err != nil {
		return fmt.Errorf("jwt previous keys: %w", err)
	}
	jwtPrev := make([]pkggjwt.PreviousKey, len(cfgPrev))
	for i, p := range cfgPrev {
		jwtPrev[i] = pkggjwt.PreviousKey{KID: p.KID, Public: p.Public}
	}
	ks, err := pkggjwt.NewKeySet(cfg.JWTSigningKID, signingKey, cfg.JWTIssuer, cfg.JWTAudience, jwtPrev)
	if err != nil {
		return fmt.Errorf("jwt keyset: %w", err)
	}

	trustedProxies, err := cfg.ParseTrustedProxies()
	if err != nil {
		return fmt.Errorf("trusted proxies: %w", err)
	}
	origins, err := cfg.ParseCORSOrigins()
	if err != nil {
		return fmt.Errorf("cors origins: %w", err)
	}

	cfgSteps, err := cfg.ParseLockoutSchedule()
	if err != nil {
		return fmt.Errorf("lockout schedule: %w", err)
	}
	adapterSteps := make([]adapterredis.BackoffStep, len(cfgSteps))
	for i, s := range cfgSteps {
		adapterSteps[i] = adapterredis.BackoffStep{MinFailures: s.MinFailures, Wait: s.Wait}
	}
	lockout, err := adapterredis.NewLockoutStore(cacheClient, adapterSteps, cfg.LockoutRecordTTL)
	if err != nil {
		return fmt.Errorf("lockout store: %w", err)
	}

	authRedisLimiter, err := adapterredis.NewLimiter(cacheClient, cfg.RateLimitAuthCapacity, cfg.RateLimitAuthWindow)
	if err != nil {
		return fmt.Errorf("auth limiter: %w", err)
	}
	authMemLimiter, err := adapterredis.NewMemoryLimiter(cfg.RateLimitAuthCapacity, cfg.RateLimitAuthWindow)
	if err != nil {
		return fmt.Errorf("auth memory limiter: %w", err)
	}
	globalRedisLimiter, err := adapterredis.NewLimiter(cacheClient, cfg.RateLimitGlobalCapacity, cfg.RateLimitGlobalWindow)
	if err != nil {
		return fmt.Errorf("global limiter: %w", err)
	}
	globalMemLimiter, err := adapterredis.NewMemoryLimiter(cfg.RateLimitGlobalCapacity, cfg.RateLimitGlobalWindow)
	if err != nil {
		return fmt.Errorf("global memory limiter: %w", err)
	}

	userRepo := postgres.NewUserRepo(pool)
	refreshRepo := postgres.NewRefreshTokenRepo(pool)
	addressRepo := postgres.NewAddressRepo(pool)
	productRepo := postgres.NewProductRepo(pool)
	categoryRepo := postgres.NewCategoryRepo(pool)
	inventoryRepo := postgres.NewInventoryRepo(pool)
	outboxRepo := postgres.NewOutboxRepo(pool)
	auditLog := postgres.NewAuditLog(pool)
	cartRepo := postgres.NewCartRepo(pool, idgen.New())
	checkoutRepo := postgres.NewCheckoutRepo(pool, idgen.New())
	idemRepo := postgres.NewIdempotencyRepo(pool)
	orderRepo := postgres.NewOrderRepo(pool, idgen.New())

	// --- Sprint 7: Payments Wiring ---
	paymentRepo := postgres.NewPaymentRepo(pool)
	webhookRepo := postgres.NewWebhookRepo(pool, idgen.New())
	refundRepo := postgres.NewRefundRepo(pool)
	reconciliationRepo := postgres.NewReconciliationRepo(pool)
	paymentRegistry, err := payments.FromConfig(cfg)
	if err != nil {
		return fmt.Errorf("payment registry: %w", err)
	}
	// ---

	hasher := hashingadapter.NewHasher(hashing.DefaultParams())
	signer := middleware.NewJWTSigner(ks)
	clk := clock.New()
	gen := idgen.New()

	cache := adapterredis.NewCache(cacheClient, "storefront")
	cache.SetObserver(metrics.NewCacheObserver())

	catalogSvc := service.NewCatalogService(productRepo, categoryRepo, inventoryRepo, outboxRepo, auditLog, cache, gen, clk)
	authSvc, err := service.NewAuthService(
		userRepo, refreshRepo, addressRepo, auditLog, lockout,
		hasher, signer, clk, gen, gen,
		service.Config{AccessTTL: cfg.JWTAccessTTL, RefreshTTL: cfg.JWTRefreshTTL},
	)
	if err != nil {
		return fmt.Errorf("auth service: %w", err)
	}

	cartSvc := service.NewCartService(cartRepo, productRepo, gen, clk)
	checkoutSvc := service.NewCheckoutService(cartRepo, productRepo, addressRepo, checkoutRepo, gen, clk)
	checkoutSvc.SetObserver(metrics.NewCheckoutObserver())
	orderSvc := service.NewOrderService(orderRepo, clk)

	// --- Sprint 7: Payment and Refund Service Wiring ---
	paymentSvc := service.NewPaymentService(orderRepo, paymentRepo, paymentRegistry, gen, clk)
	paymentSvc.SetWebhookRepo(webhookRepo)
	paymentSvc.SetUserRepo(userRepo)
	paymentSvc.SetReconcileConfig(cfg.ReconcileAfter, cfg.ReconcileBatch)
	paymentSvc.SetObserver(metrics.NewPaymentObserver())
	refundSvc := service.NewRefundService(orderRepo, paymentRepo, refundRepo, paymentRegistry, gen, clk)
	refundSvc.SetMaxAge(cfg.RefundMaxAge)
	refundSvc.SetObserver(metrics.NewPaymentObserver())
	// ---

	// --- Sprint 8: Tax invoice admin surface ---
	taxProvider, err := etims.FromConfig(cfg)
	if err != nil {
		return fmt.Errorf("etims provider: %w", err)
	}
	taxInvoiceRepo := postgres.NewTaxInvoiceRepo(pool)
	taxInvoiceSvc := service.NewTaxInvoiceService(
		taxInvoiceRepo, orderRepo, refundRepo, taxProvider, gen, clk,
		service.TaxInvoiceConfig{
			IssueForAll:       cfg.ETIMSIssueForAll,
			MaxAttempts:       cfg.ETIMSMaxAttempts,
			RetryBase:         cfg.ETIMSRetryBase,
			RetryMax:          cfg.ETIMSRetryMax,
			PauseAfter:        cfg.ETIMSPauseAfter,
			CreditWait:        cfg.ETIMSCreditWait,
			DeliveryItemCode:  cfg.ETIMSDeliveryItemCode,
			DeliveryTaxClass:  domain.TaxClass(cfg.ETIMSDeliveryTaxClass),
			DeliveryTaxRateBp: cfg.ETIMSDeliveryTaxRateBp,
		},
	)
	taxInvoiceSvc.SetObserver(metrics.NewComplianceObserver())
	taxInvoiceSvc.SetAuditLog(auditLog)
	// ---

	// --- Sprint 9: data-subject export and erasure ---
	dataSubjectSvc := service.NewDataSubjectService(
		userRepo, addressRepo, orderRepo, paymentRepo, refundRepo, taxInvoiceRepo,
		postgres.NewDataSubjectRepo(pool), hasher, gen, clk,
	)
	// ---

	// --- Sprint 8: admin analytics reads ---
	analyticsReader, err := bigquery.ReaderFromConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("analytics reader: %w", err)
	}
	analyticsSvc := service.NewAnalyticsService(
		analyticsReader,
		adapterredis.NewAnalyticsCache(cacheClient, "storefront"),
		clk,
		service.AnalyticsConfig{
			Currency:        cfg.AnalyticsCurrency,
			CacheTTL:        cfg.AnalyticsCacheTTL,
			Timeout:         cfg.AnalyticsTimeout,
			CircuitFailures: cfg.AnalyticsCircuitFailures,
			CircuitCooldown: cfg.AnalyticsCircuitCooldown,
			MaxBytesBilled:  cfg.BigQueryMaxBytesBilled,
		},
	)
	analyticsSvc.SetObserver(metrics.NewAnalyticsObserver())
	// ---

	authHandler := handlers.NewAuthHandler(authSvc, trustedProxies, cfg.JWTRefreshTTL, cfg.CookieSecure())
	meHandler := handlers.NewMeHandler(authSvc)
	catalogHandler := handlers.NewCatalogHandler(catalogSvc)
	cartHandler := handlers.NewCartHandler(cartSvc)
	checkoutHandler := handlers.NewCheckoutHandler(checkoutSvc)
	orderHandler := handlers.NewOrderHandler(orderSvc)
	paymentHandler := handlers.NewPaymentHandler(paymentSvc)
	refundHandler := handlers.NewRefundHandler(refundSvc)
	reconcileHandler := handlers.NewReconciliationHandler(reconciliationRepo)
	taxInvoiceHandler := handlers.NewTaxInvoiceHandler(taxInvoiceSvc)
	analyticsHandler := handlers.NewAnalyticsHandler(analyticsSvc)
	dataSubjectHandler := handlers.NewDataSubjectHandler(dataSubjectSvc, trustedProxies)

	ready := httpsrv.NewReady()
	ready.SetDetails(cfg.ReadyDetails)
	publicRouter := httpsrv.NewPublicRouter(httpsrv.RouterConfig{
		AuthHandler:        authHandler,
		MeHandler:          meHandler,
		CatalogHandler:     catalogHandler,
		CartHandler:        cartHandler,
		CheckoutHandler:    checkoutHandler,
		OrderHandler:       orderHandler,
		PaymentHandler:     paymentHandler,
		RefundHandler:      refundHandler,
		ReconcileHandler:   reconcileHandler,
		TaxInvoiceHandler:  taxInvoiceHandler,
		AnalyticsHandler:   analyticsHandler,
		DataSubjectHandler: dataSubjectHandler,
		JWTVerifier:        middleware.NewJWTVerifier(ks),
		IdempotencyRepo:    idemRepo,
		AuthLimiter:        rateLimiterAdapter{inner: authRedisLimiter},
		AuthFallback:       rateLimiterAdapter{inner: authMemLimiter},
		GlobalLimiter:      rateLimiterAdapter{inner: globalRedisLimiter},
		GlobalFallback:     rateLimiterAdapter{inner: globalMemLimiter},
		TrustedProxies:     trustedProxies,
		AllowedOrigins:     origins,
		AuthCapacity:       cfg.RateLimitAuthCapacity,
		GlobalCapacity:     cfg.RateLimitGlobalCapacity,
		Prod:               cfg.IsProduction(),
	})
	internalRouter := httpsrv.NewInternalRouter(ready)

	publicSrv, err := httpsrv.New(cfg.HTTPAddr, publicRouter, logger)
	if err != nil {
		return fmt.Errorf("public: %w", err)
	}
	internalSrv, err := httpsrv.New(cfg.InternalAddr, internalRouter, logger)
	if err != nil {
		return fmt.Errorf("internal: %w", err)
	}

	errCh := make(chan error, 2)
	go func() { errCh <- publicSrv.Serve() }()
	go func() { errCh <- internalSrv.Serve() }()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		logger.Info("signal received", "signal", sig.String())
	case err := <-errCh:
		return fmt.Errorf("server: %w", err)
	}

	ready.MarkNotReady()
	logger.Info("marked not-ready", "propagation", cfg.ShutdownPropagation)
	if cfg.ShutdownPropagation > 0 {
		time.Sleep(cfg.ShutdownPropagation)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	var shutdownErr error
	for _, srv := range []*httpsrv.Server{publicSrv, internalSrv} {
		if err := srv.Shutdown(shutdownCtx); err != nil {
			shutdownErr = errors.Join(shutdownErr, err)
		}
	}
	if shutdownErr != nil {
		return fmt.Errorf("shutdown: %w", shutdownErr)
	}
	logger.Info("shutdown complete")
	return nil
}

func parseRedis(rawURL string) (*goredis.Client, error) {
	opts, err := goredis.ParseURL(rawURL)
	if err != nil {
		return nil, err
	}
	return goredis.NewClient(opts), nil
}

type rateLimiterAdapter struct {
	inner interface {
		Allow(ctx context.Context, key string, cost int) (adapterredis.Decision, error)
	}
}

func (r rateLimiterAdapter) Allow(ctx context.Context, key string, cost int) (middleware.Decision, error) {
	d, err := r.inner.Allow(ctx, key, cost)
	if err != nil {
		return middleware.Decision{}, err
	}
	return middleware.Decision{
		Allowed:    d.Allowed,
		Remaining:  d.Remaining,
		RetryAfter: d.RetryAfter,
	}, nil
}
