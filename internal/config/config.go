// Package config parses the service configuration from the environment and
// enforces production safety checks.
package config

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Environment is the deployment environment the service is running in.
type Environment string

const (
	Development Environment = "development"
	Test        Environment = "test"
	Production  Environment = "production"
)

const (
	// DefaultJWTSecret is deliberately unusable in production. It only exists
	// so a developer can boot the service without preparing a .env file.
	DefaultJWTSecret = "dev-only-jwt-secret-do-not-use-in-production"
	// DefaultEncryptionKey is the base64 encoding of a 32-byte development key.
	DefaultEncryptionKey = "ZGV2LW9ubHktZW5jcnlwdGlvbi1rZXktMzItYnl0ZSE="
)

var weakSecretValues = []string{
	"secret",
	"password",
	"changeme",
	"change-me",
	"jwt-secret",
	"development",
	"test",
	"dev",
	"admin",
}

var weakSecretFragments = []string{
	"change-me",
	"changeme",
	"do-not-use-in-production",
	"dev-only",
	"insecure",
}

// Config is the fully parsed and validated service configuration.
type Config struct {
	Environment Environment

	HTTPAddr string

	DatabaseURL      string
	DatabaseMaxConns int32
	MigrateOnStart   bool

	JWTSecret     string
	EncryptionKey string

	LogLevel string

	VerificationProvider      string
	PaymentProvider           string
	EmailProvider             string
	ResendAPIKey              string
	EmailFrom                 string
	AllowFakeProviders        bool
	VerificationWebhookSecret string
	PaymentWebhookSecret      string
	KYCMatchThreshold         int32

	// DojahAppID and DojahAppKey configure the Dojah verification adapter;
	// PaystackSecretKey configures the Paystack payment adapter. The base
	// URLs default to the provider endpoints and exist so a deployment can
	// be pointed at a recorded or mocked one.
	DojahAppID        string
	DojahAppKey       string
	DojahBaseURL      string
	PaystackSecretKey string
	PaystackBaseURL   string

	// AdminEmail and AdminPassword seed the single admin account at startup.
	// There is no admin self-signup endpoint (spec §14).
	AdminEmail    string
	AdminPassword string

	// InternalCredential authenticates the external-cron wake-up
	// endpoint POST /internal/tick (spec §15). The route is not mounted
	// when it is unset.
	InternalCredential string

	ShutdownTimeout  time.Duration
	ReadinessTimeout time.Duration
}

// Load reads configuration through getenv and validates it. Passing a getenv
// function keeps the parser pure and easy to test.
func Load(getenv func(string) string) (Config, error) {
	if getenv == nil {
		return Config{}, fmt.Errorf("config: getenv must not be nil")
	}

	cfg := Config{
		Environment:          Development,
		HTTPAddr:             ":8080",
		DatabaseURL:          strings.TrimSpace(getenv("DATABASE_URL")),
		DatabaseMaxConns:     10,
		MigrateOnStart:       true,
		JWTSecret:            DefaultJWTSecret,
		EncryptionKey:        DefaultEncryptionKey,
		LogLevel:             "info",
		VerificationProvider: "fake",
		PaymentProvider:      "fake",
		EmailProvider:        "fake",
		AllowFakeProviders:   false,
		ShutdownTimeout:      10 * time.Second,
		ReadinessTimeout:     2 * time.Second,
	}

	cfg.Environment = Environment(stringFromEnv(getenv, "APP_ENV", string(cfg.Environment)))
	cfg.HTTPAddr = stringFromEnv(getenv, "HTTP_ADDR", cfg.HTTPAddr)
	cfg.JWTSecret = stringFromEnv(getenv, "JWT_SECRET", cfg.JWTSecret)
	cfg.EncryptionKey = stringFromEnv(getenv, "ENCRYPTION_KEY", cfg.EncryptionKey)
	cfg.LogLevel = strings.ToLower(stringFromEnv(getenv, "LOG_LEVEL", cfg.LogLevel))
	cfg.VerificationProvider = strings.ToLower(stringFromEnv(getenv, "VERIFICATION_PROVIDER", cfg.VerificationProvider))
	cfg.PaymentProvider = strings.ToLower(stringFromEnv(getenv, "PAYMENT_PROVIDER", cfg.PaymentProvider))
	cfg.EmailProvider = strings.ToLower(stringFromEnv(getenv, "EMAIL_PROVIDER", cfg.EmailProvider))
	cfg.ResendAPIKey = strings.TrimSpace(getenv("RESEND_API_KEY"))
	cfg.DojahAppID = strings.TrimSpace(getenv("DOJAH_APP_ID"))
	cfg.DojahAppKey = strings.TrimSpace(getenv("DOJAH_APP_KEY"))
	cfg.DojahBaseURL = strings.TrimSpace(getenv("DOJAH_BASE_URL"))
	cfg.PaystackSecretKey = strings.TrimSpace(getenv("PAYSTACK_SECRET_KEY"))
	cfg.PaystackBaseURL = strings.TrimSpace(getenv("PAYSTACK_BASE_URL"))
	cfg.EmailFrom = strings.TrimSpace(getenv("EMAIL_FROM"))

	var err error
	if cfg.DatabaseMaxConns, err = int32FromEnv(getenv, "DB_MAX_CONNS", cfg.DatabaseMaxConns); err != nil {
		return Config{}, err
	}
	if cfg.MigrateOnStart, err = boolFromEnv(getenv, "DB_MIGRATE_ON_START", cfg.MigrateOnStart); err != nil {
		return Config{}, err
	}
	if cfg.AllowFakeProviders, err = boolFromEnv(getenv, "ALLOW_FAKE_PROVIDERS", false); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = durationFromEnv(getenv, "SHUTDOWN_TIMEOUT", cfg.ShutdownTimeout); err != nil {
		return Config{}, err
	}
	if cfg.ReadinessTimeout, err = durationFromEnv(getenv, "READINESS_TIMEOUT", cfg.ReadinessTimeout); err != nil {
		return Config{}, err
	}
	if cfg.KYCMatchThreshold, err = int32FromEnv(getenv, "KYC_MATCH_THRESHOLD", 90); err != nil {
		return Config{}, err
	}
	cfg.VerificationWebhookSecret = strings.TrimSpace(getenv("VERIFICATION_WEBHOOK_SECRET"))
	cfg.PaymentWebhookSecret = strings.TrimSpace(getenv("PAYMENT_WEBHOOK_SECRET"))
	cfg.AdminEmail = strings.TrimSpace(getenv("ADMIN_EMAIL"))
	cfg.AdminPassword = getenv("ADMIN_PASSWORD")
	cfg.InternalCredential = strings.TrimSpace(getenv("INTERNAL_CREDENTIAL"))

	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// FromEnvironment loads configuration from the process environment.
func FromEnvironment() (Config, error) {
	return Load(os.Getenv)
}

func (c Config) validate() error {
	switch c.Environment {
	case Development, Test, Production:
	default:
		return fmt.Errorf("config: APP_ENV must be one of development, test, production; got %q", c.Environment)
	}

	if c.HTTPAddr == "" {
		return fmt.Errorf("config: HTTP_ADDR must not be empty")
	}
	if err := validateDatabaseURL(c.DatabaseURL); err != nil {
		return err
	}
	if c.DatabaseMaxConns < 1 {
		return fmt.Errorf("config: DB_MAX_CONNS must be greater than zero")
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("config: SHUTDOWN_TIMEOUT must be greater than zero")
	}
	if c.ReadinessTimeout <= 0 {
		return fmt.Errorf("config: READINESS_TIMEOUT must be greater than zero")
	}
	if c.KYCMatchThreshold < 1 || c.KYCMatchThreshold > 100 {
		return fmt.Errorf("config: KYC_MATCH_THRESHOLD must be between 1 and 100; got %d", c.KYCMatchThreshold)
	}
	if c.PaymentProvider == "paystack" {
		if c.PaymentWebhookSecret == "" {
			return fmt.Errorf("config: PAYMENT_WEBHOOK_SECRET is required for the paystack payment provider")
		}
		if c.PaystackSecretKey == "" {
			return fmt.Errorf("config: PAYSTACK_SECRET_KEY is required for the paystack payment provider")
		}
	}
	if c.VerificationProvider == "dojah" {
		if c.VerificationWebhookSecret == "" {
			return fmt.Errorf("config: VERIFICATION_WEBHOOK_SECRET is required for the dojah verification provider")
		}
		if c.DojahAppID == "" {
			return fmt.Errorf("config: DOJAH_APP_ID is required for the dojah verification provider")
		}
		if c.DojahAppKey == "" {
			return fmt.Errorf("config: DOJAH_APP_KEY is required for the dojah verification provider")
		}
	}
	if (c.AdminEmail == "") != (c.AdminPassword == "") {
		return fmt.Errorf("config: ADMIN_EMAIL and ADMIN_PASSWORD must be set together")
	}
	if c.InternalCredential != "" && len(c.InternalCredential) < 16 {
		return fmt.Errorf("config: INTERNAL_CREDENTIAL must be at least 16 characters")
	}

	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("config: LOG_LEVEL must be one of debug, info, warn, error; got %q", c.LogLevel)
	}

	switch c.VerificationProvider {
	case "fake", "dojah":
	default:
		return fmt.Errorf("config: VERIFICATION_PROVIDER must be one of fake, dojah; got %q", c.VerificationProvider)
	}
	switch c.PaymentProvider {
	case "fake", "paystack":
	default:
		return fmt.Errorf("config: PAYMENT_PROVIDER must be one of fake, paystack; got %q", c.PaymentProvider)
	}
	switch c.EmailProvider {
	case "fake", "resend":
	default:
		return fmt.Errorf("config: EMAIL_PROVIDER must be one of fake, resend; got %q", c.EmailProvider)
	}
	if c.EmailProvider == "resend" {
		if c.ResendAPIKey == "" {
			return fmt.Errorf("config: EMAIL_PROVIDER=resend needs RESEND_API_KEY")
		}
		if c.EmailFrom == "" {
			return fmt.Errorf("config: EMAIL_PROVIDER=resend needs EMAIL_FROM")
		}
	}

	key, err := decodeEncryptionKey(c.EncryptionKey)
	if err != nil {
		return err
	}

	if c.Environment != Production {
		return nil
	}

	if len(c.JWTSecret) < 32 {
		return fmt.Errorf("config: JWT_SECRET must be at least 32 characters in production")
	}
	if containsWeakSecret(c.JWTSecret) {
		return fmt.Errorf("config: JWT_SECRET is a development or well-known secret; use a strong random value in production")
	}
	if containsWeakSecret(string(key)) {
		return fmt.Errorf("config: ENCRYPTION_KEY is a development key; use a strong random 32-byte value in production")
	}
	if c.InternalCredential == "" {
		return fmt.Errorf("config: INTERNAL_CREDENTIAL is required in production; POST /internal/tick authenticates with it")
	}
	if containsWeakSecret(c.InternalCredential) {
		return fmt.Errorf("config: INTERNAL_CREDENTIAL is a development or well-known secret; use a strong random value in production")
	}
	if !c.AllowFakeProviders && (c.VerificationProvider == "fake" || c.PaymentProvider == "fake") {
		return fmt.Errorf("config: fake providers are not allowed in production unless ALLOW_FAKE_PROVIDERS=true")
	}
	if strings.Contains(c.DatabaseURL, "sslmode=disable") {
		return fmt.Errorf("config: DATABASE_URL must not disable TLS in production")
	}

	return nil
}

func validateDatabaseURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("config: DATABASE_URL is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		// Do not wrap the parse error: net/url includes the raw URL, which may
		// contain a password, in its message.
		return fmt.Errorf("config: DATABASE_URL is invalid")
	}
	if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
		return fmt.Errorf("config: DATABASE_URL must use the postgres or postgresql scheme")
	}
	if parsed.Host == "" {
		return fmt.Errorf("config: DATABASE_URL must include a host")
	}
	if strings.TrimPrefix(parsed.Path, "/") == "" {
		return fmt.Errorf("config: DATABASE_URL must include a database name")
	}
	return nil
}

func containsWeakSecret(value string) bool {
	lower := strings.ToLower(value)
	if lower == DefaultJWTSecret || value == DefaultEncryptionKey {
		return true
	}
	for _, weak := range weakSecretValues {
		if lower == weak {
			return true
		}
	}
	for _, fragment := range weakSecretFragments {
		if strings.Contains(lower, fragment) {
			return true
		}
	}
	return false
}

func stringFromEnv(getenv func(string) string, key string, fallback string) string {
	value := strings.TrimSpace(getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func int32FromEnv(getenv func(string) string, key string, fallback int32) (int32, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("config: %s must be an integer: %w", key, err)
	}
	return int32(parsed), nil
}

func boolFromEnv(getenv func(string) string, key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("config: %s must be a boolean: %w", key, err)
	}
	return parsed, nil
}

func durationFromEnv(getenv func(string) string, key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("config: %s must be a duration such as 10s: %w", key, err)
	}
	return parsed, nil
}

func decodeEncryptionKey(encoded string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("config: ENCRYPTION_KEY must be valid base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("config: ENCRYPTION_KEY must decode to exactly 32 bytes, got %d", len(key))
	}
	return key, nil
}

// EncryptionKeyBytes returns the decoded AES-256 key. Load validates it, so the
// result is safe to use directly.
func (c Config) EncryptionKeyBytes() []byte {
	key, err := decodeEncryptionKey(c.EncryptionKey)
	if err != nil {
		return nil
	}
	return key
}

// Redacted returns a loggable representation with secrets removed.
func (c Config) Redacted() string {
	safe := map[string]any{
		"environment":           c.Environment,
		"http_addr":             c.HTTPAddr,
		"database_url":          redactDatabaseURL(c.DatabaseURL),
		"database_max_conns":    c.DatabaseMaxConns,
		"migrate_on_start":      c.MigrateOnStart,
		"jwt_secret":            "<redacted>",
		"encryption_key":        "<redacted>",
		"log_level":             c.LogLevel,
		"verification_provider": c.VerificationProvider,
		"payment_provider":      c.PaymentProvider,
		"email_provider":        c.EmailProvider,
		"allow_fake_providers":  c.AllowFakeProviders,
		"dojah_app_id":          c.DojahAppID,
		"dojah_app_key":         "<redacted>",
		"paystack_secret_key":   "<redacted>",
		"admin_email":           c.AdminEmail,
		"admin_password":        "<redacted>",
		"internal_credential":   "<redacted>",
		"shutdown_timeout":      c.ShutdownTimeout.String(),
		"readiness_timeout":     c.ReadinessTimeout.String(),
	}
	encoded, err := json.Marshal(safe)
	if err != nil {
		return `{"error":"config could not be rendered"}`
	}
	return string(encoded)
}

func redactDatabaseURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "<invalid>"
	}
	if parsed.User != nil {
		parsed.User = url.UserPassword("<redacted>", "<redacted>")
	}
	query := parsed.Query()
	for key := range query {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
			query.Set(key, "<redacted>")
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}
