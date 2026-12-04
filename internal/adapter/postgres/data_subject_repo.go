package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// DataSubjectRepo owns the single transaction that erases direct
// identifiers. Orders, payments, refunds, and tax invoices are never deleted:
// they are financial and statutory records.
type DataSubjectRepo struct {
	pool *pgxpool.Pool
}

func NewDataSubjectRepo(pool *pgxpool.Pool) *DataSubjectRepo {
	return &DataSubjectRepo{pool: pool}
}

func (r *DataSubjectRepo) AnonymiseUser(ctx context.Context, userID domain.ID, anonEmail, passwordHash string, at time.Time, audit domain.AuditEntry) (bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("anonymise tx begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentEmail string
	err = tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1 FOR UPDATE`, toUUID(userID)).Scan(&currentEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, domain.ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("anonymise load user: %w", err)
	}
	if currentEmail == anonEmail {
		// Already anonymised. Commit the read-only transaction and let the
		// caller treat the request as a successful no-op.
		return false, tx.Commit(ctx)
	}

	if _, err := tx.Exec(ctx, `
UPDATE users
SET email = $2, password_hash = $3, name = 'Anonymised',
    phone_e164 = NULL, is_active = FALSE, email_verified_at = NULL,
    updated_at = $4
WHERE id = $1`, toUUID(userID), anonEmail, passwordHash, at); err != nil {
		return false, fmt.Errorf("anonymise user: %w", err)
	}

	// Orders keep their line snapshots and amounts, but must not reference a
	// deleted address.
	if _, err := tx.Exec(ctx,
		`UPDATE orders SET shipping_address_id = NULL WHERE user_id = $1`, toUUID(userID)); err != nil {
		return false, fmt.Errorf("anonymise detach orders: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM addresses WHERE user_id = $1`, toUUID(userID)); err != nil {
		return false, fmt.Errorf("anonymise addresses: %w", err)
	}

	// Revoke every credential: refresh tokens, password-reset links, and
	// email-verification links.
	if _, err := tx.Exec(ctx, `
UPDATE refresh_tokens SET revoked_at = $2
WHERE user_id = $1 AND revoked_at IS NULL`, toUUID(userID), at); err != nil {
		return false, fmt.Errorf("anonymise refresh tokens: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM password_reset_tokens WHERE user_id = $1`, toUUID(userID)); err != nil {
		return false, fmt.Errorf("anonymise password reset tokens: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM email_verification_tokens WHERE user_id = $1`, toUUID(userID)); err != nil {
		return false, fmt.Errorf("anonymise email verification tokens: %w", err)
	}

	// Audit in the same transaction: the action and the erasure commit or
	// roll back together. The row deliberately contains no PII.
	if _, err := tx.Exec(ctx, `
INSERT INTO audit_log (actor, action, entity_type, entity_id, before, after, ip, created_at)
VALUES ($1,$2,$3,$4,NULL,NULL,$5,$6)`,
		toUUID(audit.Actor), audit.Action, audit.EntityType, audit.EntityID,
		toNetip(audit.IP), audit.At); err != nil {
		return false, fmt.Errorf("anonymise audit: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("anonymise commit: %w", err)
	}
	return true, nil
}
