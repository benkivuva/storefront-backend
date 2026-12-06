package config

import (
	"crypto/ed25519"
	crand "crypto/rand"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

type Env string

const (
	EnvLocal      Env = "local"
	EnvStaging    Env = "staging"
	EnvProduction Env = "production"
)

// LockoutStep is one entry in the escalating-backoff schedule.
type LockoutStep struct {
	MinFailures int
	Wait        time.Duration
}

// PreviousKey is a public key retained for verification during JWT rotation.
type PreviousKey struct {
	KID    string
	Public ed25519.PublicKey
}

type Config struct {
	Env                  Env           `env:"ENV"                    envDefault:"local"`
	HTTPAddr             string        `env:"HTTP_ADDR"              envDefault:":8080"`
	InternalAddr         string        `env:"INTERNAL_ADDR"          envDefault:":9090"`
	LogLevel             slog.Level    `env:"LOG_LEVEL"              envDefault:"info"`
	ShutdownTimeout      time.Duration `env:"SHUTDOWN_TIMEOUT"       envDefault:"30s"`
	ShutdownPropagation  time.Duration `env:"SHUTDOWN_PROPAGATION"   envDefault:"5s"`
	DatabaseURL          string        `env:"DATABASE_URL"`
	MigrationDatabaseURL string        `env:"MIGRATION_DATABASE_URL"`
	DBMaxConns           int32         `env:"DB_MAX_CONNS"           envDefault:"20"`
	DBMinConns           int32         `env:"DB_MIN_CONNS"           envDefault:"2"`

	RedisCacheURL   string `env:"REDIS_CACHE_URL"   envDefault:"redis://localhost:6379/0"`
	RedisStreamsURL string `env:"REDIS_STREAMS_URL" envDefault:"redis://localhost:6380/0"`

	JWTPrivateKeyB64 string        `env:"JWT_PRIVATE_KEY_B64"`
	JWTSigningKID    string        `env:"JWT_SIGNING_KID"        envDefault:"kid-local"`
	JWTPPreviousKeys string        `env:"JWT_PREVIOUS_KEYS"`
	JWTIssuer        string        `env:"JWT_ISSUER"             envDefault:"storefront-backend"`
	JWTAudience      string        `env:"JWT_AUDIENCE"           envDefault:"storefront"`
	JWTAccessTTL     time.Duration `env:"JWT_ACCESS_TTL"         envDefault:"15m"`
	JWTRefreshTTL    time.Duration `env:"JWT_REFRESH_TTL"        envDefault:"168h"`

	CORSAllowedOrigins []string `env:"CORS_ALLOWED_ORIGINS" envSeparator:","`
	TrustedProxyCIDRs  []string `env:"TRUSTED_PROXY_CIDRS"  envSeparator:","`

	RateLimitAuthCapacity   int           `env:"RATE_LIMIT_AUTH_CAPACITY"   envDefault:"5"`
	RateLimitAuthWindow     time.Duration `env:"RATE_LIMIT_AUTH_WINDOW"     envDefault:"1m"`
	RateLimitGlobalCapacity int           `env:"RATE_LIMIT_GLOBAL_CAPACITY" envDefault:"100"`
	RateLimitGlobalWindow   time.Duration `env:"RATE_LIMIT_GLOBAL_WINDOW"   envDefault:"1m"`

	LockoutSchedule  string        `env:"LOCKOUT_SCHEDULE"   envDefault:"3:100ms,10:1m,20:15m"`
	LockoutRecordTTL time.Duration `env:"LOCKOUT_RECORD_TTL" envDefault:"24h"`

	// PaymentProvider selects the adapter from the provider registry.
	// PaymentMode is the default mode for every provider; per-provider modes
	// override it. "auto" registers every provider whose credentials are set.
	PaymentProvider string `env:"PAYMENT_PROVIDER" envDefault:"mock"`
	PaymentMode     string `env:"PAYMENT_MODE"     envDefault:"sandbox"`

	PaystackMode        string `env:"PAYSTACK_MODE"`
	PaystackSecretKey   string `env:"PAYSTACK_SECRET_KEY"`
	PaystackPublicKey   string `env:"PAYSTACK_PUBLIC_KEY"`
	PaystackBaseURL     string `env:"PAYSTACK_BASE_URL"     envDefault:"https://api.paystack.co"`
	PaystackCallbackURL string `env:"PAYSTACK_CALLBACK_URL"`

	DarajaMode               string   `env:"DARAJA_MODE"`
	DarajaConsumerKey        string   `env:"DARAJA_CONSUMER_KEY"`
	DarajaConsumerSecret     string   `env:"DARAJA_CONSUMER_SECRET"`
	DarajaShortcode          string   `env:"DARAJA_SHORTCODE"`
	DarajaPasskey            string   `env:"DARAJA_PASSKEY"`
	DarajaBaseURL            string   `env:"DARAJA_BASE_URL" envDefault:"https://sandbox.safaricom.co.ke"`
	DarajaCallbackBaseURL    string   `env:"DARAJA_CALLBACK_BASE_URL"`
	DarajaCallbackPathToken  string   `env:"DARAJA_CALLBACK_PATH_TOKEN"`
	DarajaAllowedIPs         []string `env:"DARAJA_ALLOWED_IPS" envSeparator:","`
	DarajaInitiatorName      string   `env:"DARAJA_INITIATOR_NAME"`
	DarajaSecurityCredential string   `env:"DARAJA_SECURITY_CREDENTIAL"`

	ReconcileAfter    time.Duration `env:"RECONCILE_AFTER"    envDefault:"10m"`
	ReconcileBatch    int           `env:"RECONCILE_BATCH"    envDefault:"100"`
	ReconcileInterval time.Duration `env:"RECONCILE_INTERVAL" envDefault:"5m"`
	OrphanAutoRefund  bool          `env:"ORPHAN_AUTO_REFUND" envDefault:"false"`
	RefundMaxAge      time.Duration `env:"REFUND_MAX_AGE"     envDefault:"4320h"`

	// eTIMS (KRA tax invoicing). The mock mode is the local/CI default and
	// never opens a socket. Sandbox and live refuse to start without
	// credentials; live additionally requires an explicit Finance sign-off.
	ETIMSMode              string        `env:"ETIMS_MODE"             envDefault:"mock"`
	ETIMSBaseURL           string        `env:"ETIMS_BASE_URL"`
	ETIMSTIN               string        `env:"ETIMS_TIN"`
	ETIMSBranchID          string        `env:"ETIMS_BRANCH_ID"        envDefault:"00"`
	ETIMSDeviceSerial      string        `env:"ETIMS_DEVICE_SERIAL"`
	ETIMSCommKey           string        `env:"ETIMS_COMM_KEY"`
	ETIMSClientID          string        `env:"ETIMS_CLIENT_ID"`
	ETIMSClientSecret      string        `env:"ETIMS_CLIENT_SECRET"`
	ETIMSTimeout           time.Duration `env:"ETIMS_TIMEOUT"          envDefault:"10s"`
	ETIMSMaxAttempts       int           `env:"ETIMS_MAX_ATTEMPTS"     envDefault:"8"`
	ETIMSRetryBase         time.Duration `env:"ETIMS_RETRY_BASE"       envDefault:"30s"`
	ETIMSRetryMax          time.Duration `env:"ETIMS_RETRY_MAX"        envDefault:"30m"`
	ETIMSPauseAfter        time.Duration `env:"ETIMS_PAUSE_AFTER"      envDefault:"1h"`
	ETIMSRetryInterval     time.Duration `env:"ETIMS_RETRY_INTERVAL"   envDefault:"15s"`
	ETIMSBatch             int           `env:"ETIMS_BATCH"            envDefault:"25"`
	ETIMSCreditWait        time.Duration `env:"ETIMS_CREDIT_WAIT"      envDefault:"30s"`
	ETIMSIssueForAll       bool          `env:"ETIMS_ISSUE_FOR_ALL"    envDefault:"true"`
	ETIMSTaxCodeStandard   string        `env:"ETIMS_TAX_CODE_STANDARD" envDefault:"A"`
	ETIMSTaxCodeZero       string        `env:"ETIMS_TAX_CODE_ZERO"     envDefault:"B"`
	ETIMSTaxCodeExempt     string        `env:"ETIMS_TAX_CODE_EXEMPT"   envDefault:"C"`
	ETIMSDeliveryItemCode  string        `env:"ETIMS_DELIVERY_ITEM_CODE" envDefault:"DELIVERY"`
	ETIMSDeliveryTaxClass  string        `env:"ETIMS_DELIVERY_TAX_CLASS" envDefault:"ZERO_RATED"`
	ETIMSDeliveryTaxRateBp int           `env:"ETIMS_DELIVERY_TAX_RATE_BP" envDefault:"0"`
	ETIMSLiveSignoff       bool          `env:"ETIMS_LIVE_SIGNOFF"     envDefault:"false"`

	// Analytics reads. The API service account is read-only on marts.
	AnalyticsMode            string        `env:"ANALYTICS_MODE"             envDefault:"mock"`
	AnalyticsTimeout         time.Duration `env:"ANALYTICS_TIMEOUT"          envDefault:"5s"`
	AnalyticsCacheTTL        time.Duration `env:"ANALYTICS_CACHE_TTL"        envDefault:"5m"`
	AnalyticsCurrency        string        `env:"ANALYTICS_CURRENCY"         envDefault:"KES"`
	AnalyticsCircuitFailures int           `env:"ANALYTICS_CIRCUIT_FAILURES" envDefault:"5"`
	AnalyticsCircuitCooldown time.Duration `env:"ANALYTICS_CIRCUIT_COOLDOWN" envDefault:"30s"`
	BigQueryProject          string        `env:"BIGQUERY_PROJECT"`
	BigQueryMartsDataset     string        `env:"BIGQUERY_MARTS_DATASET"     envDefault:"marts"`
	BigQueryLocation         string        `env:"BIGQUERY_LOCATION"          envDefault:"EU"`
	BigQueryMaxBytesBilled   int64         `env:"BIGQUERY_MAX_BYTES_BILLED"  envDefault:"1073741824"`

	// Datasync writes. The worker service account is write-only on raw.
	DataSyncMode          string        `env:"DATASYNC_MODE"          envDefault:"mock"`
	BigQueryRawDataset    string        `env:"BIGQUERY_RAW_DATASET"   envDefault:"raw"`
	DataSyncBatchSize     int           `env:"DATASYNC_BATCH_SIZE"     envDefault:"500"`
	DataSyncFlushInterval time.Duration `env:"DATASYNC_FLUSH_INTERVAL" envDefault:"2m"`
	DataSyncMaxAttempts   int           `env:"DATASYNC_MAX_ATTEMPTS"   envDefault:"5"`
	DataSyncRetention     time.Duration `env:"DATASYNC_RETENTION"      envDefault:"720h"`
	DataSyncStreams       string        `env:"DATASYNC_STREAMS"        envDefault:"order,product,payment,refund"`

	// Retention windows for the nightly cleanup job. Batches bound the work
	// per run; a backlog larger than BatchSize*MaxBatches resumes next run.
	RetentionOutbox          time.Duration `env:"RETENTION_OUTBOX"           envDefault:"168h"`
	RetentionProcessedEvents time.Duration `env:"RETENTION_PROCESSED_EVENTS" envDefault:"336h"`
	RetentionWebhookEvents   time.Duration `env:"RETENTION_WEBHOOK_EVENTS"   envDefault:"2160h"`
	RetentionIdempotency     time.Duration `env:"RETENTION_IDEMPOTENCY"      envDefault:"48h"`
	RetentionRefreshTokens   time.Duration `env:"RETENTION_REFRESH_TOKENS"   envDefault:"720h"`
	RetentionBatchSize       int           `env:"RETENTION_BATCH_SIZE"       envDefault:"1000"`
	RetentionMaxBatches      int           `env:"RETENTION_MAX_BATCHES"      envDefault:"100"`
}

func Load() (*Config, error) {
	var c Config
	if err := env.Parse(&c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if c.JWTPrivateKeyB64 == "" && c.Env == EnvLocal {
		seed := make([]byte, ed25519.SeedSize)
		if _, err := crand.Read(seed); err != nil {
			return nil, fmt.Errorf("config: generate local JWT key: %w", err)
		}
		c.JWTPrivateKeyB64 = base64.StdEncoding.EncodeToString(seed)
		slog.Warn("config: generated ephemeral JWT signing key (local env; tokens invalidated on restart)")
	}
	if c.DatabaseURL == "" && c.Env == EnvLocal {
		c.DatabaseURL = "postgres://storefront:storefront@localhost:5432/storefront?sslmode=disable"
	}
	if len(c.CORSAllowedOrigins) == 0 && c.Env == EnvLocal {
		// Nuxt's default dev server is :3000; Vite previews on :5173.
		c.CORSAllowedOrigins = []string{
			"http://localhost:3000",
			"http://localhost:5173",
		}
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return &c, nil
}

func (c *Config) IsProduction() bool { return c.Env == EnvProduction }
func (c *Config) IsStaging() bool    { return c.Env == EnvStaging }
func (c *Config) IsLocal() bool      { return c.Env == EnvLocal }

// EffectivePaymentMode resolves the per-provider mode, falling back to the
// global PAYMENT_MODE. Providers accept "mock", "sandbox", or "live".
func (c *Config) EffectivePaymentMode(provider string) string {
	switch provider {
	case "paystack":
		if c.PaystackMode != "" {
			return c.PaystackMode
		}
	case "mpesa_daraja", "daraja":
		if c.DarajaMode != "" {
			return c.DarajaMode
		}
	}
	return c.PaymentMode
}

func (c *Config) darajaCredentialsComplete() bool {
	return c.DarajaConsumerKey != "" &&
		c.DarajaConsumerSecret != "" &&
		c.DarajaShortcode != "" &&
		c.DarajaPasskey != "" &&
		c.DarajaCallbackPathToken != ""
}

func (c *Config) validateDaraja() error {
	mode := c.EffectivePaymentMode("mpesa_daraja")
	if mode == "mock" {
		return nil
	}
	var missing []string
	for name, value := range map[string]string{
		"DARAJA_CONSUMER_KEY":        c.DarajaConsumerKey,
		"DARAJA_CONSUMER_SECRET":     c.DarajaConsumerSecret,
		"DARAJA_SHORTCODE":           c.DarajaShortcode,
		"DARAJA_PASSKEY":             c.DarajaPasskey,
		"DARAJA_CALLBACK_PATH_TOKEN": c.DarajaCallbackPathToken,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("daraja %s mode requires %s", mode, strings.Join(missing, ", "))
	}
	if len(c.DarajaCallbackPathToken) < 32 {
		return fmt.Errorf("DARAJA_CALLBACK_PATH_TOKEN must be at least 32 bytes in %s mode", mode)
	}
	if _, err := c.ParseDarajaAllowedIPs(); err != nil {
		return err
	}
	if mode == "live" && len(c.DarajaAllowedIPs) == 0 {
		return fmt.Errorf("DARAJA_ALLOWED_IPS required in live mode")
	}
	return nil
}

func (c *Config) validateETIMS() error {
	switch c.ETIMSMode {
	case "mock", "sandbox", "live":
	default:
		return fmt.Errorf("ETIMS_MODE must be mock|sandbox|live, got %q", c.ETIMSMode)
	}
	if c.IsProduction() && c.ETIMSMode == "mock" {
		return fmt.Errorf("ETIMS_MODE=mock is forbidden when ENV=production")
	}
	if c.ETIMSMode != "mock" {
		var missing []string
		for name, value := range map[string]string{
			"ETIMS_BASE_URL":      c.ETIMSBaseURL,
			"ETIMS_TIN":           c.ETIMSTIN,
			"ETIMS_BRANCH_ID":     c.ETIMSBranchID,
			"ETIMS_DEVICE_SERIAL": c.ETIMSDeviceSerial,
			"ETIMS_COMM_KEY":      c.ETIMSCommKey,
		} {
			if value == "" {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("eTIMS %s mode requires %s", c.ETIMSMode, strings.Join(missing, ", "))
		}
	}
	if c.ETIMSMode == "live" && !c.ETIMSLiveSignoff {
		return fmt.Errorf("ETIMS_MODE=live requires ETIMS_LIVE_SIGNOFF=true after Finance/Tax sign-off")
	}
	if c.ETIMSTimeout <= 0 || c.ETIMSRetryBase <= 0 || c.ETIMSRetryMax <= 0 ||
		c.ETIMSPauseAfter <= 0 || c.ETIMSRetryInterval <= 0 || c.ETIMSCreditWait <= 0 {
		return fmt.Errorf("eTIMS timeouts, retry backoff, pause window, credit wait, and interval must be positive")
	}
	if c.ETIMSDeliveryTaxClass == "" || c.ETIMSDeliveryTaxRateBp < 0 {
		return fmt.Errorf("ETIMS_DELIVERY_TAX_CLASS is required and ETIMS_DELIVERY_TAX_RATE_BP must be non-negative")
	}
	if c.ETIMSRetryMax < c.ETIMSRetryBase {
		return fmt.Errorf("ETIMS_RETRY_MAX must be >= ETIMS_RETRY_BASE")
	}
	if c.ETIMSMaxAttempts <= 0 || c.ETIMSBatch <= 0 {
		return fmt.Errorf("ETIMS_MAX_ATTEMPTS and ETIMS_BATCH must be positive")
	}
	if c.ETIMSTaxCodeStandard == "" || c.ETIMSTaxCodeZero == "" || c.ETIMSTaxCodeExempt == "" {
		return fmt.Errorf("ETIMS_TAX_CODE_STANDARD, ETIMS_TAX_CODE_ZERO, and ETIMS_TAX_CODE_EXEMPT are required")
	}
	return nil
}

func (c *Config) validateAnalytics() error {
	for name, mode := range map[string]string{
		"ANALYTICS_MODE": c.AnalyticsMode,
		"DATASYNC_MODE":  c.DataSyncMode,
	} {
		switch mode {
		case "mock", "sandbox", "live":
		default:
			return fmt.Errorf("%s must be mock|sandbox|live, got %q", name, mode)
		}
		if c.IsProduction() && mode == "mock" {
			return fmt.Errorf("%s=mock is forbidden when ENV=production", name)
		}
	}
	if c.AnalyticsMode != "mock" && c.BigQueryProject == "" {
		return fmt.Errorf("ANALYTICS_MODE=%s requires BIGQUERY_PROJECT", c.AnalyticsMode)
	}
	if c.DataSyncMode != "mock" {
		if c.BigQueryProject == "" {
			return fmt.Errorf("DATASYNC_MODE=%s requires BIGQUERY_PROJECT", c.DataSyncMode)
		}
		if c.BigQueryRawDataset == "" {
			return fmt.Errorf("DATASYNC_MODE=%s requires BIGQUERY_RAW_DATASET", c.DataSyncMode)
		}
	}
	if c.AnalyticsTimeout <= 0 || c.AnalyticsCacheTTL <= 0 || c.AnalyticsCircuitCooldown <= 0 {
		return fmt.Errorf("ANALYTICS_TIMEOUT, ANALYTICS_CACHE_TTL, and ANALYTICS_CIRCUIT_COOLDOWN must be positive")
	}
	if c.AnalyticsCircuitFailures <= 0 {
		return fmt.Errorf("ANALYTICS_CIRCUIT_FAILURES must be positive")
	}
	if c.BigQueryMaxBytesBilled <= 0 {
		return fmt.Errorf("BIGQUERY_MAX_BYTES_BILLED must be positive")
	}
	if c.AnalyticsCurrency == "" {
		return fmt.Errorf("ANALYTICS_CURRENCY is required")
	}
	if c.DataSyncBatchSize <= 0 || c.DataSyncMaxAttempts <= 0 {
		return fmt.Errorf("DATASYNC_BATCH_SIZE and DATASYNC_MAX_ATTEMPTS must be positive")
	}
	if c.DataSyncFlushInterval <= 0 || c.DataSyncRetention <= 0 {
		return fmt.Errorf("DATASYNC_FLUSH_INTERVAL and DATASYNC_RETENTION must be positive")
	}
	if len(c.DataSyncStreamNames()) == 0 {
		return fmt.Errorf("DATASYNC_STREAMS must name at least one stream")
	}
	if c.RetentionOutbox <= 0 || c.RetentionProcessedEvents <= 0 ||
		c.RetentionWebhookEvents <= 0 || c.RetentionIdempotency <= 0 ||
		c.RetentionRefreshTokens <= 0 {
		return fmt.Errorf("RETENTION_* windows must be positive")
	}
	if c.RetentionBatchSize <= 0 || c.RetentionMaxBatches <= 0 {
		return fmt.Errorf("RETENTION_BATCH_SIZE and RETENTION_MAX_BATCHES must be positive")
	}
	return nil
}

// DataSyncStreamNames parses DATASYNC_STREAMS into the Redis stream suffixes
// it consumes. Duplicates and blanks are ignored.
func (c *Config) DataSyncStreamNames() []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range strings.Split(c.DataSyncStreams, ",") {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// ReadyDetails is the non-sensitive mode projection exposed by /readyz. It
// only reads configuration, so readiness never calls KRA or BigQuery.
func (c *Config) ReadyDetails() map[string]any {
	return map[string]any{
		"payments": map[string]string{
			"paystack":     c.EffectivePaymentMode("paystack"),
			"mpesa_daraja": c.EffectivePaymentMode("mpesa_daraja"),
		},
		"etims_mode":     c.ETIMSMode,
		"analytics_mode": c.AnalyticsMode,
		"datasync_mode":  c.DataSyncMode,
	}
}

func (c *Config) validateAutoPayments() error {
	paystackEnabled := c.EffectivePaymentMode("paystack") == "mock" || c.PaystackSecretKey != ""
	darajaEnabled := c.EffectivePaymentMode("mpesa_daraja") == "mock" || c.darajaCredentialsComplete()
	if !paystackEnabled && !darajaEnabled {
		return fmt.Errorf("PAYMENT_PROVIDER=auto requires PAYSTACK_SECRET_KEY or complete Daraja credentials")
	}
	if paystackEnabled {
		mode := c.EffectivePaymentMode("paystack")
		if mode != "mock" && c.PaystackSecretKey == "" {
			return fmt.Errorf("PAYSTACK_SECRET_KEY required in %s mode", mode)
		}
	}
	if darajaEnabled && c.EffectivePaymentMode("mpesa_daraja") != "mock" {
		if err := c.validateDaraja(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) ParseDarajaAllowedIPs() ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(c.DarajaAllowedIPs))
	for _, s := range c.DarajaAllowedIPs {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, fmt.Errorf("DARAJA_ALLOWED_IPS %q: %w", s, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// CookieSecure is true in staging and production only. Secure cookies
// require HTTPS, which isn't available in local dev.
func (c *Config) CookieSecure() bool {
	return c.Env == EnvStaging || c.Env == EnvProduction
}

func (c *Config) validate() error {
	switch c.Env {
	case EnvLocal, EnvStaging, EnvProduction:
	default:
		return fmt.Errorf("ENV must be one of local|staging|production, got %q", c.Env)
	}
	if c.HTTPAddr == "" || c.InternalAddr == "" {
		return fmt.Errorf("HTTP_ADDR and INTERNAL_ADDR must both be set")
	}
	if c.HTTPAddr == c.InternalAddr {
		return fmt.Errorf("HTTP_ADDR and INTERNAL_ADDR must differ")
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("SHUTDOWN_TIMEOUT must be positive, got %s", c.ShutdownTimeout)
	}
	if c.ShutdownPropagation < 0 {
		return fmt.Errorf("SHUTDOWN_PROPAGATION must be non-negative, got %s", c.ShutdownPropagation)
	}
	if c.RedisCacheURL == "" || c.RedisStreamsURL == "" {
		return fmt.Errorf("REDIS_CACHE_URL and REDIS_STREAMS_URL required")
	}
	if c.DBMaxConns <= 0 || c.DBMinConns < 0 || c.DBMinConns > c.DBMaxConns {
		return fmt.Errorf("DB_MAX_CONNS must be positive and DB_MIN_CONNS between 0 and DB_MAX_CONNS")
	}
	if _, err := c.ParseJWTSigningKey(); err != nil {
		return err
	}
	if c.JWTSigningKID == "" {
		return fmt.Errorf("JWT_SIGNING_KID required")
	}
	if _, err := c.ParseJWTPreviousKeys(); err != nil {
		return err
	}
	if c.JWTIssuer == "" || c.JWTAudience == "" {
		return fmt.Errorf("JWT_ISSUER and JWT_AUDIENCE required")
	}
	if c.JWTAccessTTL <= 0 || c.JWTRefreshTTL <= 0 {
		return fmt.Errorf("JWT TTLs must be positive")
	}
	if c.JWTAccessTTL >= c.JWTRefreshTTL {
		return fmt.Errorf("JWT_ACCESS_TTL must be < JWT_REFRESH_TTL")
	}
	if c.RateLimitAuthCapacity <= 0 || c.RateLimitGlobalCapacity <= 0 {
		return fmt.Errorf("RATE_LIMIT capacities must be positive")
	}
	if c.RateLimitAuthWindow <= 0 || c.RateLimitGlobalWindow <= 0 {
		return fmt.Errorf("RATE_LIMIT windows must be positive")
	}
	steps, err := c.ParseLockoutSchedule()
	if err != nil {
		return err
	}
	if maxWait := steps[len(steps)-1].Wait; c.LockoutRecordTTL < maxWait {
		return fmt.Errorf("LOCKOUT_RECORD_TTL %s < max wait %s", c.LockoutRecordTTL, maxWait)
	}
	if _, err := c.ParseCORSOrigins(); err != nil {
		return err
	}
	if _, err := c.ParseTrustedProxies(); err != nil {
		return err
	}
	switch c.PaymentProvider {
	case "auto", "mock", "paystack", "mpesa_daraja", "daraja":
	default:
		return fmt.Errorf("PAYMENT_PROVIDER must be auto|mock|paystack|mpesa_daraja, got %q", c.PaymentProvider)
	}
	for name, mode := range map[string]string{
		"PAYMENT_MODE":  c.PaymentMode,
		"PAYSTACK_MODE": c.PaystackMode,
		"DARAJA_MODE":   c.DarajaMode,
	} {
		if mode == "" {
			continue
		}
		switch mode {
		case "mock", "sandbox", "live":
		default:
			return fmt.Errorf("%s must be mock|sandbox|live, got %q", name, mode)
		}
	}
	if c.PaymentMode == "live" && c.PaymentProvider == "mock" {
		return fmt.Errorf("PAYMENT_MODE=live cannot use the mock provider")
	}
	if c.PaymentProvider == "paystack" {
		if c.EffectivePaymentMode("paystack") == "live" && c.PaystackSecretKey == "" {
			return fmt.Errorf("PAYSTACK_SECRET_KEY required in live mode")
		}
		if c.EffectivePaymentMode("paystack") == "sandbox" && c.PaystackSecretKey == "" {
			return fmt.Errorf("PAYSTACK_SECRET_KEY required in sandbox mode")
		}
	}
	if c.PaymentProvider == "mpesa_daraja" || c.PaymentProvider == "daraja" {
		if err := c.validateDaraja(); err != nil {
			return err
		}
	}
	if c.PaymentProvider == "auto" {
		if err := c.validateAutoPayments(); err != nil {
			return err
		}
	}
	if c.ReconcileAfter <= 0 {
		return fmt.Errorf("RECONCILE_AFTER must be positive")
	}
	if c.ReconcileBatch <= 0 {
		return fmt.Errorf("RECONCILE_BATCH must be positive")
	}
	if c.ReconcileInterval <= 0 {
		return fmt.Errorf("RECONCILE_INTERVAL must be positive")
	}
	if c.RefundMaxAge < 0 {
		return fmt.Errorf("REFUND_MAX_AGE must be non-negative")
	}
	if err := c.validateETIMS(); err != nil {
		return err
	}
	if err := c.validateAnalytics(); err != nil {
		return err
	}
	if c.IsStaging() || c.IsProduction() {
		if c.DatabaseURL == "" {
			return fmt.Errorf("DATABASE_URL required in %s", c.Env)
		}
		if len(c.CORSAllowedOrigins) == 0 {
			return fmt.Errorf("CORS_ALLOWED_ORIGINS required in %s", c.Env)
		}
		if len(c.TrustedProxyCIDRs) == 0 {
			return fmt.Errorf("TRUSTED_PROXY_CIDRS required in %s", c.Env)
		}
	}
	return nil
}

func (c *Config) ParseJWTSigningKey() (ed25519.PrivateKey, error) {
	if c.JWTPrivateKeyB64 == "" {
		return nil, fmt.Errorf("JWT_PRIVATE_KEY_B64 required (run 'make genkey' for local dev)")
	}
	seed, err := base64.StdEncoding.DecodeString(c.JWTPrivateKeyB64)
	if err != nil {
		return nil, fmt.Errorf("JWT_PRIVATE_KEY_B64 invalid base64: %w", err)
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("JWT_PRIVATE_KEY_B64 must decode to %d bytes, got %d",
			ed25519.SeedSize, len(seed))
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (c *Config) ParseJWTPreviousKeys() ([]PreviousKey, error) {
	if c.JWTPPreviousKeys == "" {
		return nil, nil
	}
	parts := strings.Split(c.JWTPPreviousKeys, ",")
	out := make([]PreviousKey, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		kv := strings.SplitN(p, ":", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("JWT_PREVIOUS_KEYS step %q invalid (want kid:base64pub)", p)
		}
		kid := strings.TrimSpace(kv[0])
		if kid == "" {
			return nil, fmt.Errorf("JWT_PREVIOUS_KEYS step %q: empty kid", p)
		}
		pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(kv[1]))
		if err != nil {
			return nil, fmt.Errorf("JWT_PREVIOUS_KEYS step %q: invalid base64", p)
		}
		if len(pub) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("JWT_PREVIOUS_KEYS step %q: pub must be %d bytes",
				p, ed25519.PublicKeySize)
		}
		out = append(out, PreviousKey{KID: kid, Public: ed25519.PublicKey(pub)})
	}
	return out, nil
}

func (c *Config) ParseTrustedProxies() ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(c.TrustedProxyCIDRs))
	for _, s := range c.TrustedProxyCIDRs {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXY_CIDRS %q: %w", s, err)
		}
		out = append(out, p)
	}
	return out, nil
}

func (c *Config) ParseCORSOrigins() ([]string, error) {
	out := make([]string, 0, len(c.CORSAllowedOrigins))
	for _, s := range c.CORSAllowedOrigins {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if s == "*" {
			return nil, fmt.Errorf("CORS wildcard origin not allowed")
		}
		u, err := url.Parse(s)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("CORS origin %q invalid", s)
		}
		out = append(out, s)
	}
	return out, nil
}

func (c *Config) ParseLockoutSchedule() ([]LockoutStep, error) {
	if c.LockoutSchedule == "" {
		return nil, fmt.Errorf("LOCKOUT_SCHEDULE required")
	}
	parts := strings.Split(c.LockoutSchedule, ",")
	out := make([]LockoutStep, 0, len(parts))
	prev := 0
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		kv := strings.SplitN(p, ":", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("LOCKOUT_SCHEDULE step %q invalid (want N:duration)", p)
		}
		n, err := strconv.Atoi(strings.TrimSpace(kv[0]))
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("LOCKOUT_SCHEDULE step %q: invalid minFailures", p)
		}
		if n <= prev {
			return nil, fmt.Errorf("LOCKOUT_SCHEDULE step %q: minFailures must strictly increase", p)
		}
		prev = n
		wait, err := time.ParseDuration(strings.TrimSpace(kv[1]))
		if err != nil || wait <= 0 {
			return nil, fmt.Errorf("LOCKOUT_SCHEDULE step %q: invalid wait", p)
		}
		out = append(out, LockoutStep{MinFailures: n, Wait: wait})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("LOCKOUT_SCHEDULE produced no steps")
	}
	return out, nil
}
