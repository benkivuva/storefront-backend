package service

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// DataSubjectOrder is one order plus every payment, refund, and tax invoice
// reference tied to it. Only allowlisted fields are returned; provider
// payloads and raw event bodies are never loaded.
type DataSubjectOrder struct {
	Order       *domain.Order
	Payments    []*domain.Payment
	Refunds     []*domain.Refund
	TaxInvoices []*domain.TaxInvoice
}

// DataSubjectExport is the complete DSAR payload for one user.
type DataSubjectExport struct {
	User      domain.User
	Addresses []domain.Address
	Orders    []DataSubjectOrder
}

// DataSubjectService assembles exports and performs identity erasure. Reads
// use the ordinary repositories so the export matches what the rest of the
// system sees; erasure goes through one dedicated transaction.
type DataSubjectService struct {
	users       domain.UserRepository
	addresses   domain.AddressRepository
	orders      domain.OrderRepository
	payments    domain.PaymentRepository
	refunds     domain.RefundRepository
	taxInvoices domain.TaxInvoiceRepository
	subject     domain.DataSubjectRepository
	hasher      domain.PasswordHasher
	ids         domain.IDGenerator
	clock       domain.Clock
}

func NewDataSubjectService(
	users domain.UserRepository,
	addresses domain.AddressRepository,
	orders domain.OrderRepository,
	payments domain.PaymentRepository,
	refunds domain.RefundRepository,
	taxInvoices domain.TaxInvoiceRepository,
	subject domain.DataSubjectRepository,
	hasher domain.PasswordHasher,
	ids domain.IDGenerator,
	clock domain.Clock,
) *DataSubjectService {
	return &DataSubjectService{
		users: users, addresses: addresses, orders: orders,
		payments: payments, refunds: refunds, taxInvoices: taxInvoices,
		subject: subject, hasher: hasher, ids: ids, clock: clock,
	}
}

// Export returns profile, addresses, orders, payments, refunds, and tax
// invoice references for one user. Password hashes, refresh tokens, webhook
// bodies, and provider payloads stay out of the result by construction.
func (s *DataSubjectService) Export(ctx context.Context, userID domain.ID) (*DataSubjectExport, error) {
	user, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("export user: %w", err)
	}
	addresses, err := s.addresses.ListByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("export addresses: %w", err)
	}
	orders, err := s.orders.ListByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("export orders: %w", err)
	}

	out := &DataSubjectExport{
		User:      user,
		Addresses: addresses,
		Orders:    make([]DataSubjectOrder, 0, len(orders)),
	}
	for _, order := range orders {
		payments, err := s.payments.ListByOrder(ctx, order.ID())
		if err != nil {
			return nil, fmt.Errorf("export payments: %w", err)
		}
		refunds, err := s.refunds.ListByOrder(ctx, order.ID())
		if err != nil {
			return nil, fmt.Errorf("export refunds: %w", err)
		}
		invoices, err := s.taxInvoices.List(ctx, domain.TaxInvoiceFilter{OrderID: order.ID()}, 200, time.Time{})
		if err != nil {
			return nil, fmt.Errorf("export tax invoices: %w", err)
		}
		out.Orders = append(out.Orders, DataSubjectOrder{
			Order:       order,
			Payments:    payments,
			Refunds:     refunds,
			TaxInvoices: invoices,
		})
	}
	return out, nil
}

// Anonymise replaces direct identifiers, revokes credentials, and deletes
// addresses in one transaction. The audit row is written in that transaction
// with actor, target, and timestamp only.
func (s *DataSubjectService) Anonymise(ctx context.Context, userID, actor domain.ID, ip netip.Addr) (bool, error) {
	// The replacement password is random and never returned. Hashing it keeps
	// the stored value a valid verifier so login fails normally rather than
	// erroring on a malformed hash.
	secret := s.ids.NewID().String()
	hash, err := s.hasher.Hash(secret)
	if err != nil {
		return false, fmt.Errorf("anonymise password hash: %w", err)
	}

	now := s.clock.Now()
	anonEmail := "anon+" + userID.String() + "@invalid"
	changed, err := s.subject.AnonymiseUser(ctx, userID, anonEmail, hash, now, domain.AuditEntry{
		Actor:      actor,
		Action:     "user_anonymised",
		EntityType: "user",
		EntityID:   userID.String(),
		IP:         ip,
		At:         now,
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}
