// Command backfill-etims idempotently creates sale invoices and credit notes
// for rows that predate Sprint 8. It is safe to re-run: the unique indexes and
// the service's existing-row check make every operation a no-op after the
// first success.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benkivuva/storefront-backend/internal/adapter/etims"
	"github.com/benkivuva/storefront-backend/internal/adapter/metrics"
	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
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

func run() error {
	fs := flag.NewFlagSet("backfill-etims", flag.ExitOnError)
	fromFlag := fs.String("from", "", "start of the window (RFC3339 or YYYY-MM-DD), default 30 days ago")
	toFlag := fs.String("to", "", "end of the window (RFC3339 or YYYY-MM-DD), default now")
	orderFlag := fs.String("order-id", "", "only backfill this order")
	limit := fs.Int("limit", 100, "rows fetched per batch")
	dryRun := fs.Bool("dry-run", true, "report what would change without writing")
	itemCodes := fs.Bool("item-codes", false, "backfill order_items.etims_item_code from the current product catalog")
	if err := fs.Parse(os.Args[1:]); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	if *limit <= 0 || *limit > 1000 {
		return fmt.Errorf("-limit must be between 1 and 1000")
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	logger := slog.New(logging.NewJSON(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("pgxpool: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("database ping: %w", err)
	}

	if *itemCodes {
		return backfillItemCodes(ctx, pool, *dryRun)
	}

	from, to, err := parseWindow(*fromFlag, *toFlag, time.Now().UTC())
	if err != nil {
		return err
	}

	provider, err := etims.FromConfig(cfg)
	if err != nil {
		return fmt.Errorf("etims provider: %w", err)
	}
	svc := service.NewTaxInvoiceService(
		postgres.NewTaxInvoiceRepo(pool),
		postgres.NewOrderRepo(pool, idgen.New()),
		postgres.NewRefundRepo(pool),
		provider, idgen.New(), clock.New(),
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

	backfill := postgres.NewTaxInvoiceRepo(pool)
	slog.Info("backfill started", "from", from, "to", to, "dry_run", *dryRun, "order_id", *orderFlag)

	if *orderFlag != "" {
		orderID, err := domain.ParseID(*orderFlag)
		if err != nil {
			return fmt.Errorf("invalid -order-id: %w", err)
		}
		return backfillOrder(ctx, svc, orderID, *dryRun)
	}

	orders, refunds, err := backfillWindow(ctx, svc, backfill, from, to, *limit, *dryRun)
	if err != nil {
		return err
	}
	slog.Info("backfill complete", "orders", orders, "refunds", refunds, "dry_run", *dryRun)
	return nil
}

func backfillWindow(ctx context.Context, svc *service.TaxInvoiceService, repo domain.TaxBackfillRepository,
	from, to time.Time, limit int, dryRun bool) (orders, refunds int, err error) {
	for {
		ids, listErr := repo.ListPaidOrdersMissingSale(ctx, from, to, limit)
		if listErr != nil {
			return orders, refunds, fmt.Errorf("list paid orders: %w", listErr)
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			if dryRun {
				slog.Info("would issue sale invoice", "order_id", id)
				orders++
				continue
			}
			inv, err := svc.EnsureSaleInvoice(ctx, id)
			if err != nil {
				slog.Error("sale invoice failed", "order_id", id, "error", err)
				continue
			}
			if inv != nil {
				orders++
			}
		}
		if dryRun {
			break
		}
	}

	for {
		ids, listErr := repo.ListSucceededRefundsMissingCreditNote(ctx, from, to, limit)
		if listErr != nil {
			return orders, refunds, fmt.Errorf("list refunds: %w", listErr)
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			if dryRun {
				slog.Info("would issue credit note", "refund_id", id)
				refunds++
				continue
			}
			inv, err := svc.EnsureCreditNote(ctx, id)
			if err != nil {
				slog.Error("credit note failed", "refund_id", id, "error", err)
				continue
			}
			if inv != nil {
				refunds++
			}
		}
		if dryRun {
			break
		}
	}
	return orders, refunds, nil
}

func backfillOrder(ctx context.Context, svc *service.TaxInvoiceService, orderID domain.ID, dryRun bool) error {
	if dryRun {
		slog.Info("would issue sale invoice", "order_id", orderID)
		return nil
	}
	if _, err := svc.EnsureSaleInvoice(ctx, orderID); err != nil {
		return fmt.Errorf("sale invoice: %w", err)
	}
	return nil
}

// backfillItemCodes copies the current product code onto historical order
// lines. This is deliberately a separate, explicit operation: a product code
// can change over time, so Finance must approve using today's mapping for old
// sales before this runs.
func backfillItemCodes(ctx context.Context, pool *pgxpool.Pool, dryRun bool) error {
	if dryRun {
		var count int64
		err := pool.QueryRow(ctx, `
SELECT count(*) FROM order_items oi
JOIN products p ON p.id = oi.product_id
WHERE oi.etims_item_code IS NULL AND p.etims_item_code IS NOT NULL AND p.etims_item_code <> ''`).Scan(&count)
		if err != nil {
			return fmt.Errorf("count item codes: %w", err)
		}
		slog.Info("item-code backfill dry run", "rows", count)
		return nil
	}
	tag, err := pool.Exec(ctx, `
UPDATE order_items oi SET etims_item_code = p.etims_item_code
FROM products p
WHERE oi.product_id = p.id AND oi.etims_item_code IS NULL
  AND p.etims_item_code IS NOT NULL AND p.etims_item_code <> ''`)
	if err != nil {
		return fmt.Errorf("backfill item codes: %w", err)
	}
	slog.Info("item-code backfill complete", "rows", tag.RowsAffected())
	return nil
}

func parseWindow(fromRaw, toRaw string, now time.Time) (time.Time, time.Time, error) {
	to := now
	if toRaw != "" {
		t, err := parseTime(toRaw)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid -to: %w", err)
		}
		to = t
	}
	from := to.Add(-30 * 24 * time.Hour)
	if fromRaw != "" {
		t, err := parseTime(fromRaw)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid -from: %w", err)
		}
		from = t
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, fmt.Errorf("-from must be before -to")
	}
	return from, to, nil
}

func parseTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}
