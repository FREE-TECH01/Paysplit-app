package providers_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/providers"
)

// A provider that is slow, broken, or refusing must be told apart by the
// caller: a timeout means the answer is unknown and the attempt is uncertain,
// a 5xx means the call can be repeated, and a refusal means retrying cannot
// help (spec section 10).

func TestDojahReportsAProviderOutOfService(t *testing.T) {
	verification := slowDojah(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":500,"description":"service unavailable"}`, http.StatusServiceUnavailable)
	}))

	_, err := verification.VerifyIdentity(context.Background(), identityRequest())
	if !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Errorf("error = %v, want ErrProviderUnavailable", err)
	}
	if !errors.Is(err, provider.ErrProviderServerError) {
		t.Errorf("error = %v, want ErrProviderServerError", err)
	}
	if errors.Is(err, provider.ErrProviderTimeout) {
		t.Errorf("error = %v, want no timeout for a 5xx answer", err)
	}
}

func TestDojahDistinguishesATimeoutFromARefusal(t *testing.T) {
	verification := slowDojah(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := verification.VerifyIdentity(ctx, identityRequest())
	if !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Errorf("error = %v, want ErrProviderUnavailable", err)
	}
	if !errors.Is(err, provider.ErrProviderTimeout) {
		t.Errorf("error = %v, want ErrProviderTimeout", err)
	}
	if errors.Is(err, provider.ErrProviderServerError) {
		t.Errorf("error = %v, want no server error for a timeout", err)
	}
}

func TestDojahReportsARefusalAsSomethingRetryCannotFix(t *testing.T) {
	verification := slowDojah(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":400,"description":"invalid identifier"}`, http.StatusBadRequest)
	}))

	_, err := verification.VerifyIdentity(context.Background(), identityRequest())
	if errors.Is(err, provider.ErrProviderUnavailable) {
		t.Errorf("error = %v, want a refusal to be retry-proof, not unavailable", err)
	}
	if err == nil {
		t.Fatal("VerifyIdentity() error = nil, want the refusal")
	}
}

func TestPaystackReportsAProviderOutOfService(t *testing.T) {
	payment := slowPaystack(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"status":false,"message":"Service Unavailable"}`, http.StatusBadGateway)
	}))

	_, err := payment.InitiateTransfer(context.Background(), provider.TransferRequest{
		Reference:     "trf_classify_1",
		AmountMinor:   50000,
		Currency:      "NGN",
		AccountName:   "CHUKWUMBA ACHOLLA",
		AccountNumber: "0123456789",
		BankCode:      "001",
	})
	if !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Errorf("error = %v, want ErrProviderUnavailable", err)
	}
	if !errors.Is(err, provider.ErrProviderServerError) {
		t.Errorf("error = %v, want ErrProviderServerError", err)
	}
}

func TestPaystackReportsARefusalAsSomethingRetryCannotFix(t *testing.T) {
	payment := slowPaystack(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"status":false,"message":"Recipient is invalid"}`, http.StatusUnprocessableEntity)
	}))

	_, err := payment.InitiateTransfer(context.Background(), provider.TransferRequest{
		Reference:     "trf_classify_2",
		AmountMinor:   50000,
		Currency:      "NGN",
		AccountName:   "CHUKWUMBA ACHOLLA",
		AccountNumber: "0123456789",
		BankCode:      "001",
	})
	if errors.Is(err, provider.ErrProviderUnavailable) {
		t.Errorf("error = %v, want a refusal to be retry-proof, not unavailable", err)
	}
	if err == nil {
		t.Fatal("InitiateTransfer() error = nil, want the refusal")
	}
}

func slowDojah(t *testing.T, handler http.Handler) provider.VerificationProvider {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	set, err := providers.New(providers.Options{
		Verification:        "dojah",
		Payment:             "fake",
		Email:               "fake",
		VerificationAppID:   "test-app-id",
		VerificationAppKey:  "test-app-key",
		VerificationBaseURL: server.URL,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return set.Verification
}

func slowPaystack(t *testing.T, handler http.Handler) provider.PaymentProvider {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	set, err := providers.New(providers.Options{
		Verification:     "fake",
		Payment:          "paystack",
		Email:            "fake",
		PaymentSecretKey: "sk_test_recorded",
		PaymentBaseURL:   server.URL,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return set.Payment
}

func identityRequest() provider.VerificationRequest {
	return provider.VerificationRequest{
		UserID:         "user-1",
		Country:        "NG",
		IdentifierType: provider.IdentifierBVN,
		Identifier:     "22233344455",
		SelfieBase64:   "aGVsbG8=",
	}
}
