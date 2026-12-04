package dto

import (
	"time"

	"github.com/benkivuva/storefront-backend/internal/service"
)

// DataSubjectExport is the admin DSAR response. It mirrors the allowlist in
// the plan: no password hash, token, webhook body, or provider payload.
type DataSubjectExport struct {
	User      DataSubjectUser      `json:"user"`
	Addresses []DataSubjectAddress `json:"addresses"`
	Orders    []DataSubjectOrder   `json:"orders"`
}

type DataSubjectUser struct {
	ID              string    `json:"id"`
	Email           string    `json:"email"`
	Name            string    `json:"name"`
	Role            string    `json:"role"`
	PhoneE164       string    `json:"phone_e164,omitempty"`
	IsActive        bool      `json:"is_active"`
	EmailVerified   bool      `json:"email_verified"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	EmailVerifiedAt time.Time `json:"email_verified_at,omitempty"`
}

type DataSubjectAddress struct {
	ID        string    `json:"id"`
	Recipient string    `json:"recipient"`
	PhoneE164 string    `json:"phone_e164"`
	Line1     string    `json:"line1"`
	Line2     string    `json:"line2,omitempty"`
	Town      string    `json:"town"`
	County    string    `json:"county,omitempty"`
	Notes     string    `json:"notes,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type DataSubjectOrder struct {
	ID               string               `json:"id"`
	OrderNumber      int64                `json:"order_number"`
	Status           string               `json:"status"`
	SubtotalMinor    int64                `json:"subtotal_minor"`
	TaxMinor         int64                `json:"tax_minor"`
	DeliveryFeeMinor int64                `json:"delivery_fee_minor"`
	TotalMinor       int64                `json:"total_minor"`
	Currency         string               `json:"currency"`
	Items            []OrderItem          `json:"items"`
	PaymentExpiresAt time.Time            `json:"payment_expires_at"`
	CreatedAt        time.Time            `json:"created_at"`
	Payments         []DataSubjectPayment `json:"payments"`
	Refunds          []DataSubjectRefund  `json:"refunds"`
	TaxInvoices      []DataSubjectInvoice `json:"tax_invoices"`
}

type DataSubjectPayment struct {
	ID            string    `json:"id"`
	Provider      string    `json:"provider"`
	Method        string    `json:"method"`
	Status        string    `json:"status"`
	AmountMinor   int64     `json:"amount_minor"`
	Currency      string    `json:"currency"`
	ProviderRef   string    `json:"provider_reference,omitempty"`
	ProviderTxnID string    `json:"provider_transaction_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type DataSubjectRefund struct {
	ID          string    `json:"id"`
	PaymentID   string    `json:"payment_id"`
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
	Status      string    `json:"status"`
	ProviderRef string    `json:"provider_reference,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type DataSubjectInvoice struct {
	ID                    string    `json:"id"`
	OrderID               string    `json:"order_id"`
	RefundID              string    `json:"refund_id,omitempty"`
	Kind                  string    `json:"kind"`
	Status                string    `json:"status"`
	Currency              string    `json:"currency"`
	AmountMinor           int64     `json:"amount_minor"`
	TaxMinor              int64     `json:"tax_minor"`
	ProviderRef           string    `json:"provider_reference,omitempty"`
	ProviderInvoiceNumber string    `json:"provider_invoice_number,omitempty"`
	IssuedAt              time.Time `json:"issued_at,omitempty"`
	CreatedAt             time.Time `json:"created_at"`
}

// AnonymiseResponse is returned by the anonymisation endpoint. It contains no
// direct identifiers by design.
type AnonymiseResponse struct {
	UserID     string `json:"user_id"`
	Anonymised bool   `json:"anonymised"`
}

func FromDataSubjectExport(in *service.DataSubjectExport) DataSubjectExport {
	u := in.User
	out := DataSubjectExport{
		User: DataSubjectUser{
			ID:              u.ID().String(),
			Email:           u.Email(),
			Name:            u.Name(),
			Role:            string(u.Role()),
			PhoneE164:       u.PhoneE164(),
			IsActive:        u.IsActive(),
			EmailVerified:   u.IsEmailVerified(),
			CreatedAt:       u.CreatedAt(),
			UpdatedAt:       u.UpdatedAt(),
			EmailVerifiedAt: u.EmailVerifiedAt(),
		},
		Addresses: make([]DataSubjectAddress, len(in.Addresses)),
		Orders:    make([]DataSubjectOrder, len(in.Orders)),
	}
	for i, a := range in.Addresses {
		out.Addresses[i] = DataSubjectAddress{
			ID:        a.ID().String(),
			Recipient: a.Recipient(),
			PhoneE164: a.PhoneE164(),
			Line1:     a.Line1(),
			Line2:     a.Line2(),
			Town:      a.Town(),
			County:    a.County(),
			Notes:     a.Notes(),
			CreatedAt: a.CreatedAt(),
		}
	}
	for i, order := range in.Orders {
		o := order.Order
		dtoOrder := DataSubjectOrder{
			ID:               o.ID().String(),
			OrderNumber:      o.OrderNumber(),
			Status:           string(o.Status()),
			SubtotalMinor:    o.SubtotalMinor(),
			TaxMinor:         o.TaxMinor(),
			DeliveryFeeMinor: o.DeliveryFee().AmountMinor(),
			TotalMinor:       o.TotalMinor(),
			Currency:         string(o.DeliveryFee().Currency()),
			Items:            make([]OrderItem, len(o.Items())),
			PaymentExpiresAt: o.PaymentExpiresAt(),
			CreatedAt:        o.CreatedAt(),
			Payments:         make([]DataSubjectPayment, len(order.Payments)),
			Refunds:          make([]DataSubjectRefund, len(order.Refunds)),
			TaxInvoices:      make([]DataSubjectInvoice, len(order.TaxInvoices)),
		}
		for j, item := range o.Items() {
			dtoOrder.Items[j] = OrderItem{
				ProductID:   item.ProductID.String(),
				SKU:         item.SKU,
				ProductName: item.ProductName,
				Quantity:    item.Quantity,
				UnitPrice:   item.UnitPrice.AmountMinor(),
				TaxClass:    string(item.TaxClass),
				TaxRateBp:   item.TaxRateBp,
				LineVat:     item.LineVat.AmountMinor(),
				LineGross:   item.LineGrossMinor,
			}
		}
		for j, p := range order.Payments {
			dtoOrder.Payments[j] = DataSubjectPayment{
				ID:            p.ID().String(),
				Provider:      p.Provider(),
				Method:        string(p.Method()),
				Status:        string(p.Status()),
				AmountMinor:   p.AmountMinor(),
				Currency:      p.Currency(),
				ProviderRef:   p.ProviderRef(),
				ProviderTxnID: p.ProviderTxnID(),
				CreatedAt:     p.CreatedAt(),
				UpdatedAt:     p.UpdatedAt(),
			}
		}
		for j, r := range order.Refunds {
			dtoOrder.Refunds[j] = DataSubjectRefund{
				ID:          r.ID().String(),
				PaymentID:   r.PaymentID().String(),
				AmountMinor: r.AmountMinor(),
				Currency:    r.Currency(),
				Status:      string(r.Status()),
				ProviderRef: r.ProviderRef(),
				Reason:      r.Reason(),
				CreatedAt:   r.CreatedAt(),
				UpdatedAt:   r.UpdatedAt(),
			}
		}
		for j, inv := range order.TaxInvoices {
			invoice := DataSubjectInvoice{
				ID:                    inv.ID.String(),
				OrderID:               inv.OrderID.String(),
				Kind:                  string(inv.Kind),
				Status:                string(inv.Status),
				Currency:              inv.Currency,
				AmountMinor:           inv.AmountMinor,
				TaxMinor:              inv.TaxMinor,
				ProviderRef:           inv.ProviderRef,
				ProviderInvoiceNumber: inv.ProviderInvoiceNumber,
				IssuedAt:              inv.IssuedAt,
				CreatedAt:             inv.CreatedAt,
			}
			if !inv.RefundID.IsZero() {
				invoice.RefundID = inv.RefundID.String()
			}
			dtoOrder.TaxInvoices[j] = invoice
		}
		out.Orders[i] = dtoOrder
	}
	return out
}
