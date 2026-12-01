package contract_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/etims/mock"
	"github.com/benkivuva/storefront-backend/internal/adapter/etims/oscu"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

func mockProvider() *mock.Provider { return mock.NewProvider() }

type fixture struct {
	HTTPStatus int             `json:"http_status"`
	Body       json.RawMessage `json:"body"`
}

func loadFixture(t *testing.T, name string) fixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "etims", name+".json"))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var f fixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
	return f
}

func newFixtureServer(t *testing.T, f fixture) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-KRA-TIN") == "" || r.Header.Get("X-KRA-Device-Serial") == "" {
			t.Errorf("missing KRA identity headers")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.HTTPStatus)
		_, _ = w.Write(f.Body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newETIMSProvider(t *testing.T, baseURL string, client *http.Client) *oscu.Provider {
	t.Helper()
	p, err := oscu.NewProvider(oscu.Config{
		BaseURL: baseURL, TIN: "P000000000X", BranchID: "00",
		DeviceSerial: "KRA0000001", CommKey: "comm-key",
		HTTPClient: client, TaxCodes: oscu.TaxCodes{Standard: "A", Zero: "B", Exempt: "C"},
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	return p
}

func saleInvoice() domain.SaleInvoice {
	return domain.SaleInvoice{
		OrderID: domain.ID{0x01}, OrderNumber: 42, InvoiceNumber: 7, Currency: "KES",
		Lines: []domain.InvoiceLine{{
			ItemCode: "ITEM-1", Description: "Widget", Quantity: 2, UnitPriceMinor: 5000,
			GrossMinor: 10000, TaxClass: domain.TaxStandard16, TaxRateBp: 1600, VATMinor: 1379,
		}},
		SubtotalMinor: 10000, TaxMinor: 1379, TotalMinor: 10000,
		IssuedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
	}
}

func creditNote() domain.CreditNote {
	return domain.CreditNote{
		OrderID: domain.ID{0x01}, RefundID: domain.ID{0x02}, InvoiceNumber: 8,
		OriginalInvoiceNo: 7, Currency: "KES", Reason: "customer return",
		Lines: []domain.InvoiceLine{{
			ItemCode: "ITEM-1", Description: "Widget", Quantity: 1, UnitPriceMinor: 5000,
			GrossMinor: 5000, TaxClass: domain.TaxStandard16, TaxRateBp: 1600, VATMinor: 690,
		}},
		SubtotalMinor: 5000, TaxMinor: 690, TotalMinor: 5000,
		IssuedAt: time.Date(2026, 11, 29, 10, 5, 0, 0, time.UTC),
	}
}

func TestETIMSContract(t *testing.T) {
	if providerName(t) != "etims" {
		t.Skip("PROVIDER is not etims")
	}
	ctx := context.Background()

	t.Run("sale success", func(t *testing.T) {
		srv := newFixtureServer(t, loadFixture(t, "sale_success"))
		res, err := newETIMSProvider(t, srv.URL, nil).IssueSale(ctx, saleInvoice())
		if err != nil {
			t.Fatalf("IssueSale: %v", err)
		}
		if res.ProviderRef == "" || res.ProviderInvoiceNumber == "" || res.ReceiptSignature == "" || res.QRPayload == "" {
			t.Fatalf("incomplete receipt: %+v", res)
		}
	})

	t.Run("credit note success", func(t *testing.T) {
		srv := newFixtureServer(t, loadFixture(t, "credit_note_success"))
		res, err := newETIMSProvider(t, srv.URL, nil).IssueCreditNote(ctx, creditNote())
		if err != nil {
			t.Fatalf("IssueCreditNote: %v", err)
		}
		if res.ProviderRef == "" {
			t.Fatalf("missing reference: %+v", res)
		}
	})

	t.Run("status success", func(t *testing.T) {
		srv := newFixtureServer(t, loadFixture(t, "status_success"))
		res, err := newETIMSProvider(t, srv.URL, nil).Status(ctx, "7")
		if err != nil || res.ProviderRef == "" {
			t.Fatalf("Status = (%+v, %v)", res, err)
		}
	})

	for _, tc := range []struct {
		name      string
		fixture   string
		retryable bool
	}{
		{"validation error is permanent", "validation_error", false},
		{"auth error is permanent", "auth_error", false},
		{"rate limit is retryable", "rate_limit", true},
		{"5xx is retryable", "timeout", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newFixtureServer(t, loadFixture(t, tc.fixture))
			_, err := newETIMSProvider(t, srv.URL, nil).IssueSale(ctx, saleInvoice())
			if err == nil || domain.IsRetryable(err) != tc.retryable {
				t.Fatalf("err = %v retryable=%v, want retryable=%v", err, domain.IsRetryable(err), tc.retryable)
			}
		})
	}

	t.Run("duplicate reconciles through status", func(t *testing.T) {
		dupe := loadFixture(t, "duplicate")
		status := loadFixture(t, "status_success")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/invoices/status" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(status.Body)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(dupe.HTTPStatus)
			_, _ = w.Write(dupe.Body)
		}))
		defer srv.Close()
		res, err := newETIMSProvider(t, srv.URL, nil).IssueSale(ctx, saleInvoice())
		if err != nil {
			t.Fatalf("duplicate should adopt issued invoice: %v", err)
		}
		if res.ProviderRef != "KRA-SALE-0001" {
			t.Fatalf("adopted ref = %q", res.ProviderRef)
		}
	})

	t.Run("malformed response is an error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"unexpected":true}`))
		}))
		defer srv.Close()
		if _, err := newETIMSProvider(t, srv.URL, nil).IssueSale(ctx, saleInvoice()); err == nil {
			t.Fatal("expected malformed response error")
		}
	})

	t.Run("timeout is retryable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// Sleep past the client timeout, then return so the test server can
			// shut down cleanly.
			time.Sleep(250 * time.Millisecond)
			_, _ = w.Write([]byte(`{"reference":"late"}`))
		}))
		defer srv.Close()
		client := &http.Client{Timeout: 50 * time.Millisecond}
		_, err := newETIMSProvider(t, srv.URL, client).IssueSale(ctx, saleInvoice())
		if err == nil || !domain.IsRetryable(err) {
			t.Fatalf("timeout err = %v, want retryable", err)
		}
	})
}

// TestETIMSMockNeverCallsNetwork proves the default adapter has no network
// path. Replacing the global transport with a panic RoundTripper would break
// every HTTP call; the mock succeeds instead.
func TestETIMSMockNeverCallsNetwork(t *testing.T) {
	if providerName(t) != "etims" {
		t.Skip("PROVIDER is not etims")
	}
	old := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("mock eTIMS adapter attempted a network call")
		return nil, nil
	})
	defer func() { http.DefaultTransport = old }()

	p := mockProvider()
	res, err := p.IssueSale(context.Background(), saleInvoice())
	if err != nil || res.ProviderRef == "" {
		t.Fatalf("mock IssueSale = (%+v, %v)", res, err)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
