package dto

import (
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type TaxInvoiceResponse struct {
	ID                    string     `json:"id"`
	InvoiceNumber         int64      `json:"invoice_number"`
	OrderID               string     `json:"order_id"`
	RefundID              string     `json:"refund_id,omitempty"`
	Kind                  string     `json:"kind"`
	Status                string     `json:"status"`
	Currency              string     `json:"currency"`
	AmountMinor           int64      `json:"amount_minor"`
	TaxMinor              int64      `json:"tax_minor"`
	ProviderRef           string     `json:"provider_reference,omitempty"`
	ProviderInvoiceNumber string     `json:"provider_invoice_number,omitempty"`
	ReceiptSignature      string     `json:"receipt_signature,omitempty"`
	QRPayload             string     `json:"qr_payload,omitempty"`
	Attempts              int        `json:"attempts"`
	NextAttemptAt         *time.Time `json:"next_attempt_at,omitempty"`
	LastError             string     `json:"last_error,omitempty"`
	IssuedAt              *time.Time `json:"issued_at,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

func FromTaxInvoice(inv *domain.TaxInvoice) TaxInvoiceResponse {
	resp := TaxInvoiceResponse{
		ID:                    inv.ID.String(),
		InvoiceNumber:         inv.InvoiceNumber,
		OrderID:               inv.OrderID.String(),
		Kind:                  string(inv.Kind),
		Status:                string(inv.Status),
		Currency:              inv.Currency,
		AmountMinor:           inv.AmountMinor,
		TaxMinor:              inv.TaxMinor,
		ProviderRef:           inv.ProviderRef,
		ProviderInvoiceNumber: inv.ProviderInvoiceNumber,
		ReceiptSignature:      inv.ReceiptSignature,
		QRPayload:             inv.QRPayload,
		Attempts:              inv.Attempts,
		LastError:             inv.LastError,
		CreatedAt:             inv.CreatedAt,
		UpdatedAt:             inv.UpdatedAt,
	}
	if !inv.RefundID.IsZero() {
		resp.RefundID = inv.RefundID.String()
	}
	if !inv.NextAttemptAt.IsZero() {
		t := inv.NextAttemptAt
		resp.NextAttemptAt = &t
	}
	if !inv.IssuedAt.IsZero() {
		t := inv.IssuedAt
		resp.IssuedAt = &t
	}
	return resp
}

type TaxInvoiceListResponse struct {
	Invoices   []TaxInvoiceResponse `json:"invoices"`
	NextCursor string               `json:"next_cursor,omitempty"`
}

type OrderTaxInvoiceResponse struct {
	OrderID     string               `json:"order_id"`
	ETIMSStatus string               `json:"etims_status"`
	Sale        *TaxInvoiceResponse  `json:"sale"`
	CreditNotes []TaxInvoiceResponse `json:"credit_notes"`
}
