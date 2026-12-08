package httpapi_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/providers"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// A real Dojah webhook sends no signature header, because Dojah publishes no
// signature scheme of its own and PaySplit defines one. Every such callback is
// refused, so the refusal has to reach the operator's log saying what was
// expected — otherwise a live integration looks like a broken endpoint rather
// than an unconfigured one.
func TestDojahWebhookRejectionSaysWhoseSignatureSchemeItIs(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	logs := &safeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	adapters, err := providers.New(providers.Options{
		Verification:              "dojah",
		Payment:                   "fake",
		Email:                     "fake",
		VerificationAppID:         "test-app-id",
		VerificationAppKey:        "test-app-key",
		VerificationWebhookSecret: "dojah-http-webhook-secret",
	})
	if err != nil {
		t.Fatalf("providers.New() error = %v", err)
	}

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:               logger,
		Database:             pool,
		Pool:                 pool,
		ReadinessTimeout:     time.Second,
		VerificationProvider: adapters.Verification,
		PaymentProvider:      fake.NewPayment(),
		JWTSecret:            "test-jwt-secret-that-is-long-enough",
		EncryptionKey:        make([]byte, 32),
		WebhookSecretSet:     true,
	})
	if err != nil {
		t.Fatalf("httpapi.New() error = %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	body := strings.NewReader(`{"requestid":"dojah-req-1","status":"success"}`)
	resp, err := server.Client().Post(server.URL+"/api/v1/webhooks/dojah", "application/json", body)
	if err != nil {
		t.Fatalf("post webhook: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}

	logged := logs.String()
	for _, want := range []string{providers.DojahSignatureHeader, "PaySplit", "Dojah"} {
		if !strings.Contains(logged, want) {
			t.Errorf("rejection log %q does not mention %q", logged, want)
		}
	}
	if strings.Contains(logged, "dojah-http-webhook-secret") {
		t.Errorf("rejection log leaks the webhook secret: %q", logged)
	}
}
