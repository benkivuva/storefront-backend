package postgres

import (
	"context"
	"testing"
)

func TestNewPool_AppliesConfiguredBounds(t *testing.T) {
	pool, err := NewPool(context.Background(),
		"postgres://storefront:storefront@localhost:5432/storefront?sslmode=disable",
		PoolConfig{MaxConns: 20, MinConns: 2})
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	defer pool.Close()

	cfg := pool.Config()
	if cfg.MaxConns != 20 {
		t.Errorf("MaxConns = %d, want 20", cfg.MaxConns)
	}
	if cfg.MinConns != 2 {
		t.Errorf("MinConns = %d, want 2", cfg.MinConns)
	}
}

func TestNewPool_RejectsInvalidBounds(t *testing.T) {
	cases := []PoolConfig{
		{MaxConns: 0, MinConns: 0},
		{MaxConns: 5, MinConns: -1},
		{MaxConns: 5, MinConns: 6},
	}
	for _, tc := range cases {
		if _, err := NewPool(context.Background(),
			"postgres://storefront:storefront@localhost:5432/storefront?sslmode=disable", tc); err == nil {
			t.Errorf("NewPool(%+v) = nil error, want error", tc)
		}
	}
}
