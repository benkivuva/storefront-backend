package domain

import (
	"context"
	"time"
)

// DataSubjectRepository performs the identity-erasing transaction. It is
// deliberately narrow: reading profile data uses the ordinary repositories,
// while anonymisation must touch users, addresses, credentials, and orders in
// one transaction.
type DataSubjectRepository interface {
	// AnonymiseUser replaces direct identifiers, revokes credentials, and
	// detaches addresses. It writes the audit row in the same transaction and
	// returns false when the user was already anonymised so callers do not
	// duplicate side effects.
	AnonymiseUser(ctx context.Context, userID ID, anonEmail, passwordHash string, at time.Time, audit AuditEntry) (bool, error)
}
