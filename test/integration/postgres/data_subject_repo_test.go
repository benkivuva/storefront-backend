package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/postgres"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

func TestSprint9_Anonymise_PreservesFinancialRecords(t *testing.T) {
	pool, gen := setupSprint9DB(t)
	ctx := context.Background()
	repo := postgres.NewDataSubjectRepo(pool)
	now := time.Now().UTC()

	userID := gen.NewID()
	actorID := gen.NewID()
	addressID := gen.NewID()
	orderID := gen.NewID()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, sql)
		}
	}

	exec(`INSERT INTO users (id,email,password_hash,name,created_at,updated_at)
VALUES ($1,'buyer@example.com','bcrypt-hash','Buyer',$2,$2)`, userID.String(), now)
	exec(`INSERT INTO addresses (id,user_id,recipient,phone_e164,line1,town,created_at)
VALUES ($1,$2,'Buyer','+254712345678','1 Main','Nairobi',$3)`, addressID.String(), userID.String(), now)
	exec(`INSERT INTO orders (id,user_id,shipping_address_id,status,subtotal_minor,delivery_fee_minor,tax_minor,total_minor,currency,payment_expires_at,idempotency_key,created_at,updated_at)
VALUES ($1,$2,$3,'PAID',1160,0,160,1160,'KES',$4,'idem-1',$4,$4)`, orderID.String(), userID.String(), addressID.String(), now)
	exec(`INSERT INTO refresh_tokens (id,user_id,family_id,token_hash,expires_at,created_at)
VALUES ($1,$2,$3,'\x10',$4,$4)`, gen.NewID().String(), userID.String(), gen.NewID().String(), now)
	exec(`INSERT INTO password_reset_tokens (id,user_id,token_hash,expires_at,created_at)
VALUES ($1,$2,'\x11',$3,$3)`, gen.NewID().String(), userID.String(), now)
	exec(`INSERT INTO email_verification_tokens (id,user_id,token_hash,expires_at,created_at)
VALUES ($1,$2,'\x12',$3,$3)`, gen.NewID().String(), userID.String(), now)

	audit := domain.AuditEntry{
		Actor: actorID, Action: "user_anonymised", EntityType: "user",
		EntityID: userID.String(), At: now,
	}
	changed, err := repo.AnonymiseUser(ctx, userID, "anon+"+userID.String()+"@invalid", "rotated-hash", now, audit)
	if err != nil {
		t.Fatalf("anonymise: %v", err)
	}
	if !changed {
		t.Fatal("changed = false")
	}

	var email, name, phone, hash string
	var active bool
	if err := pool.QueryRow(ctx, `SELECT email, name, coalesce(phone_e164,''), password_hash, is_active FROM users WHERE id=$1`, userID.String()).
		Scan(&email, &name, &phone, &hash, &active); err != nil {
		t.Fatal(err)
	}
	if email != "anon+"+userID.String()+"@invalid" || name != "Anonymised" || phone != "" || hash != "rotated-hash" || active {
		t.Errorf("user after anonymise: email=%q name=%q phone=%q hash=%q active=%v", email, name, phone, hash, active)
	}

	var addressCount, orderAddressNull, openTokens, resetTokens, verifyTokens int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM addresses WHERE user_id=$1`, userID.String()).Scan(&addressCount); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM orders WHERE id=$1 AND shipping_address_id IS NULL`, orderID.String()).Scan(&orderAddressNull); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE user_id=$1 AND revoked_at IS NULL`, userID.String()).Scan(&openTokens); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM password_reset_tokens WHERE user_id=$1`, userID.String()).Scan(&resetTokens); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM email_verification_tokens WHERE user_id=$1`, userID.String()).Scan(&verifyTokens); err != nil {
		t.Fatal(err)
	}
	if addressCount != 0 || orderAddressNull != 1 || openTokens != 0 || resetTokens != 0 || verifyTokens != 0 {
		t.Errorf("address=%d order_null=%d open_tokens=%d reset=%d verify=%d", addressCount, orderAddressNull, openTokens, resetTokens, verifyTokens)
	}

	var audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE entity_id=$1 AND action='user_anonymised'`, userID.String()).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 1 {
		t.Fatalf("audit rows = %d, want 1", audits)
	}

	changed, err = repo.AnonymiseUser(ctx, userID, "anon+"+userID.String()+"@invalid", "rotated-hash-2", now, audit)
	if err != nil {
		t.Fatalf("second anonymise: %v", err)
	}
	if changed {
		t.Fatal("second anonymise changed = true, want idempotent no-op")
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE entity_id=$1`, userID.String()).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 1 {
		t.Fatalf("second anonymise wrote an audit row: %d", audits)
	}
}
