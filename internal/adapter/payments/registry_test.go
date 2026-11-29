package payments_test

import (
	"errors"
	"testing"

	"github.com/benkivuva/storefront-backend/internal/adapter/payments"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

func TestRegistry_Mock(t *testing.T) {
	r, err := payments.NewRegistry(payments.RegistryConfig{Provider: "mock", Mode: "mock"})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	for _, m := range []domain.PaymentMethod{domain.MethodCard, domain.MethodAirtelMoney, domain.MethodMpesa} {
		p, err := r.ForMethod(m)
		if err != nil {
			t.Fatalf("ForMethod(%s): %v", m, err)
		}
		if p.Name() != "mock" {
			t.Errorf("provider = %s", p.Name())
		}
	}
	if got := len(r.EnabledMethods()); got != 3 {
		t.Errorf("enabled methods = %d", got)
	}
	if _, err := r.ForName("paystack"); !errors.Is(err, payments.ErrUnknownProvider) {
		t.Errorf("expected ErrUnknownProvider, got %v", err)
	}
}

func TestRegistry_PaystackRoutesCardAndAirtel(t *testing.T) {
	r, err := payments.NewRegistry(payments.RegistryConfig{
		Provider: "paystack",
		Mode:     "sandbox",
		Paystack: payments.PaystackConfig{SecretKey: "sk_test_x"},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	for _, m := range []domain.PaymentMethod{domain.MethodCard, domain.MethodAirtelMoney} {
		p, err := r.ForMethod(m)
		if err != nil || p.Name() != "paystack" {
			t.Fatalf("ForMethod(%s) = (%v, %v)", m, p, err)
		}
	}
	if _, err := r.ForMethod(domain.MethodMpesa); !errors.Is(err, payments.ErrMethodUnavailable) {
		t.Errorf("mpesa should be unavailable, got %v", err)
	}
}

func TestRegistry_DarajaRoutesMpesa(t *testing.T) {
	r, err := payments.NewRegistry(payments.RegistryConfig{
		Provider: "mpesa_daraja",
		Mode:     "sandbox",
		Daraja: payments.DarajaConfig{
			ConsumerKey: "k", ConsumerSecret: "s", Shortcode: "174379",
			Passkey: "p", CallbackPathToken: "01234567890123456789012345678901",
			CallbackBaseURL: "https://api.example.com",
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	p, err := r.ForMethod(domain.MethodMpesa)
	if err != nil || p.Name() != "mpesa_daraja" {
		t.Fatalf("ForMethod(mpesa) = (%v, %v)", p, err)
	}
	if _, err := r.ForMethod(domain.MethodCard); !errors.Is(err, payments.ErrMethodUnavailable) {
		t.Errorf("card should be unavailable, got %v", err)
	}
	// The webhook resolver accepts the short alias.
	if _, err := r.ForWebhook("daraja"); err != nil {
		t.Errorf("ForWebhook(daraja): %v", err)
	}
}

func TestRegistry_Auto(t *testing.T) {
	r, err := payments.NewRegistry(payments.RegistryConfig{
		Provider: "auto",
		Mode:     "sandbox",
		Paystack: payments.PaystackConfig{SecretKey: "sk_test_x"},
		Daraja: payments.DarajaConfig{
			ConsumerKey: "k", ConsumerSecret: "s", Shortcode: "174379",
			Passkey: "p", CallbackPathToken: "01234567890123456789012345678901",
			CallbackBaseURL: "https://api.example.com",
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if len(r.EnabledMethods()) != 3 {
		t.Errorf("enabled methods = %v", r.EnabledMethods())
	}
	card, _ := r.ForMethod(domain.MethodCard)
	mpesa, _ := r.ForMethod(domain.MethodMpesa)
	if card.Name() != "paystack" || mpesa.Name() != "mpesa_daraja" {
		t.Errorf("routing = %s / %s", card.Name(), mpesa.Name())
	}
}

func TestRegistry_AutoWithoutCredentials(t *testing.T) {
	_, err := payments.NewRegistry(payments.RegistryConfig{Provider: "auto", Mode: "sandbox"})
	if !errors.Is(err, payments.ErrProviderNotConfigured) {
		t.Fatalf("expected ErrProviderNotConfigured, got %v", err)
	}
}

func TestRegistry_UnknownProvider(t *testing.T) {
	_, err := payments.NewRegistry(payments.RegistryConfig{Provider: "stripe"})
	if !errors.Is(err, payments.ErrUnknownProvider) {
		t.Fatalf("expected ErrUnknownProvider, got %v", err)
	}
}

func TestRegistry_PerProviderMockOverride(t *testing.T) {
	r, err := payments.NewRegistry(payments.RegistryConfig{
		Provider: "paystack",
		Mode:     "live",
		Paystack: payments.PaystackConfig{Mode: "mock"},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	p, err := r.ForMethod(domain.MethodCard)
	if err != nil || p.Name() != "mock" {
		t.Fatalf("expected mock override, got (%v, %v)", p, err)
	}
}
