package contract_test

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/adapter/payments/daraja"
	"github.com/benkivuva/storefront-backend/internal/adapter/payments/paystack"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

// Sandbox validation is PASS/EXTERNAL until credentials arrive. These tests
// are skipped by default and never claim to have verified a real charge.
// Run with SANDBOX=1 once credentials are configured.

func TestPaystackSandbox(t *testing.T) {
	if providerName(t) != "paystack" {
		t.Skip("PROVIDER is not paystack")
	}
	if !sandboxEnabled() {
		t.Skip("EXTERNAL: Paystack sandbox validation pending credential arrival (set SANDBOX=1)")
	}
	key := os.Getenv("PAYSTACK_SECRET_KEY")
	if key == "" {
		t.Fatal("SANDBOX=1 requires PAYSTACK_SECRET_KEY")
	}
	base := os.Getenv("PAYSTACK_BASE_URL")
	if base == "" {
		base = "https://api.paystack.co"
	}
	p, err := paystack.NewProvider(paystack.Config{
		SecretKey: key, BaseURL: base, HTTPClient: &http.Client{Timeout: 30 * time.Second},
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	ref := "contract-" + time.Now().Format("20060102150405")
	res, err := p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02},
		AmountMinor: 100, Currency: "KES", Method: domain.MethodCard,
		Email: "contract@example.com", Reference: ref,
	})
	if err != nil {
		t.Fatalf("sandbox Initiate: %v", err)
	}
	if res.ProviderRef == "" {
		t.Fatal("sandbox returned no provider reference")
	}
	t.Logf("EXTERNAL PASS: Paystack sandbox reference %s", res.ProviderRef)
}

func TestDarajaSandbox(t *testing.T) {
	name := providerName(t)
	if name != "daraja" && name != "mpesa_daraja" {
		t.Skip("PROVIDER is not daraja")
	}
	if !sandboxEnabled() {
		t.Skip("EXTERNAL: Daraja sandbox validation pending credential arrival (set SANDBOX=1)")
	}
	required := []string{
		"DARAJA_CONSUMER_KEY", "DARAJA_CONSUMER_SECRET", "DARAJA_SHORTCODE",
		"DARAJA_PASSKEY", "DARAJA_CALLBACK_PATH_TOKEN", "DARAJA_CALLBACK_BASE_URL",
		"CONTRACT_MPESA_PHONE",
	}
	for _, k := range required {
		if os.Getenv(k) == "" {
			t.Fatalf("SANDBOX=1 requires %s", k)
		}
	}
	base := os.Getenv("DARAJA_BASE_URL")
	if base == "" {
		base = "https://sandbox.safaricom.co.ke"
	}
	p, err := daraja.NewProvider(daraja.Config{
		ConsumerKey:       os.Getenv("DARAJA_CONSUMER_KEY"),
		ConsumerSecret:    os.Getenv("DARAJA_CONSUMER_SECRET"),
		Shortcode:         os.Getenv("DARAJA_SHORTCODE"),
		Passkey:           os.Getenv("DARAJA_PASSKEY"),
		BaseURL:           base,
		CallbackBaseURL:   os.Getenv("DARAJA_CALLBACK_BASE_URL"),
		CallbackPathToken: os.Getenv("DARAJA_CALLBACK_PATH_TOKEN"),
		HTTPClient:        &http.Client{Timeout: 30 * time.Second},
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	res, err := p.Initiate(context.Background(), domain.InitiateRequest{
		PaymentID: domain.ID{0x01}, OrderID: domain.ID{0x02},
		AmountMinor: 100, Currency: "KES", Method: domain.MethodMpesa,
		CustomerPhone: os.Getenv("CONTRACT_MPESA_PHONE"), Reference: "contract",
	})
	if err != nil {
		t.Fatalf("sandbox Initiate: %v", err)
	}
	if res.ProviderRef == "" {
		t.Fatal("sandbox returned no CheckoutRequestID")
	}
	t.Logf("EXTERNAL PASS: Daraja sandbox CheckoutRequestID %s", res.ProviderRef)
}
