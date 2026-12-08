package config_test

import (
	"strings"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/config"
)

// realProviderEnv is a production deployment wired to the real providers: no
// ALLOW_FAKE_PROVIDERS escape hatch, because a production process that fakes a
// bank or a regulator is worse than one that refuses to start.
func realProviderEnv() map[string]string {
	values := validProductionEnv()
	delete(values, "ALLOW_FAKE_PROVIDERS")
	values["VERIFICATION_PROVIDER"] = "dojah"
	values["PAYMENT_PROVIDER"] = "paystack"
	values["DOJAH_APP_ID"] = "dojah-app-id"
	values["DOJAH_APP_KEY"] = "dojah-app-key"
	values["PAYSTACK_SECRET_KEY"] = "sk_live_0123456789abcdef"
	values["VERIFICATION_WEBHOOK_SECRET"] = "dojah-webhook-secret-0123456789"
	values["PAYMENT_WEBHOOK_SECRET"] = "paystack-webhook-secret-0123456789"
	return values
}

func TestProductionBootsWithRealProviders(t *testing.T) {
	cfg, err := config.Load(env(realProviderEnv()))
	if err != nil {
		t.Fatalf("Load() error = %v, want a production config with real providers to boot", err)
	}
	if cfg.VerificationProvider != "dojah" {
		t.Errorf("VerificationProvider = %q, want dojah", cfg.VerificationProvider)
	}
	if cfg.PaymentProvider != "paystack" {
		t.Errorf("PaymentProvider = %q, want paystack", cfg.PaymentProvider)
	}
	if cfg.AllowFakeProviders {
		t.Error("AllowFakeProviders = true, want false")
	}
}

func TestProductionRefusesRealProviderNamesWithoutCredentials(t *testing.T) {
	tests := []struct {
		name string
		drop string
		want string
	}{
		{name: "no Dojah app id", drop: "DOJAH_APP_ID", want: "DOJAH_APP_ID"},
		{name: "no Dojah app key", drop: "DOJAH_APP_KEY", want: "DOJAH_APP_KEY"},
		{name: "no Paystack secret key", drop: "PAYSTACK_SECRET_KEY", want: "PAYSTACK_SECRET_KEY"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values := realProviderEnv()
			delete(values, tt.drop)
			_, err := config.Load(env(values))
			if err == nil {
				t.Fatalf("Load() error = nil, want a refusal")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to name %s", err, tt.want)
			}
		})
	}
}

func TestWebhookSecretsAreRequiredForRealProviders(t *testing.T) {
	tests := []struct {
		name string
		drop string
		want string
	}{
		{name: "no verification webhook secret", drop: "VERIFICATION_WEBHOOK_SECRET", want: "VERIFICATION_WEBHOOK_SECRET"},
		{name: "no payment webhook secret", drop: "PAYMENT_WEBHOOK_SECRET", want: "PAYMENT_WEBHOOK_SECRET"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values := realProviderEnv()
			delete(values, tt.drop)
			_, err := config.Load(env(values))
			if err == nil {
				t.Fatalf("Load() error = nil, want a refusal")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to name %s", err, tt.want)
			}
		})
	}
}

func TestRealProviderCredentialsAreNeverLogged(t *testing.T) {
	cfg, err := config.Load(env(realProviderEnv()))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	rendered := cfg.Redacted()
	for _, secret := range []string{
		"dojah-app-key",
		"sk_live_0123456789abcdef",
		"dojah-webhook-secret-0123456789",
		"paystack-webhook-secret-0123456789",
	} {
		if strings.Contains(rendered, secret) {
			t.Errorf("Redacted() leaks %q: %s", secret, rendered)
		}
	}
}
