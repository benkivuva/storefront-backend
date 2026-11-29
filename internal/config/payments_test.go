package config

import (
	"os"
	"strings"
	"testing"
)

func darajaEnv() map[string]string {
	return map[string]string{
		"DARAJA_CONSUMER_KEY":        "key",
		"DARAJA_CONSUMER_SECRET":     "secret",
		"DARAJA_SHORTCODE":           "174379",
		"DARAJA_PASSKEY":             "passkey",
		"DARAJA_CALLBACK_PATH_TOKEN": strings.Repeat("a", 32),
		"DARAJA_CALLBACK_BASE_URL":   "https://api.example.com",
	}
}

func mergeEnv(base map[string]string, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func TestLoad_PaymentDefaults(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatalf("Load(): %v", err)
	}
	if c.PaymentProvider != "mock" {
		t.Errorf("PaymentProvider = %q", c.PaymentProvider)
	}
	if c.PaymentMode != "sandbox" {
		t.Errorf("PaymentMode = %q", c.PaymentMode)
	}
	if c.EffectivePaymentMode("paystack") != "sandbox" {
		t.Errorf("paystack mode = %q", c.EffectivePaymentMode("paystack"))
	}
	if c.OrphanAutoRefund {
		t.Error("OrphanAutoRefund must default to false (conservative)")
	}
	if c.ReconcileAfter != 10*60*1e9 {
		t.Errorf("ReconcileAfter = %s", c.ReconcileAfter)
	}
}

func TestLoad_PaymentProviderMatrix(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name: "mock in sandbox",
			env:  map[string]string{"PAYMENT_PROVIDER": "mock", "PAYMENT_MODE": "sandbox"},
		},
		{
			name:    "mock in live is fatal",
			env:     map[string]string{"PAYMENT_PROVIDER": "mock", "PAYMENT_MODE": "live"},
			wantErr: "live cannot use the mock",
		},
		{
			name:    "unknown provider",
			env:     map[string]string{"PAYMENT_PROVIDER": "stripe"},
			wantErr: "PAYMENT_PROVIDER must be",
		},
		{
			name:    "paystack sandbox without key",
			env:     map[string]string{"PAYMENT_PROVIDER": "paystack", "PAYMENT_MODE": "sandbox"},
			wantErr: "PAYSTACK_SECRET_KEY required",
		},
		{
			name: "paystack sandbox with key",
			env: map[string]string{
				"PAYMENT_PROVIDER": "paystack", "PAYMENT_MODE": "sandbox",
				"PAYSTACK_SECRET_KEY": "sk_test_x",
			},
		},
		{
			name: "paystack live with key",
			env: map[string]string{
				"PAYMENT_PROVIDER": "paystack", "PAYMENT_MODE": "live",
				"PAYSTACK_SECRET_KEY": "sk_live_x",
			},
		},
		{
			name:    "paystack live without key",
			env:     map[string]string{"PAYMENT_PROVIDER": "paystack", "PAYMENT_MODE": "live"},
			wantErr: "PAYSTACK_SECRET_KEY required",
		},
		{
			name: "paystack per-provider mock override",
			env: map[string]string{
				"PAYMENT_PROVIDER": "paystack", "PAYMENT_MODE": "sandbox", "PAYSTACK_MODE": "mock",
			},
		},
		{
			name:    "daraja without credentials",
			env:     map[string]string{"PAYMENT_PROVIDER": "mpesa_daraja"},
			wantErr: "daraja sandbox mode requires",
		},
		{
			name: "daraja with credentials",
			env:  mergeEnv(darajaEnv(), map[string]string{"PAYMENT_PROVIDER": "mpesa_daraja", "PAYMENT_MODE": "sandbox"}),
		},
		{
			name: "daraja alias",
			env:  mergeEnv(darajaEnv(), map[string]string{"PAYMENT_PROVIDER": "daraja", "PAYMENT_MODE": "sandbox"}),
		},
		{
			name: "daraja short path token",
			env: mergeEnv(darajaEnv(), map[string]string{
				"PAYMENT_PROVIDER": "mpesa_daraja", "DARAJA_CALLBACK_PATH_TOKEN": "short",
			}),
			wantErr: "at least 32 bytes",
		},
		{
			name:    "auto with no credentials",
			env:     map[string]string{"PAYMENT_PROVIDER": "auto", "PAYMENT_MODE": "sandbox"},
			wantErr: "PAYMENT_PROVIDER=auto requires",
		},
		{
			name: "auto with paystack only",
			env: map[string]string{
				"PAYMENT_PROVIDER": "auto", "PAYMENT_MODE": "sandbox",
				"PAYSTACK_SECRET_KEY": "sk_test_x", "PAYSTACK_MODE": "sandbox",
			},
		},
		{
			name: "auto with both",
			env: mergeEnv(darajaEnv(), map[string]string{
				"PAYMENT_PROVIDER": "auto", "PAYMENT_MODE": "sandbox",
				"PAYSTACK_SECRET_KEY": "sk_test_x", "PAYSTACK_MODE": "sandbox",
				"DARAJA_MODE": "sandbox",
			}),
		},
		{
			name:    "invalid mode",
			env:     map[string]string{"PAYMENT_PROVIDER": "mock", "PAYMENT_MODE": "prod"},
			wantErr: "must be mock|sandbox|live",
		},
		{
			name: "bad daraja ip",
			env: mergeEnv(darajaEnv(), map[string]string{
				"PAYMENT_PROVIDER": "mpesa_daraja", "DARAJA_ALLOWED_IPS": "not-a-cidr",
			}),
			wantErr: "DARAJA_ALLOWED_IPS",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stagingEnv(t)
			for _, k := range []string{
				"PAYSTACK_SECRET_KEY", "PAYSTACK_MODE",
				"DARAJA_CONSUMER_KEY", "DARAJA_CONSUMER_SECRET", "DARAJA_SHORTCODE",
				"DARAJA_PASSKEY", "DARAJA_CALLBACK_PATH_TOKEN", "DARAJA_MODE",
				"DARAJA_ALLOWED_IPS", "PAYMENT_MODE", "PAYMENT_PROVIDER",
			} {
				if _, ok := tc.env[k]; ok {
					continue
				}
				// t.Setenv registers restoration; Unsetenv makes the var
				// genuinely absent so envDefault applies.
				t.Setenv(k, "")
				_ = os.Unsetenv(k)
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseDarajaAllowedIPs(t *testing.T) {
	c := &Config{DarajaAllowedIPs: []string{"196.201.214.0/24", " 10.0.0.0/8 ", ""}}
	prefixes, err := c.ParseDarajaAllowedIPs()
	if err != nil {
		t.Fatalf("ParseDarajaAllowedIPs: %v", err)
	}
	if len(prefixes) != 2 {
		t.Fatalf("got %d prefixes", len(prefixes))
	}
}
