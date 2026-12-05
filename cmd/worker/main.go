package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
	_ "go.uber.org/automaxprocs"

	"github.com/benkivuva/storefront-backend/internal/adapter/bigquery"
	"github.com/benkivuva/storefront-backend/internal/adapter/etims"
	"github.com/benkivuva/storefront-backend/internal/adapter/mailer"
	"github.com/benkivuva/storefront-backend/internal/adapter/metrics"
	"github.com/benkivuva/storefront-backend/internal/adapter/payments"
	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	adapterredis "github.com/benkivuva/storefront-backend/internal/adapter/redis"
	"github.com/benkivuva/storefront-backend/internal/config"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/clock"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
	"github.com/benkivuva/storefront-backend/internal/pkg/logging"
	"github.com/benkivuva/storefront-backend/internal/service"
)

func main() {
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("fatal", "err", err)
		os.Exit(1)
	}
}

// metricRole keeps the process role label bounded to a small vocabulary.
// Several consumer binaries share the "consumer" role because the dashboards
// and pool budget treat them together.
func metricRole(role string) string {
	switch role {
	case "relay", "cleanup", "reaper", "reconciler", "datasync-loader", "etims-retry":
		return role
	case "consumer-email", "consumer-etims", "consumer-datasync":
		return "consumer"
	default:
		return "one-shot"
	}
}

func run() error {
	if len(os.Args) < 2 {
		return fmt.Errorf("usage: worker <relay|consumer-email|consumer-etims|etims-retry|consumer-datasync|datasync-loader|datasync-retry|cleanup|reaper|reconciler|replay>")
	}
	role := os.Args[1]

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	logger := slog.New(logging.NewJSON(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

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
	metrics.RegisterDBPool(metricRole(role), pool)

	streamsOpts, err := goredis.ParseURL(cfg.RedisStreamsURL)
	if err != nil {
		return fmt.Errorf("redis streams url: %w", err)
	}
	rdb := goredis.NewClient(streamsOpts)
	defer func() { _ = rdb.Close() }()
	if err := rdb.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("redis streams ping: %w", err)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	switch role {
	case "relay":
		err = runRelay(ctx, pool, rdb, sigCh)
	case "consumer-email":
		err = runEmailConsumer(ctx, pool, rdb, sigCh)
	case "cleanup":
		err = runCleanup(ctx, pool, cfg)
	case "reaper":
		err = runReaper(ctx, pool, cfg, sigCh)
	case "reconciler":
		err = runReconciler(ctx, pool, cfg, sigCh)
	case "consumer-etims":
		err = runETIMSConsumer(ctx, pool, rdb, cfg, sigCh)
	case "etims-retry":
		err = runETIMSRetry(ctx, pool, rdb, cfg, sigCh)
	case "consumer-datasync":
		err = runDataSyncConsumer(ctx, pool, rdb, cfg, sigCh)
	case "datasync-loader":
		err = runDataSyncLoader(ctx, pool, cfg, sigCh)
	case "datasync-retry":
		err = runDataSyncRetry(ctx, pool)
	case "replay":
		err = runReplay(ctx, pool, rdb)
	default:
		return fmt.Errorf("unknown role: %s", role)
	}

	if err != nil {
		return err
	}

	slog.Info("shutting down", "role", role)
	cancel()
	time.Sleep(2 * time.Second)
	return nil
}

func runRelay(ctx context.Context, pool *pgxpool.Pool, rdb *goredis.Client, sigCh chan os.Signal) error {
	metrics.NewServer(postgres.NewOutboxRepo(pool), rdb, ":9091").Start(ctx)
	outboxRepo := postgres.NewOutboxRepo(pool)
	publisher := adapterredis.NewEventPublisher(rdb, "events")
	relay := service.NewOutboxRelay(outboxRepo, publisher)

	slog.Info("relay started")
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-ticker.C:
			if err := relay.ProcessBatch(ctx, 100); err != nil {
				slog.Error("relay process batch", "error", err)
			}
		}
	}
}

func runEmailConsumer(ctx context.Context, pool *pgxpool.Pool, rdb *goredis.Client, sigCh chan os.Signal) error {
	metrics.NewServer(postgres.NewOutboxRepo(pool), rdb, ":9091").Start(ctx)
	err := rdb.XGroupCreateMkStream(ctx, "events:order", "email-group", "0").Err()
	if err != nil && err.Error() != "BUSYGROUP Consumer Group name already exists" {
		return fmt.Errorf("create consumer group: %w", err)
	}

	processedRepo := postgres.NewProcessedEventRepo(pool)
	userRepo := postgres.NewUserRepo(pool)
	reader := adapterredis.NewStreamReader(rdb, "events:order", "events:dlq")
	var mailerAdapter domain.Mailer
	smtpAddr := os.Getenv("SMTP_ADDR")
	if smtpAddr != "" {
		smtpFrom := os.Getenv("SMTP_FROM")
		mailerAdapter = mailer.NewSMTPMailer(smtpAddr, smtpFrom)
		slog.Info("using SMTP mailer", "addr", smtpAddr)
	} else {
		mailerAdapter = mailer.NewLogMailer()
		slog.Info("using log mailer (no SMTP_ADDR set)")
	}

	emailHandler := service.NewEmailHandler(mailerAdapter, userRepo)
	consumer := service.NewConsumer("email-group", "worker-1", reader, processedRepo, emailHandler)

	slog.Info("email consumer started")
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		default:
			if err := consumer.ProcessNextBatch(ctx, 10); err != nil {
				slog.Error("consumer process batch", "error", err)
				time.Sleep(1 * time.Second)
			}
		}
	}
}

func newTaxInvoiceService(pool *pgxpool.Pool, cfg *config.Config) (*service.TaxInvoiceService, error) {
	provider, err := etims.FromConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("etims provider: %w", err)
	}
	svc := service.NewTaxInvoiceService(
		postgres.NewTaxInvoiceRepo(pool),
		postgres.NewOrderRepo(pool, idgen.New()),
		postgres.NewRefundRepo(pool),
		provider,
		idgen.New(),
		clock.New(),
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
	svc.SetObserver(metrics.NewComplianceObserver())
	svc.SetAuditLog(postgres.NewAuditLog(pool))
	return svc, nil
}

// runETIMSConsumer runs one consumer per source stream. Each stream needs its
// own Redis consumer group; sharing one group across two streams would mix
// order and refund messages and break the idempotency key.
func runETIMSConsumer(ctx context.Context, pool *pgxpool.Pool, rdb *goredis.Client, cfg *config.Config, sigCh chan os.Signal) error {
	metrics.NewServer(postgres.NewOutboxRepo(pool), rdb, ":9091").Start(ctx)

	svc, err := newTaxInvoiceService(pool, cfg)
	if err != nil {
		return err
	}
	processedRepo := postgres.NewProcessedEventRepo(pool)

	type stream struct{ topic, group string }
	streams := []stream{
		{"events:order", "etims-order"},
		{"events:refund", "etims-refund"},
	}
	for _, s := range streams {
		if err := rdb.XGroupCreateMkStream(ctx, s.topic, s.group, "0").Err(); err != nil &&
			err.Error() != "BUSYGROUP Consumer Group name already exists" {
			return fmt.Errorf("create consumer group %s: %w", s.group, err)
		}
	}

	slog.Info("eTIMS consumers started", "mode", cfg.ETIMSMode)
	errCh := make(chan error, len(streams))
	for _, s := range streams {
		consumer := service.NewConsumer(s.group, "etims-worker-1",
			adapterredis.NewStreamReader(rdb, s.topic, "events:dlq"), processedRepo, svc)
		go func(name string, c *service.Consumer) {
			for {
				select {
				case <-ctx.Done():
					errCh <- nil
					return
				case <-sigCh:
					errCh <- nil
					return
				default:
					if err := c.ProcessNextBatch(ctx, 10); err != nil {
						slog.Error("etims consumer batch", "stream", name, "error", err)
						time.Sleep(time.Second)
					}
				}
			}
		}(s.topic, consumer)
	}

	for range streams {
		if err := <-errCh; err != nil {
			return err
		}
	}
	return nil
}

// runETIMSRetry owns backoff and the attempt cap. The consumer acknowledges a
// message after the row is written, so a KRA outage never becomes a DLQ item.
func runETIMSRetry(ctx context.Context, pool *pgxpool.Pool, rdb *goredis.Client, cfg *config.Config, sigCh chan os.Signal) error {
	metrics.NewServer(postgres.NewOutboxRepo(pool), rdb, ":9091").Start(ctx)

	svc, err := newTaxInvoiceService(pool, cfg)
	if err != nil {
		return err
	}
	observer := metrics.NewComplianceObserver()
	repo := postgres.NewTaxInvoiceRepo(pool)

	slog.Info("eTIMS retry worker started", "interval", cfg.ETIMSRetryInterval, "batch", cfg.ETIMSBatch)
	ticker := time.NewTicker(cfg.ETIMSRetryInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-ticker.C:
			if n, err := svc.RetryDue(ctx, cfg.ETIMSBatch); err != nil {
				slog.Error("etims retry due", "error", err)
			} else if n > 0 {
				slog.Info("etims retry attempted", "count", n)
			}
			if oldest, err := repo.OldestOpen(ctx); err == nil {
				observer.SetBacklog(oldest)
			}
		}
	}
}

func runCleanup(ctx context.Context, pool *pgxpool.Pool, cfg *config.Config) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	metrics.NewServer(postgres.NewOutboxRepo(pool), nil, ":9091").Start(ctx)
	observer := metrics.NewRetentionObserver()

	retention := service.NewRetentionService(postgres.NewRetentionRepo(pool), service.RetentionSettings{
		Outbox:          cfg.RetentionOutbox,
		ProcessedEvents: cfg.RetentionProcessedEvents,
		WebhookEvents:   cfg.RetentionWebhookEvents,
		Idempotency:     cfg.RetentionIdempotency,
		RefreshTokens:   cfg.RetentionRefreshTokens,
		BatchSize:       cfg.RetentionBatchSize,
		MaxBatches:      cfg.RetentionMaxBatches,
	}, clock.New(), observer)

	slog.Info("starting retention cleanup",
		"outbox", cfg.RetentionOutbox,
		"processed_events", cfg.RetentionProcessedEvents,
		"webhook_events", cfg.RetentionWebhookEvents,
		"idempotency", cfg.RetentionIdempotency,
		"refresh_tokens", cfg.RetentionRefreshTokens,
		"batch_size", cfg.RetentionBatchSize,
		"max_batches", cfg.RetentionMaxBatches)

	counts, retentionErr := retention.Run(ctx)

	// Loaded analytics spool rows use DATASYNC_RETENTION, not the RETENTION_*
	// matrix. Unloaded and dead rows are never deleted here.
	analyticsRepo := postgres.NewAnalyticsEventRepo(pool)
	analyticsCutoff := time.Now().Add(-cfg.DataSyncRetention)
	spoolDeleted, spoolErr := analyticsRepo.DeleteLoadedBefore(ctx, analyticsCutoff)
	if spoolErr != nil {
		observer.Failed("analytics_events")
	} else {
		observer.Deleted("analytics_events", spoolDeleted)
	}

	slog.Info("cleanup complete", "deleted", counts,
		"analytics_rows_deleted", spoolDeleted, "analytics_cutoff", analyticsCutoff)

	if retentionErr != nil {
		return fmt.Errorf("cleanup retention: %w", retentionErr)
	}
	if spoolErr != nil {
		return fmt.Errorf("cleanup analytics spool: %w", spoolErr)
	}
	return nil
}

// runDataSyncConsumer writes allowlisted events to the durable spool. Each
// source stream has its own consumer group and reader.
func runDataSyncConsumer(ctx context.Context, pool *pgxpool.Pool, rdb *goredis.Client, cfg *config.Config, sigCh chan os.Signal) error {
	metrics.NewServer(postgres.NewOutboxRepo(pool), rdb, ":9091").Start(ctx)

	repo := postgres.NewAnalyticsEventRepo(pool)
	handler := service.NewDataSyncHandler(repo, clock.New())
	processedRepo := postgres.NewProcessedEventRepo(pool)

	streams := cfg.DataSyncStreamNames()
	for _, name := range streams {
		group := "datasync-" + name
		if err := rdb.XGroupCreateMkStream(ctx, "events:"+name, group, "0").Err(); err != nil &&
			err.Error() != "BUSYGROUP Consumer Group name already exists" {
			return fmt.Errorf("create consumer group %s: %w", group, err)
		}
	}

	slog.Info("datasync consumers started", "mode", cfg.DataSyncMode, "streams", streams)
	errCh := make(chan error, len(streams))
	for _, name := range streams {
		group := "datasync-" + name
		consumer := service.NewConsumer(group, "datasync-worker-1",
			adapterredis.NewStreamReader(rdb, "events:"+name, "events:dlq"), processedRepo, handler)
		go func(stream string, c *service.Consumer) {
			for {
				select {
				case <-ctx.Done():
					errCh <- nil
					return
				case <-sigCh:
					errCh <- nil
					return
				default:
					if err := c.ProcessNextBatch(ctx, 20); err != nil {
						slog.Error("datasync consumer batch", "stream", stream, "error", err)
						time.Sleep(time.Second)
					}
				}
			}
		}(name, consumer)
	}
	for range streams {
		if err := <-errCh; err != nil {
			return err
		}
	}
	return nil
}

func runDataSyncLoader(ctx context.Context, pool *pgxpool.Pool, cfg *config.Config, sigCh chan os.Signal) error {
	metrics.NewServer(postgres.NewOutboxRepo(pool), nil, ":9091").Start(ctx)
	loader, err := bigquery.FromConfig(cfg)
	if err != nil {
		return fmt.Errorf("datasync loader: %w", err)
	}
	svc := service.NewDataSyncLoader(
		postgres.NewAnalyticsEventRepo(pool), loader, clock.New(),
		service.DataSyncConfig{
			BatchSize: cfg.DataSyncBatchSize, MaxAttempts: cfg.DataSyncMaxAttempts,
			RetryBase: 30 * time.Second, RetryMax: 30 * time.Minute,
		},
	)
	svc.SetObserver(metrics.NewAnalyticsObserver())

	slog.Info("datasync loader started", "mode", cfg.DataSyncMode,
		"batch", cfg.DataSyncBatchSize, "interval", cfg.DataSyncFlushInterval)
	ticker := time.NewTicker(cfg.DataSyncFlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-ticker.C:
			n, err := svc.LoadOnce(ctx)
			if err != nil {
				slog.Error("datasync load", "rows", n, "error", err)
			} else if n > 0 {
				slog.Info("datasync load complete", "rows", n)
			}
			_, _, _ = svc.Backlog(ctx)
		}
	}
}

func runDataSyncRetry(ctx context.Context, pool *pgxpool.Pool) error {
	fs := flag.NewFlagSet("datasync-retry", flag.ExitOnError)
	fromFlag := fs.String("from", "", "start of the dead-row window (RFC3339)")
	toFlag := fs.String("to", "", "end of the dead-row window (RFC3339)")
	if err := fs.Parse(os.Args[2:]); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	if *fromFlag == "" || *toFlag == "" {
		return fmt.Errorf("usage: worker datasync-retry --from=<RFC3339> --to=<RFC3339>")
	}
	from, err := time.Parse(time.RFC3339, *fromFlag)
	if err != nil {
		return fmt.Errorf("parse --from: %w", err)
	}
	to, err := time.Parse(time.RFC3339, *toFlag)
	if err != nil {
		return fmt.Errorf("parse --to: %w", err)
	}
	n, err := postgres.NewAnalyticsEventRepo(pool).ResetDead(ctx, from, to)
	if err != nil {
		return err
	}
	slog.Info("datasync dead rows reset", "rows", n, "from", from, "to", to)
	return nil
}

func runReplay(ctx context.Context, pool *pgxpool.Pool, rdb *goredis.Client) error {
	replayCmd := flag.NewFlagSet("replay", flag.ExitOnError)
	fromFlag := replayCmd.String("from", "", "Start time (RFC3339)")
	toFlag := replayCmd.String("to", "", "End time (RFC3339)")

	if err := replayCmd.Parse(os.Args[2:]); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	if *fromFlag == "" || *toFlag == "" {
		return fmt.Errorf("usage: worker replay --from=<RFC3339> --to=<RFC3339>")
	}

	from, err := time.Parse(time.RFC3339, *fromFlag)
	if err != nil {
		return fmt.Errorf("parse --from: %w", err)
	}
	to, err := time.Parse(time.RFC3339, *toFlag)
	if err != nil {
		return fmt.Errorf("parse --to: %w", err)
	}

	outboxRepo := postgres.NewOutboxRepo(pool)
	publisher := adapterredis.NewEventPublisher(rdb, "events")
	replaySvc := service.NewReplayService(outboxRepo, publisher)

	slog.Info("starting replay", "from", from, "to", to)
	count, err := replaySvc.Replay(ctx, from, to)
	if err != nil {
		return fmt.Errorf("replay: %w", err)
	}

	slog.Info("replay complete", "events_replayed", count)
	return nil
}

func runReaper(ctx context.Context, pool *pgxpool.Pool, cfg *config.Config, sigCh chan os.Signal) error {
	metrics.NewServer(postgres.NewOutboxRepo(pool), nil, ":9091").Start(ctx)
	gen := idgen.New()
	clk := clock.New()
	registry, err := payments.FromConfig(cfg)
	if err != nil {
		return fmt.Errorf("payment registry: %w", err)
	}

	orderRepo := postgres.NewOrderRepo(pool, gen)
	paymentRepo := postgres.NewPaymentRepo(pool)
	webhookRepo := postgres.NewWebhookRepo(pool, gen)

	svc := service.NewPaymentService(orderRepo, paymentRepo, registry, gen, clk)
	svc.SetWebhookRepo(webhookRepo)
	svc.SetReconcileConfig(cfg.ReconcileAfter, cfg.ReconcileBatch)
	svc.SetObserver(metrics.NewPaymentObserver())

	slog.Info("reaper started (running every 30 seconds)")
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-ticker.C:
			reaped, err := svc.ReapExpiredOrders(ctx)
			if err != nil {
				slog.Error("reaper failed", "error", err)
			} else if reaped > 0 {
				slog.Info("reaped expired orders", "count", reaped)
			}
		}
	}
}

// runReconciler sweeps every open payment past the threshold, with no order
// status filter, and records a settlement-drift run per provider. It is the
// safety net for webhooks that never arrive and for provider timeouts that
// hid a successful charge.
func runReconciler(ctx context.Context, pool *pgxpool.Pool, cfg *config.Config, sigCh chan os.Signal) error {
	metrics.NewServer(postgres.NewOutboxRepo(pool), nil, ":9091").Start(ctx)
	gen := idgen.New()
	clk := clock.New()
	registry, err := payments.FromConfig(cfg)
	if err != nil {
		return fmt.Errorf("payment registry: %w", err)
	}

	orderRepo := postgres.NewOrderRepo(pool, gen)
	paymentRepo := postgres.NewPaymentRepo(pool)
	webhookRepo := postgres.NewWebhookRepo(pool, gen)
	reconciliationRepo := postgres.NewReconciliationRepo(pool)

	svc := service.NewPaymentService(orderRepo, paymentRepo, registry, gen, clk)
	svc.SetWebhookRepo(webhookRepo)
	svc.SetReconcileConfig(cfg.ReconcileAfter, cfg.ReconcileBatch)
	svc.SetObserver(metrics.NewPaymentObserver())

	slog.Info("reconciler started", "interval", cfg.ReconcileInterval, "after", cfg.ReconcileAfter)
	ticker := time.NewTicker(cfg.ReconcileInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-ticker.C:
			started := time.Now()
			stats, err := svc.ReconcilePayments(ctx)
			if err != nil {
				slog.Error("reconciler failed", "error", err)
				continue
			}
			run := &domain.ReconciliationRun{
				ID:           gen.NewID(),
				Provider:     cfg.PaymentProvider,
				WindowStart:  started.Add(-cfg.ReconcileInterval),
				WindowEnd:    started,
				MatchedCount: stats.Paid,
				MissingCount: stats.Orphaned,
				DriftMinor:   stats.DriftMinor,
				CreatedAt:    clk.Now(),
			}
			if err := reconciliationRepo.RecordRun(ctx, run); err != nil {
				slog.Error("reconciler: record run", "error", err)
			}
			if stats.Scanned > 0 {
				slog.Info("reconciled payments",
					"scanned", stats.Scanned, "paid", stats.Paid,
					"orphaned", stats.Orphaned, "pending", stats.Pending,
					"drift_minor", stats.DriftMinor)
			}
		}
	}
}
