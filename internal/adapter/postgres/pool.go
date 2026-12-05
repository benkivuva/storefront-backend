package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PoolConfig is the connection-pool sizing every process uses. pgxpool's
// default maximum is max(4, GOMAXPROCS), which starves the API under mixed
// read/write load because a handful of slow checkout or webhook transactions
// can hold every connection. The pool is configurable so staging and
// production can size it to the database, and the local profile can prove the
// effect.
type PoolConfig struct {
	MaxConns int32
	MinConns int32
}

// NewPool opens a pool with the configured bounds and production-sane
// lifetimes. Callers own the returned pool and must Close it.
func NewPool(ctx context.Context, url string, cfg PoolConfig) (*pgxpool.Pool, error) {
	if cfg.MaxConns <= 0 {
		return nil, fmt.Errorf("pool: max connections must be positive")
	}
	if cfg.MinConns < 0 || cfg.MinConns > cfg.MaxConns {
		return nil, fmt.Errorf("pool: min connections must be between 0 and max")
	}
	poolCfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	poolCfg.MaxConns = cfg.MaxConns
	poolCfg.MinConns = cfg.MinConns
	poolCfg.MaxConnLifetime = 30 * time.Minute
	poolCfg.MaxConnIdleTime = 5 * time.Minute
	poolCfg.HealthCheckPeriod = 30 * time.Second
	return pgxpool.NewWithConfig(ctx, poolCfg)
}
