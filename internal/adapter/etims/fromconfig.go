package etims

import (
	"fmt"
	"strings"

	"github.com/benkivuva/storefront-backend/internal/adapter/etims/mock"
	"github.com/benkivuva/storefront-backend/internal/adapter/etims/oscu"
	"github.com/benkivuva/storefront-backend/internal/config"
	"github.com/benkivuva/storefront-backend/internal/domain"
)

// FromConfig selects the eTIMS adapter. It is the only place the mode string
// is compared, so cmd/api and cmd/worker cannot drift.
func FromConfig(c *config.Config) (domain.TaxInvoiceProvider, error) {
	if c == nil {
		return nil, fmt.Errorf("etims: nil config")
	}
	switch strings.ToLower(strings.TrimSpace(c.ETIMSMode)) {
	case "", "mock":
		return mock.NewProvider(), nil
	case "sandbox", "live":
		p, err := oscu.NewProvider(oscu.Config{
			BaseURL:      c.ETIMSBaseURL,
			TIN:          c.ETIMSTIN,
			BranchID:     c.ETIMSBranchID,
			DeviceSerial: c.ETIMSDeviceSerial,
			CommKey:      c.ETIMSCommKey,
			ClientID:     c.ETIMSClientID,
			ClientSecret: c.ETIMSClientSecret,
			Timeout:      c.ETIMSTimeout,
			TaxCodes: oscu.TaxCodes{
				Standard: c.ETIMSTaxCodeStandard,
				Zero:     c.ETIMSTaxCodeZero,
				Exempt:   c.ETIMSTaxCodeExempt,
			},
		})
		if err != nil {
			return nil, fmt.Errorf("etims %s: %w", c.ETIMSMode, err)
		}
		return p, nil
	default:
		return nil, fmt.Errorf("etims: unknown mode %q", c.ETIMSMode)
	}
}
