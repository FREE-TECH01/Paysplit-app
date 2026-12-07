package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/config"
)

const (
	strongJWTSecret = "6b7f0d1c-2a4e-4f8b-9c3d-5e6f7a8b9c0d-strong-secret"
	strongKeyBase64 = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // 32 bytes
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func validProductionEnv() map[string]string {
	return map[string]string{
		"APP_ENV":              "production",
		"DATABASE_URL":         "postgres://user:pass@db.example.com:5432/paysplit?sslmode=require",
		"JWT_SECRET":           strongJWTSecret,
		"ENCRYPTION_KEY":       strongKeyBase64,
		"ALLOW_FAKE_PROVIDERS": "true",
		"INTERNAL_CREDENTIAL":  "internal-credential-0123456789",
	}
}

func TestLoadUsesDevelopmentDefaults(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"DATABASE_URL": "postgres://localhost/paysplit?sslmode=disable",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Environment != config.Development {
		t.Errorf("Environment = %q, want %q", cfg.Environment, config.Development)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want %q", cfg.HTTPAddr, ":8080")
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, "info")
	}
	if cfg.VerificationProvider != "fake" {
		t.Errorf("VerificationProvider = %q, want fake", cfg.VerificationProvider)
	}
	if cfg.PaymentProvider != "fake" {
		t.Errorf("PaymentProvider = %q, want fake", cfg.PaymentProvider)
	}
	if !cfg.MigrateOnStart {
		t.Error("MigrateOnStart = false, want true")
	}
	if cfg.DatabaseMaxConns != 10 {
		t.Errorf("DatabaseMaxConns = %d, want 10", cfg.DatabaseMaxConns)
	}
	if cfg.ShutdownTimeout != 10*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 10s", cfg.ShutdownTimeout)
	}
}

func TestLoadRequiresDatabaseURL(t *testing.T) {
	_, err := config.Load(env(map[string]string{}))
	if err == nil {
		t.Fatal("Load() error = nil, want an error")
	}
	if !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("Load() error = %q, want it to mention DATABASE_URL", err)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		values  map[string]string
		wantSub string
	}{
		{
			name:    "unknown environment",
			values:  map[string]string{"APP_ENV": "staging", "DATABASE_URL": "postgres://localhost/paysplit"},
			wantSub: "APP_ENV",
		},
		{
			name:    "invalid database url",
			values:  map[string]string{"DATABASE_URL": "not-a-url"},
			wantSub: "DATABASE_URL",
		},
		{
			name:    "invalid log level",
			values:  map[string]string{"DATABASE_URL": "postgres://localhost/paysplit", "LOG_LEVEL": "loud"},
			wantSub: "LOG_LEVEL",
		},
		{
			name:    "invalid database connection count",
			values:  map[string]string{"DATABASE_URL": "postgres://localhost/paysplit", "DB_MAX_CONNS": "many"},
			wantSub: "DB_MAX_CONNS",
		},
		{
			name:    "invalid boolean",
			values:  map[string]string{"DATABASE_URL": "postgres://localhost/paysplit", "DB_MIGRATE_ON_START": "sometimes"},
			wantSub: "DB_MIGRATE_ON_START",
		},
		{
			name:    "invalid duration",
			values:  map[string]string{"DATABASE_URL": "postgres://localhost/paysplit", "SHUTDOWN_TIMEOUT": "soon"},
			wantSub: "SHUTDOWN_TIMEOUT",
		},
		{
			name:    "unknown provider",
			values:  map[string]string{"DATABASE_URL": "postgres://localhost/paysplit", "PAYMENT_PROVIDER": "stripe"},
			wantSub: "PAYMENT_PROVIDER",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := config.Load(env(tt.values))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantSub) {
				t.Errorf("Load() error = %q, want it to mention %s", err, tt.wantSub)
			}
		})
	}
}

func TestProductionRefusesDevelopmentSecrets(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(map[string]string)
		wantSub string
	}{
		{
			name: "default JWT secret",
			mutate: func(m map[string]string) {
				delete(m, "JWT_SECRET")
			},
			wantSub: "JWT_SECRET",
		},
		{
			name: "short JWT secret",
			mutate: func(m map[string]string) {
				m["JWT_SECRET"] = "short"
			},
			wantSub: "JWT_SECRET",
		},
		{
			name: "well-known JWT secret",
			mutate: func(m map[string]string) {
				m["JWT_SECRET"] = "change-me-change-me-change-me-change-me"
			},
			wantSub: "JWT_SECRET",
		},
		{
			name: "default encryption key",
			mutate: func(m map[string]string) {
				delete(m, "ENCRYPTION_KEY")
			},
			wantSub: "ENCRYPTION_KEY",
		},
		{
			name: "encryption key is not 32 bytes",
			mutate: func(m map[string]string) {
				m["ENCRYPTION_KEY"] = "c2hvcnQ="
			},
			wantSub: "ENCRYPTION_KEY",
		},
		{
			name: "encryption key is not base64",
			mutate: func(m map[string]string) {
				m["ENCRYPTION_KEY"] = "not base64!"
			},
			wantSub: "ENCRYPTION_KEY",
		},
		{
			name: "fake providers are not allowed by default",
			mutate: func(m map[string]string) {
				delete(m, "ALLOW_FAKE_PROVIDERS")
			},
			wantSub: "ALLOW_FAKE_PROVIDERS",
		},
		{
			name: "missing internal credential",
			mutate: func(m map[string]string) {
				delete(m, "INTERNAL_CREDENTIAL")
			},
			wantSub: "INTERNAL_CREDENTIAL",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values := validProductionEnv()
			tt.mutate(values)
			_, err := config.Load(env(values))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantSub) {
				t.Errorf("Load() error = %q, want it to mention %s", err, tt.wantSub)
			}
		})
	}
}

func TestProductionAcceptsStrongConfiguration(t *testing.T) {
	cfg, err := config.Load(env(validProductionEnv()))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Environment != config.Production {
		t.Errorf("Environment = %q, want production", cfg.Environment)
	}
	if cfg.EncryptionKeyBytes() == nil {
		t.Error("EncryptionKeyBytes() = nil, want decoded key")
	}
}

func TestRedactedDoesNotExposeSecrets(t *testing.T) {
	cfg, err := config.Load(env(validProductionEnv()))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	redacted := cfg.Redacted()
	for _, secret := range []string{strongJWTSecret, strongKeyBase64, "user:pass"} {
		if strings.Contains(redacted, secret) {
			t.Errorf("Redacted() contains secret %q: %s", secret, redacted)
		}
	}
}
