// Package contract is the executable contract for payment providers.
//
// Run it with:
//
//	make test-contract PROVIDER=paystack
//	make test-contract PROVIDER=daraja
//	make test-contract PROVIDER=mock
//
// Every documented failure mode is exercised against a local fixture server,
// so the suite is green without credentials. When credentials arrive, add
// SANDBOX=1 to run the sandbox layer as well. No code changes are required.
package contract_test

import (
	"os"
	"strings"
	"testing"
)

func providerName(t *testing.T) string {
	t.Helper()
	name := strings.ToLower(strings.TrimSpace(os.Getenv("PROVIDER")))
	if name == "" {
		name = "mock"
	}
	switch name {
	case "mock", "paystack", "daraja", "mpesa_daraja", "etims", "bigquery":
		return name
	default:
		t.Fatalf("unknown PROVIDER %q (want mock|paystack|daraja|etims|bigquery)", name)
		return ""
	}
}

func sandboxEnabled() bool {
	return os.Getenv("CONTRACT_SANDBOX") == "1"
}
