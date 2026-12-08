package providers_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/providers"
)

// dojahWebhookDigest is the SHA-256 HMAC openssl produced over
// testdata/dojah-webhook-approved.json keyed with "dojah-webhook-secret".
const dojahWebhookDigest = "3ec99a8a8aebca66bab06596809631f9cd28cb095cbeaa4c78be8d4acad23135"

func TestDojahAcceptsACallbackSignedWithTheConfiguredSecret(t *testing.T) {
	body, err := os.ReadFile("testdata/dojah-webhook-approved.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	verification := newDojahForWebhooks(t, "dojah-webhook-secret")

	headers := http.Header{}
	headers.Set(providers.DojahSignatureHeader, dojahWebhookDigest)
	event, err := verification.ParseWebhook(context.Background(), headers, body)
	if err != nil {
		t.Fatalf("ParseWebhook() error = %v", err)
	}
	if event.ProviderReference != "dojah-req-7" {
		t.Errorf("ProviderReference = %q, want dojah-req-7", event.ProviderReference)
	}
	if event.Status != provider.VerificationApproved {
		t.Errorf("Status = %q, want approved", event.Status)
	}
}

func TestDojahRefusesACallbackItCannotVerify(t *testing.T) {
	body, err := os.ReadFile("testdata/dojah-webhook-approved.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	tests := []struct {
		name    string
		secret  string
		headers func() http.Header
	}{
		{
			name:   "no signature header",
			secret: "dojah-webhook-secret",
			headers: func() http.Header {
				return http.Header{}
			},
		},
		{
			name:   "a signature from another secret",
			secret: "dojah-webhook-secret",
			headers: func() http.Header {
				headers := http.Header{}
				headers.Set(providers.DojahSignatureHeader, "0000000000000000000000000000000000000000000000000000000000000000")
				return headers
			},
		},
		{
			name:   "the configured secret in plaintext",
			secret: "dojah-webhook-secret",
			headers: func() http.Header {
				headers := http.Header{}
				headers.Set(providers.DojahSignatureHeader, "dojah-webhook-secret")
				return headers
			},
		},
		{
			name:   "no secret configured",
			secret: "",
			headers: func() http.Header {
				headers := http.Header{}
				headers.Set(providers.DojahSignatureHeader, dojahWebhookDigest)
				return headers
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verification := newDojahForWebhooks(t, tt.secret)
			_, err := verification.ParseWebhook(context.Background(), tt.headers(), body)
			if !errors.Is(err, provider.ErrInvalidWebhookSignature) {
				t.Errorf("ParseWebhook() error = %v, want ErrInvalidWebhookSignature", err)
			}
		})
	}
}

// A callback that arrives without the expected header is the normal outcome of
// pointing PaySplit at a real Dojah webhook, because Dojah publishes no
// signature scheme of its own. The refusal is therefore a configuration
// signal, and the error the handler logs has to say which header was expected
// and that the scheme is PaySplit's rather than Dojah's.
func TestDojahExplainsItsOwnSignatureSchemeWhenTheHeaderIsMissing(t *testing.T) {
	body, err := os.ReadFile("testdata/dojah-webhook-approved.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	verification := newDojahForWebhooks(t, "dojah-webhook-secret")

	_, err = verification.ParseWebhook(context.Background(), http.Header{}, body)
	if !errors.Is(err, provider.ErrInvalidWebhookSignature) {
		t.Fatalf("ParseWebhook() error = %v, want ErrInvalidWebhookSignature", err)
	}
	message := err.Error()
	for _, want := range []string{providers.DojahSignatureHeader, "PaySplit", "Dojah"} {
		if !strings.Contains(message, want) {
			t.Errorf("rejection %q does not mention %q", message, want)
		}
	}

	// The secret is never part of the explanation: the rejection is logged.
	if strings.Contains(message, "dojah-webhook-secret") {
		t.Errorf("rejection leaks the webhook secret: %q", message)
	}
}

func newDojahForWebhooks(t *testing.T, webhookSecret string) provider.VerificationProvider {
	t.Helper()
	set, err := providers.New(providers.Options{
		Verification:              "dojah",
		Payment:                   "fake",
		Email:                     "fake",
		VerificationAppID:         "test-app-id",
		VerificationAppKey:        "test-app-key",
		VerificationWebhookSecret: webhookSecret,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return set.Verification
}
