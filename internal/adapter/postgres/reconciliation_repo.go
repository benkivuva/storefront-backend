package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type ReconciliationRepo struct {
	pool *pgxpool.Pool
}

func NewReconciliationRepo(pool *pgxpool.Pool) *ReconciliationRepo {
	return &ReconciliationRepo{pool: pool}
}

func (r *ReconciliationRepo) RecordRun(ctx context.Context, run *domain.ReconciliationRun) error {
	_, err := r.pool.Exec(ctx, `
INSERT INTO reconciliation_runs (
id, provider, window_start, window_end, matched_count, missing_count, drift_minor, details, created_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		toUUID(run.ID), run.Provider, run.WindowStart, run.WindowEnd,
		run.MatchedCount, run.MissingCount, run.DriftMinor, run.Details, run.CreatedAt)
	if err != nil {
		return fmt.Errorf("reconciliation record run: %w", err)
	}
	return nil
}

func (r *ReconciliationRepo) ListRuns(ctx context.Context, limit int) ([]*domain.ReconciliationRun, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := r.pool.Query(ctx, `
SELECT id, provider, window_start, window_end, matched_count, missing_count, drift_minor, coalesce(details, '{}'::jsonb), created_at
FROM reconciliation_runs ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("reconciliation list runs: %w", err)
	}
	defer rows.Close()

	var out []*domain.ReconciliationRun
	for rows.Next() {
		var run domain.ReconciliationRun
		if err := rows.Scan(
			(*[16]byte)(&run.ID), &run.Provider, &run.WindowStart, &run.WindowEnd,
			&run.MatchedCount, &run.MissingCount, &run.DriftMinor, &run.Details, &run.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("reconciliation scan: %w", err)
		}
		out = append(out, &run)
	}
	return out, rows.Err()
}
