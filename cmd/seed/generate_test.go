package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestGenerateCatalog(t *testing.T) {
	const n = 120
	products := generateCatalog(n)
	if len(products) != n {
		t.Fatalf("generateCatalog(%d) returned %d products", n, len(products))
	}

	skus := make(map[string]struct{}, n)
	categories := make(map[string]struct{})
	minPrice, maxPrice := products[0].PriceMinor, products[0].PriceMinor
	for _, p := range products {
		if p.SKU == "" || p.Name == "" || p.Description == "" {
			t.Fatalf("product has empty sku/name/description: %+v", p)
		}
		if _, ok := skus[p.SKU]; ok {
			t.Fatalf("duplicate SKU %q", p.SKU)
		}
		skus[p.SKU] = struct{}{}

		if p.CategorySlug == "" || p.CategoryName == "" {
			t.Fatalf("product %q has no category", p.SKU)
		}
		categories[p.CategorySlug] = struct{}{}

		if !p.TaxClass.IsValid() {
			t.Fatalf("product %q has invalid tax class %q", p.SKU, p.TaxClass)
		}
		if p.PriceMinor <= 0 {
			t.Fatalf("product %q has non-positive price %d", p.SKU, p.PriceMinor)
		}
		if p.PriceMinor < minPrice {
			minPrice = p.PriceMinor
		}
		if p.PriceMinor > maxPrice {
			maxPrice = p.PriceMinor
		}
		if p.Stock < 0 {
			t.Fatalf("product %q has negative stock %d", p.SKU, p.Stock)
		}
	}

	if len(categories) < 2 {
		t.Errorf("expected varied categories, got %d", len(categories))
	}
	if minPrice == maxPrice {
		t.Errorf("expected varied prices, all products cost %d", minPrice)
	}
}

func TestGenerateCatalogIsDeterministic(t *testing.T) {
	if !reflect.DeepEqual(generateCatalog(20), generateCatalog(20)) {
		t.Fatal("generateCatalog is not deterministic for a fixed seed")
	}
}

func TestGenerateCatalogZero(t *testing.T) {
	if got := generateCatalog(0); got != nil {
		t.Fatalf("generateCatalog(0) = %v, want nil", got)
	}
	if got := generateCatalog(-1); got != nil {
		t.Fatalf("generateCatalog(-1) = %v, want nil", got)
	}
}

func TestReadCatalogCSV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.csv")
	content := "sku,name,category,price_minor,tax_class,stock\n" +
		"TST-001,Test Product,test-category,12345,STANDARD_16,7\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write CSV: %v", err)
	}

	products, err := readCatalogCSV(path)
	if err != nil {
		t.Fatalf("readCatalogCSV(): %v", err)
	}
	if len(products) != 1 {
		t.Fatalf("got %d products, want 1", len(products))
	}
	got := products[0]
	if got.SKU != "TST-001" || got.Name != "Test Product" || got.CategorySlug != "test-category" ||
		got.CategoryName != "Test-category" || got.PriceMinor != 12345 ||
		got.TaxClass != "STANDARD_16" || got.Stock != 7 {
		t.Fatalf("unexpected product: %+v", got)
	}
}

func TestReadCatalogCSVRejectsInvalidPrice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.csv")
	content := "sku,name,category,price_minor,tax_class,stock\n" +
		"TST-001,Test Product,test-category,not-a-number,STANDARD_16,7\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write CSV: %v", err)
	}

	if _, err := readCatalogCSV(path); err == nil {
		t.Fatal("readCatalogCSV() accepted an invalid price")
	}
}
