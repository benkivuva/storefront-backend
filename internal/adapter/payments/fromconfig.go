package payments

import (
	"fmt"

	"github.com/benkivuva/storefront-backend/internal/config"
)

// FromConfig builds a registry from the process configuration. Keeping this
// translation in the adapter means cmd/api and cmd/worker share one wiring
// path and cannot drift.
func FromConfig(c *config.Config) (*Registry, error) {
	if c == nil {
		return nil, fmt.Errorf("payments: nil config")
	}
	ips, err := c.ParseDarajaAllowedIPs()
	if err != nil {
		return nil, err
	}
	return NewRegistry(RegistryConfig{
		Provider: c.PaymentProvider,
		Mode:     c.PaymentMode,
		Paystack: PaystackConfig{
			Mode:        c.EffectivePaymentMode("paystack"),
			SecretKey:   c.PaystackSecretKey,
			BaseURL:     c.PaystackBaseURL,
			CallbackURL: c.PaystackCallbackURL,
		},
		Daraja: DarajaConfig{
			Mode:               c.EffectivePaymentMode("mpesa_daraja"),
			ConsumerKey:        c.DarajaConsumerKey,
			ConsumerSecret:     c.DarajaConsumerSecret,
			Shortcode:          c.DarajaShortcode,
			Passkey:            c.DarajaPasskey,
			BaseURL:            c.DarajaBaseURL,
			CallbackBaseURL:    c.DarajaCallbackBaseURL,
			CallbackPathToken:  c.DarajaCallbackPathToken,
			AllowedIPs:         ips,
			InitiatorName:      c.DarajaInitiatorName,
			SecurityCredential: c.DarajaSecurityCredential,
		},
	})
}
