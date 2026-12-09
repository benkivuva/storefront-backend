package main

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/clock"
	"github.com/benkivuva/storefront-backend/internal/pkg/idgen"
)

func main() {
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	filePath := flag.String("file", "", "Path to the catalog CSV file (required unless -generate or -demo-only is set)")
	generateCount := flag.Int("generate", 0, "Generate N varied products instead of reading -file (e.g. -generate=120)")
	dbURL := flag.String("db", os.Getenv("DATABASE_URL"), "Database URL")
	demoOnly := flag.Bool("demo-only", false, "Seed only the frontend demo user, cart, and orders")
	noDemo := flag.Bool("no-demo", false, "Skip the frontend demo user, cart, and orders")
	flag.Parse()

	if *generateCount < 0 {
		return fmt.Errorf("-generate must be zero or greater")
	}
	if *filePath != "" && *generateCount > 0 {
		return fmt.Errorf("-file and -generate are mutually exclusive")
	}
	if *filePath == "" && *generateCount == 0 && !*demoOnly {
		return fmt.Errorf("-file or -generate is required unless -demo-only is set")
	}
	if *dbURL == "" {
		return fmt.Errorf("DATABASE_URL is required")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *dbURL)
	if err != nil {
		return fmt.Errorf("pgxpool: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping db: %w", err)
	}

	gen := idgen.New()
	clk := clock.New()

	var demoProducts []demoProduct
	if *demoOnly {
		demoProducts, err = loadDemoProducts(ctx, pool)
		if err != nil {
			return err
		}
	} else {
		var products []seedProduct
		if *generateCount > 0 {
			products = generateCatalog(*generateCount)
		} else {
			products, err = readCatalogCSV(*filePath)
			if err != nil {
				return err
			}
		}
		demoProducts, err = seedProducts(ctx, pool, gen, clk, products)
		if err != nil {
			return err
		}
	}

	if !*noDemo {
		if err := seedDemo(ctx, pool, demoProducts); err != nil {
			return err
		}
	}
	return nil
}

// seedProduct is one catalog row shared by the CSV importer and the generator.
type seedProduct struct {
	SKU          string
	Name         string
	Description  string
	CategorySlug string
	CategoryName string
	PriceMinor   int64
	TaxClass     domain.TaxClass
	Stock        int
}

// readCatalogCSV parses a catalog file with the columns:
// sku,name,category,price_minor,tax_class,stock
func readCatalogCSV(filePath string) ([]seedProduct, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open csv: %w", err)
	}
	defer func() { _ = f.Close() }()

	r := csv.NewReader(f)
	// Skip header
	if _, err := r.Read(); err != nil {
		return nil, fmt.Errorf("read header: %w", err)
	}

	var out []seedProduct
	for {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read csv: %w", err)
		}
		if len(record) < 6 {
			return nil, fmt.Errorf("read csv: expected 6 columns, got %d", len(record))
		}

		catSlug := strings.TrimSpace(record[2])
		catName := catSlug
		if catName != "" {
			catName = strings.ToUpper(catName[:1]) + catName[1:]
		}
		priceMinor, err := strconv.ParseInt(strings.TrimSpace(record[3]), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("read csv: invalid price for %q: %w", record[0], err)
		}
		stock, err := strconv.Atoi(strings.TrimSpace(record[5]))
		if err != nil {
			return nil, fmt.Errorf("read csv: invalid stock for %q: %w", record[0], err)
		}

		out = append(out, seedProduct{
			SKU:          strings.TrimSpace(record[0]),
			Name:         strings.TrimSpace(record[1]),
			Description:  "",
			CategorySlug: catSlug,
			CategoryName: catName,
			PriceMinor:   priceMinor,
			TaxClass:     domain.TaxClass(strings.TrimSpace(record[4])),
			Stock:        stock,
		})
	}
	return out, nil
}

// seedProducts inserts catalog rows and their opening inventory balances, then
// returns the products the demo fixture can reference.
func seedProducts(ctx context.Context, pool *pgxpool.Pool, gen domain.IDGenerator, clk clock.System, products []seedProduct) ([]demoProduct, error) {
	catRepo := postgres.NewCategoryRepo(pool)
	prodRepo := postgres.NewProductRepo(pool)
	invRepo := postgres.NewInventoryRepo(pool)

	// 1. Load existing categories to avoid duplicate inserts
	existingCats, err := catRepo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	catMap := make(map[string]domain.ID)
	for _, c := range existingCats {
		catMap[c.Slug()] = c.ID()
	}

	successCount := 0
	var demoProducts []demoProduct
	for _, row := range products {
		sku := strings.TrimSpace(row.SKU)
		name := strings.TrimSpace(row.Name)
		catSlug := strings.TrimSpace(row.CategorySlug)
		if catSlug == "" {
			return nil, fmt.Errorf("sku %q: category is required", sku)
		}
		catName := strings.TrimSpace(row.CategoryName)
		if catName == "" {
			catName = strings.ToUpper(catSlug[:1]) + catSlug[1:]
		}

		// Find or create category
		catID, ok := catMap[catSlug]
		if !ok {
			newCat, err := domain.NewCategory(gen.NewID(), domain.ID{}, catSlug, catName)
			if err != nil {
				return nil, fmt.Errorf("invalid category %q: %w", catSlug, err)
			}
			if err := catRepo.Create(ctx, newCat); err != nil {
				return nil, fmt.Errorf("create category %q: %w", catSlug, err)
			}
			catID = newCat.ID()
			catMap[catSlug] = catID
		}

		// Create Product
		price, err := domain.New(row.PriceMinor, domain.KES)
		if err != nil {
			return nil, fmt.Errorf("sku %q invalid price: %w", sku, err)
		}

		p, err := domain.NewProduct(gen.NewID(), sku, name, row.Description, catID, price, row.TaxClass, "", clk.Now())
		if err != nil {
			return nil, fmt.Errorf("sku %q invalid product: %w", sku, err)
		}

		if err := prodRepo.Create(ctx, p); err != nil {
			return nil, fmt.Errorf("insert product %q: %w", sku, err)
		}

		// Create Inventory at zero and let the SEED ledger movement below carry
		// the opening balance. AdjustStock both writes the ledger row and adds
		// the delta to available, so seeding a non-zero balance here would
		// double-count the initial stock.
		inv, err := domain.NewInventory(p.ID(), 0, 10, clk.Now())
		if err != nil {
			return nil, fmt.Errorf("sku %q invalid stock: %w", sku, err)
		}
		if err := invRepo.Create(ctx, inv); err != nil {
			return nil, fmt.Errorf("insert inventory %q: %w", sku, err)
		}

		// Record ledger entry for initial stock
		if row.Stock > 0 {
			movement, err := domain.NewStockMovement(gen.NewID(), p.ID(), row.Stock, domain.ReasonSeed, domain.ID{}, domain.ID{}, clk.Now())
			if err != nil {
				return nil, fmt.Errorf("sku %q invalid movement: %w", sku, err)
			}
			if err := invRepo.AdjustStock(ctx, movement); err != nil {
				return nil, fmt.Errorf("insert movement %q: %w", sku, err)
			}
		}

		demoProducts = append(demoProducts, demoProduct{
			ID:         p.ID(),
			SKU:        sku,
			Name:       name,
			PriceMinor: row.PriceMinor,
			TaxClass:   row.TaxClass,
		})
		successCount++
	}

	fmt.Printf("Successfully seeded %d products.\n", successCount)

	// Keep the demo fixture deterministic: -demo-only selects products by SKU,
	// so the catalog path must present them in the same order.
	sort.Slice(demoProducts, func(i, j int) bool { return demoProducts[i].SKU < demoProducts[j].SKU })
	return demoProducts, nil
}
