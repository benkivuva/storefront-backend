package payments

import (
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/benkivuva/storefront-backend/internal/adapter/payments/daraja"
	"github.com/benkivuva/storefront-backend/internal/adapter/payments/mock"
	"github.com/benkivuva/storefront-backend/internal/adapter/payments/paystack"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

var (
	ErrUnknownProvider       = errors.New("payments: unknown provider")
	ErrMethodUnavailable     = errors.New("payments: payment method is not available")
	ErrProviderNotConfigured = errors.New("payments: provider is not configured")
)

type PaystackConfig struct {
	Mode        string
	SecretKey   string
	BaseURL     string
	CallbackURL string
}

type DarajaConfig struct {
	Mode               string
	ConsumerKey        string
	ConsumerSecret     string
	Shortcode          string
	Passkey            string
	BaseURL            string
	CallbackBaseURL    string
	CallbackPathToken  string
	AllowedIPs         []netip.Prefix
	InitiatorName      string
	SecurityCredential string
}

type RegistryConfig struct {
	// Provider is auto|mock|paystack|mpesa_daraja. "auto" registers every
	// provider whose credentials are present.
	Provider string
	// Mode is the global fallback mode: mock|sandbox|live.
	Mode     string
	Paystack PaystackConfig
	Daraja   DarajaConfig
}

// Registry resolves payment providers by method and by provider name. It is
// the only place provider names are compared.
type Registry struct {
	byName   map[string]domain.PaymentProvider
	byMethod map[domain.PaymentMethod]string
	enabled  []domain.PaymentMethod
}

var allMethods = []domain.PaymentMethod{
	domain.MethodCard,
	domain.MethodAirtelMoney,
	domain.MethodMpesa,
}

func NewRegistry(cfg RegistryConfig) (*Registry, error) {
	r := &Registry{
		byName:   make(map[string]domain.PaymentProvider),
		byMethod: make(map[domain.PaymentMethod]string),
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = "mock"
	}
	if provider == "daraja" {
		provider = "mpesa_daraja"
	}

	modeFor := func(name string) string {
		switch name {
		case "paystack":
			if cfg.Paystack.Mode != "" {
				return cfg.Paystack.Mode
			}
		case "mpesa_daraja":
			if cfg.Daraja.Mode != "" {
				return cfg.Daraja.Mode
			}
		}
		if cfg.Mode == "" {
			return "mock"
		}
		return cfg.Mode
	}

	addMock := func() {
		r.byName["mock"] = mock.NewProvider()
	}
	addPaystack := func() error {
		p, err := paystack.NewProvider(paystack.Config{
			SecretKey:   cfg.Paystack.SecretKey,
			BaseURL:     cfg.Paystack.BaseURL,
			CallbackURL: cfg.Paystack.CallbackURL,
		})
		if err != nil {
			return err
		}
		r.byName["paystack"] = p
		return nil
	}
	addDaraja := func() error {
		p, err := daraja.NewProvider(daraja.Config{
			ConsumerKey:        cfg.Daraja.ConsumerKey,
			ConsumerSecret:     cfg.Daraja.ConsumerSecret,
			Shortcode:          cfg.Daraja.Shortcode,
			Passkey:            cfg.Daraja.Passkey,
			BaseURL:            cfg.Daraja.BaseURL,
			CallbackBaseURL:    cfg.Daraja.CallbackBaseURL,
			CallbackPathToken:  cfg.Daraja.CallbackPathToken,
			AllowedIPs:         cfg.Daraja.AllowedIPs,
			InitiatorName:      cfg.Daraja.InitiatorName,
			SecurityCredential: cfg.Daraja.SecurityCredential,
		})
		if err != nil {
			return err
		}
		r.byName["mpesa_daraja"] = p
		return nil
	}

	switch provider {
	case "mock":
		addMock()
		for _, m := range allMethods {
			r.byMethod[m] = "mock"
		}
	case "paystack":
		// An explicit provider only enables the methods it can actually
		// serve. mpesa stays unavailable rather than silently falling
		// through to Paystack.
		if modeFor("paystack") == "mock" {
			addMock()
			r.byMethod[domain.MethodCard] = "mock"
			r.byMethod[domain.MethodAirtelMoney] = "mock"
		} else {
			if err := addPaystack(); err != nil {
				return nil, err
			}
			r.byMethod[domain.MethodCard] = "paystack"
			r.byMethod[domain.MethodAirtelMoney] = "paystack"
		}
	case "mpesa_daraja":
		if modeFor("mpesa_daraja") == "mock" {
			addMock()
			r.byMethod[domain.MethodMpesa] = "mock"
		} else {
			if err := addDaraja(); err != nil {
				return nil, err
			}
			r.byMethod[domain.MethodMpesa] = "mpesa_daraja"
		}
	case "auto":
		paystackEnabled := modeFor("paystack") == "mock" || cfg.Paystack.SecretKey != ""
		darajaEnabled := modeFor("mpesa_daraja") == "mock" || darajaCredentialsComplete(cfg.Daraja)
		if !paystackEnabled && !darajaEnabled {
			return nil, fmt.Errorf("%w: auto requires paystack or daraja credentials", ErrProviderNotConfigured)
		}
		if paystackEnabled {
			if modeFor("paystack") == "mock" {
				addMock()
				r.byMethod[domain.MethodCard] = "mock"
				r.byMethod[domain.MethodAirtelMoney] = "mock"
			} else {
				if err := addPaystack(); err != nil {
					return nil, err
				}
				r.byMethod[domain.MethodCard] = "paystack"
				r.byMethod[domain.MethodAirtelMoney] = "paystack"
			}
		}
		if darajaEnabled {
			if modeFor("mpesa_daraja") == "mock" {
				addMock()
				r.byMethod[domain.MethodMpesa] = "mock"
			} else {
				if err := addDaraja(); err != nil {
					return nil, err
				}
				r.byMethod[domain.MethodMpesa] = "mpesa_daraja"
			}
		}
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownProvider, cfg.Provider)
	}

	if len(r.byName) == 0 {
		return nil, fmt.Errorf("%w: no providers registered", ErrProviderNotConfigured)
	}
	for m := range r.byMethod {
		r.enabled = append(r.enabled, m)
	}
	sort.Slice(r.enabled, func(i, j int) bool { return r.enabled[i] < r.enabled[j] })
	return r, nil
}

func darajaCredentialsComplete(cfg DarajaConfig) bool {
	return cfg.ConsumerKey != "" &&
		cfg.ConsumerSecret != "" &&
		cfg.Shortcode != "" &&
		cfg.Passkey != "" &&
		cfg.CallbackPathToken != ""
}

func (r *Registry) ForMethod(method domain.PaymentMethod) (domain.PaymentProvider, error) {
	name, ok := r.byMethod[method]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrMethodUnavailable, method)
	}
	p, ok := r.byName[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrProviderNotConfigured, name)
	}
	return p, nil
}

func (r *Registry) ForWebhook(provider string) (domain.PaymentProvider, error) {
	return r.ForName(provider)
}

func (r *Registry) ForName(provider string) (domain.PaymentProvider, error) {
	name := strings.ToLower(strings.TrimSpace(provider))
	if name == "daraja" {
		name = "mpesa_daraja"
	}
	if name == "" {
		name = "mock"
	}
	p, ok := r.byName[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProvider, provider)
	}
	return p, nil
}

func (r *Registry) EnabledMethods() []domain.PaymentMethod {
	out := make([]domain.PaymentMethod, len(r.enabled))
	copy(out, r.enabled)
	return out
}

// Names returns the registered provider names, sorted. Used by health/readiness
// reporting and tests.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.byName))
	for name := range r.byName {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

var _ domain.PaymentProviderResolver = (*Registry)(nil)
