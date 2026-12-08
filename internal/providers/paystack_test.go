package providers_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/providers"
)

// PayStackSignatureHeader is the header Paystack publishes the digest on.
const PayStackSignatureHeader = "x-paystack-signature"

// paystackWebhookSecret is the secret the recorded fixtures were signed with.
const paystackWebhookSecret = "ps_webhook_secret"

// paystackFixture serves recorded Paystack answers and returns the adapter
// pointed at them. Every handler answers status with the named fixture.
func paystackFixture(t *testing.T, handlers map[string]fixtureAnswer) provider.PaymentProvider {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := handlers[r.URL.Path]
		if !ok {
			t.Fatalf("unexpected provider call to %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(answer.status)
		_, _ = w.Write(answer.body)
	}))
	t.Cleanup(server.Close)

	set, err := providers.New(providers.Options{
		Verification:         "fake",
		Payment:              "paystack",
		Email:                "fake",
		PaymentSecretKey:     "sk_test_recorded",
		PaymentBaseURL:       server.URL,
		PaymentWebhookSecret: paystackWebhookSecret,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return set.Payment
}

// fixtureAnswer is one recorded provider answer.
type fixtureAnswer struct {
	status int
	body   []byte
}

func fixture(t *testing.T, name string, status int) fixtureAnswer {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return fixtureAnswer{status: status, body: body}
}

// The digests below were produced with openssl over the recorded fixture bytes
// (`openssl dgst -sha512 -hmac $PAYMENT_WEBHOOK_SECRET <fixture>`), so the
// test asserts against the digest Paystack would have published rather than
// against one recomputed by the code under test.
const (
	chargeSuccessDigest  = "1c599bbfa9b45a4c897f83a7b31cb85f1d9e90b98bc137ec698235889fd31c593ec1de20a488d8bbafef01cc7f12a58a74127050ae7ed0b0c32a9012961c5df1"
	transferFailedDigest = "e8852c390c3cb5076a947feb8e0c495744974c893212797f5a88f072cebd291c488962094939f859b77dd9d5e0cda64b9eaebcec15c4cd6b9fd9fa9b70997acb"
)

func TestPaystackAcceptsAWebhookItSigned(t *testing.T) {
	payment := paystackFixture(t, map[string]fixtureAnswer{
		"/webhook": fixture(t, "paystack-charge-success.json", http.StatusOK),
	})
	body, err := os.ReadFile("testdata/paystack-charge-success.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	headers := http.Header{}
	headers.Set(PayStackSignatureHeader, chargeSuccessDigest)

	event, err := payment.ParseWebhook(context.Background(), headers, body)
	if err != nil {
		t.Fatalf("ParseWebhook() error = %v", err)
	}
	if event.Type != "charge.success" {
		t.Errorf("Type = %q, want charge.success", event.Type)
	}
	if event.Reference != "PS-SALARY-REF-1" {
		t.Errorf("Reference = %q, want PS-SALARY-REF-1", event.Reference)
	}
	if event.AmountMinor != 25000000 {
		t.Errorf("AmountMinor = %d, want 25000000", event.AmountMinor)
	}
	// The credit is attributed to the Salary Account it landed in.
	if event.Destination != "0123456789" {
		t.Errorf("Destination = %q, want 0123456789", event.Destination)
	}
	if event.EventID == "" {
		t.Error("EventID is empty, want the provider event id")
	}
	if event.OccurredAt.IsZero() {
		t.Error("OccurredAt is zero, want the time the provider recorded the credit")
	}
}

func TestPaystackRejectsAWebhookItDidNotSign(t *testing.T) {
	payment := paystackFixture(t, map[string]fixtureAnswer{})
	body, err := os.ReadFile("testdata/paystack-charge-success.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	tests := []struct {
		name    string
		headers func() http.Header
	}{
		{name: "no signature header", headers: func() http.Header { return http.Header{} }},
		{name: "a signature for another body", headers: func() http.Header {
			headers := http.Header{}
			headers.Set(PayStackSignatureHeader, transferFailedDigest)
			return headers
		}},
		{name: "a plaintext token", headers: func() http.Header {
			headers := http.Header{}
			headers.Set(PayStackSignatureHeader, paystackWebhookSecret)
			return headers
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := payment.ParseWebhook(context.Background(), tt.headers(), body)
			if !errors.Is(err, provider.ErrInvalidWebhookSignature) {
				t.Errorf("ParseWebhook() error = %v, want ErrInvalidWebhookSignature", err)
			}
		})
	}
}

func TestPaystackReadsATransferCallback(t *testing.T) {
	payment := paystackFixture(t, map[string]fixtureAnswer{
		"/webhook": fixture(t, "paystack-transfer-failed.json", http.StatusOK),
	})
	body, err := os.ReadFile("testdata/paystack-transfer-failed.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	headers := http.Header{}
	headers.Set(PayStackSignatureHeader, transferFailedDigest)

	event, err := payment.ParseWebhook(context.Background(), headers, body)
	if err != nil {
		t.Fatalf("ParseWebhook() error = %v", err)
	}
	if event.Type != "transfer.failed" {
		t.Errorf("Type = %q, want transfer.failed", event.Type)
	}
	if event.Reference != "PS-TRANSFER-REF-1" {
		t.Errorf("Reference = %q, want PS-TRANSFER-REF-1", event.Reference)
	}
	if event.AmountMinor != 500000 {
		t.Errorf("AmountMinor = %d, want 500000", event.AmountMinor)
	}
}
