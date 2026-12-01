package oscu

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// This file owns every KRA/OSCU field name. The public specification is not
// yet verified against KRA onboarding docs (architecture assumption A5), so
// keeping the mapping isolated means a field rename is a one-file change and
// never leaks into the service or domain layers.

type lineJSON struct {
	ItemCode    string `json:"item_code"`
	Description string `json:"description"`
	Quantity    int    `json:"quantity"`
	UnitPrice   string `json:"unit_price"`
	Gross       string `json:"gross_amount"`
	TaxCode     string `json:"tax_code"`
	TaxRate     string `json:"tax_rate"`
	VAT         string `json:"vat_amount"`
	ProductID   string `json:"product_id,omitempty"`
}

type saleRequestJSON struct {
	InvoiceNumber string     `json:"invoice_number"`
	OrderNumber   string     `json:"order_number"`
	Currency      string     `json:"currency"`
	Subtotal      string     `json:"subtotal"`
	Tax           string     `json:"tax"`
	Total         string     `json:"total"`
	IssuedAt      string     `json:"issued_at"`
	Lines         []lineJSON `json:"lines"`
}

type creditNoteRequestJSON struct {
	InvoiceNumber   string     `json:"invoice_number"`
	OriginalInvoice string     `json:"original_invoice_number"`
	OrderID         string     `json:"order_id"`
	RefundID        string     `json:"refund_id"`
	Currency        string     `json:"currency"`
	Reason          string     `json:"reason"`
	Subtotal        string     `json:"subtotal"`
	Tax             string     `json:"tax"`
	Total           string     `json:"total"`
	IssuedAt        string     `json:"issued_at"`
	Lines           []lineJSON `json:"lines"`
}

type statusRequestJSON struct {
	Reference string `json:"reference"`
}

type responseJSON struct {
	Reference     string `json:"reference"`
	InvoiceNumber string `json:"invoice_number"`
	Signature     string `json:"receipt_signature"`
	QRPayload     string `json:"qr_payload"`
	IssuedAt      string `json:"issued_at"`
	Code          string `json:"code"`
	Message       string `json:"message"`
}

func buildSaleRequest(inv domain.SaleInvoice, codes TaxCodes) saleRequestJSON {
	return saleRequestJSON{
		InvoiceNumber: strconv.FormatInt(inv.InvoiceNumber, 10),
		OrderNumber:   strconv.FormatInt(inv.OrderNumber, 10),
		Currency:      inv.Currency,
		Subtotal:      formatMinor(inv.SubtotalMinor),
		Tax:           formatMinor(inv.TaxMinor),
		Total:         formatMinor(inv.TotalMinor),
		IssuedAt:      formatTime(inv.IssuedAt),
		Lines:         buildLines(inv.Lines, codes),
	}
}

func buildCreditNoteRequest(cn domain.CreditNote, codes TaxCodes) creditNoteRequestJSON {
	return creditNoteRequestJSON{
		InvoiceNumber:   strconv.FormatInt(cn.InvoiceNumber, 10),
		OriginalInvoice: strconv.FormatInt(cn.OriginalInvoiceNo, 10),
		OrderID:         cn.OrderID.String(),
		RefundID:        cn.RefundID.String(),
		Currency:        cn.Currency,
		Reason:          cn.Reason,
		Subtotal:        formatMinor(cn.SubtotalMinor),
		Tax:             formatMinor(cn.TaxMinor),
		Total:           formatMinor(cn.TotalMinor),
		IssuedAt:        formatTime(cn.IssuedAt),
		Lines:           buildLines(cn.Lines, codes),
	}
}

func buildLines(lines []domain.InvoiceLine, codes TaxCodes) []lineJSON {
	out := make([]lineJSON, len(lines))
	for i, l := range lines {
		out[i] = lineJSON{
			ItemCode:    l.ItemCode,
			Description: l.Description,
			Quantity:    l.Quantity,
			UnitPrice:   formatMinor(l.UnitPriceMinor),
			Gross:       formatMinor(l.GrossMinor),
			TaxCode:     codes.For(l.TaxClass),
			TaxRate:     formatRate(l.TaxRateBp),
			VAT:         formatMinor(l.VATMinor),
			ProductID:   l.ProductID.String(),
		}
	}
	return out
}

// formatMinor renders integer minor units as a decimal string. It never uses
// float64, so 999999999999 minor units cannot lose precision.
func formatMinor(amount int64) string {
	neg := amount < 0
	if neg {
		amount = -amount
	}
	whole := amount / 100
	frac := amount % 100
	s := strconv.FormatInt(whole, 10) + "." + fmt.Sprintf("%02d", frac)
	if neg {
		return "-" + s
	}
	return s
}

func formatRate(bp int) string {
	whole := bp / 100
	frac := bp % 100
	return fmt.Sprintf("%d.%02d", whole, frac)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func parseIssued(body []byte, now time.Time) (domain.IssuedInvoice, error) {
	var raw responseJSON
	if err := json.Unmarshal(body, &raw); err != nil {
		return domain.IssuedInvoice{}, fmt.Errorf("decode response: %w", err)
	}
	if raw.Reference == "" && raw.InvoiceNumber == "" {
		return domain.IssuedInvoice{}, fmt.Errorf("response has neither reference nor invoice_number")
	}
	issuedAt := now
	if raw.IssuedAt != "" {
		if t, err := time.Parse(time.RFC3339, raw.IssuedAt); err == nil {
			issuedAt = t
		}
	}
	return domain.IssuedInvoice{
		ProviderRef:           raw.Reference,
		ProviderInvoiceNumber: raw.InvoiceNumber,
		ReceiptSignature:      raw.Signature,
		QRPayload:             raw.QRPayload,
		IssuedAt:              issuedAt,
		RawResponse:           append([]byte(nil), body...),
	}, nil
}

func responseMessage(body []byte) string {
	var raw responseJSON
	if err := json.Unmarshal(body, &raw); err != nil {
		return strings.TrimSpace(string(body))
	}
	if raw.Message != "" {
		return raw.Message
	}
	if raw.Code != "" {
		return raw.Code
	}
	return strings.TrimSpace(string(body))
}
