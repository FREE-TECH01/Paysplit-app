package httpapi_test

import (
	"io"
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

// The webhook route must verify the signature the real payment provider
// publishes, not a shared token a caller could read off one delivery (spec
// sections 12 and 17). These tests run the HTTP surface against the real
// Paystack adapter.

const (
	// paystackHTTPWebhookSecret keys the digests below.
	paystackHTTPWebhookSecret = "paystack-http-secret"

	// The digests are what openssl produced over these exact payloads keyed
	// with the secret above:
	//   openssl dgst -sha512 -hmac paystack-http-secret <payload>
	chargeSuccessPayload = `{"event":"charge.success","data":{"id":3489123,"reference":"PS-SALARY-REF-HTTP","amount":25000000,"currency":"NGN","paidAt":"2024-11-07T21:20:00.000Z","details":{"account_number":"0123456789"}}}`
	chargeSuccessDigest  = "9b288bcaf6cd6617435d8f950651f43b73925c2d20702399b25882087fca3b99f201269dcd48f5457fd135f9aef86ffa9c2c0d14daacd822210f2f464fbbd884"

	transferFailedPayload = `{"event":"transfer.failed","data":{"id":7712345,"reference":"PS-TRANSFER-REF-HTTP","amount":500000,"currency":"NGN","reason":"The specified account has no transfer capability"}}`
	transferFailedDigest  = "0df6ebd1c9d27022863acdae822bdbd903ca7e8556f648e2bdb495c29192a845433f11e338077bb120fa03abc2b7d340103ab633daa6e7cd79a856f6df9c6572"
)

// realPaymentServer mounts the webhook route with the real Paystack adapter.
func realPaymentServer(t *testing.T) *httptest.Server {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelWarn}))

	payment, err := providers.New(providers.Options{
		Verification:         "fake",
		Payment:              "paystack",
		Email:                "fake",
		PaymentSecretKey:     "sk_test_recorded",
		PaymentWebhookSecret: paystackHTTPWebhookSecret,
	})
	if err != nil {
		t.Fatalf("providers.New() error = %v", err)
	}

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:                  logger,
		Database:                pool,
		Pool:                    pool,
		ReadinessTimeout:        time.Second,
		VerificationProvider:    fake.NewVerification(),
		PaymentProvider:         payment.Payment,
		JWTSecret:               "test-jwt-secret-that-is-long-enough",
		EncryptionKey:           make([]byte, 32),
		PaymentWebhookSecretSet: true,
	})
	if err != nil {
		t.Fatalf("httpapi.New() error = %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func postWebhook(t *testing.T, server *httptest.Server, signature, body string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/webhooks/paystack", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new webhook request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set("x-paystack-signature", signature)
	}
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("post webhook: %v", err)
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatalf("read webhook response: %v", err)
	}
	return response.StatusCode
}

func TestSalaryWebhookAcceptsAProviderSignedCallback(t *testing.T) {
	server := realPaymentServer(t)

	status := postWebhook(t, server, chargeSuccessDigest, chargeSuccessPayload)
	if status/100 != 2 {
		t.Errorf("status = %d, want a 2xx acknowledgement for a signed salary callback", status)
	}
}

func TestTransferWebhookAcceptsAProviderSignedCallback(t *testing.T) {
	server := realPaymentServer(t)

	status := postWebhook(t, server, transferFailedDigest, transferFailedPayload)
	if status/100 != 2 {
		t.Errorf("status = %d, want a 2xx acknowledgement for a signed transfer callback", status)
	}
}

func TestWebhookRejectsACallbackTheProviderDidNotSign(t *testing.T) {
	server := realPaymentServer(t)

	tests := []struct {
		name      string
		signature string
		body      string
	}{
		{name: "no signature", signature: "", body: chargeSuccessPayload},
		{name: "a signature for another payload", signature: transferFailedDigest, body: chargeSuccessPayload},
		{name: "the webhook secret itself", signature: paystackHTTPWebhookSecret, body: chargeSuccessPayload},
		{name: "a body altered after signing", signature: chargeSuccessDigest,
			body: strings.Replace(chargeSuccessPayload, "25000000", "99999999", 1)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status := postWebhook(t, server, tt.signature, tt.body); status != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401", status)
			}
		})
	}
}
