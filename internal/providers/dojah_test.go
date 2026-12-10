package providers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/providers"
)

// dojahFixture serves a recorded Dojah answer and returns the adapter pointed
// at it. The Dojah API is the system boundary under test, so the fake is the
// transport, never the adapter.
func dojahFixture(t *testing.T, status int, fixture string) provider.VerificationProvider {
	t.Helper()
	payload, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Dojah names the attempt in a response header rather than the body.
		w.Header().Set("requestid", "dojah-req-1")
		w.WriteHeader(status)
		_, _ = w.Write(payload)
	}))
	t.Cleanup(server.Close)

	set, err := providers.New(providers.Options{
		Verification:              "dojah",
		Payment:                   "fake",
		Email:                     "fake",
		VerificationAppID:         "test-app-id",
		VerificationAppKey:        "test-app-key",
		VerificationBaseURL:       server.URL,
		VerificationWebhookSecret: "dojah-webhook-secret",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return set.Verification
}

func TestDojahApprovesAIdentityTheProviderFound(t *testing.T) {
	verification := dojahFixture(t, http.StatusOK, "testdata/dojah-verify-found.json")

	result, err := verification.VerifyIdentity(context.Background(), provider.VerificationRequest{
		UserID:         "user-1",
		Country:        "NG",
		IdentifierType: provider.IdentifierBVN,
		Identifier:     "22233344455",
		SelfieBase64:   "aGVsbG8=",
	})
	if err != nil {
		t.Fatalf("VerifyIdentity() error = %v", err)
	}
	if !result.IdentityFound {
		t.Error("IdentityFound = false, want true for a resolvable Dojah entity")
	}
	if result.Status != provider.VerificationApproved {
		t.Errorf("Status = %q, want approved", result.Status)
	}
	// The recorded answer scores 0.97 of 1; the port reports a 0-100 score.
	if result.MatchScore != 97 {
		t.Errorf("MatchScore = %d, want 97", result.MatchScore)
	}
	if result.ProviderReference == "" {
		t.Error("ProviderReference is empty, want the Dojah request id")
	}
}

func TestDojahApprovesATopLevelEntityWithSelfieMatch(t *testing.T) {
	verification := dojahFixture(t, http.StatusOK, "testdata/dojah-verify-found-with-selfie-match.json")

	result, err := verification.VerifyIdentity(context.Background(), provider.VerificationRequest{
		UserID:         "user-1",
		Country:        "NG",
		IdentifierType: provider.IdentifierBVN,
		Identifier:     "22233344455",
		SelfieBase64:   "aGVsbG8=",
	})
	if err != nil {
		t.Fatalf("VerifyIdentity() error = %v", err)
	}
	if !result.IdentityFound {
		t.Error("IdentityFound = false, want true for a resolvable Dojah entity with selfie match")
	}
	if result.Status != provider.VerificationApproved {
		t.Errorf("Status = %q, want approved", result.Status)
	}
	// confidence_value 97 normalizes to 97 on the 0-100 scale.
	if result.MatchScore != 97 {
		t.Errorf("MatchScore = %d, want 97", result.MatchScore)
	}
	if result.ProviderReference == "" {
		t.Error("ProviderReference is empty, want the Dojah request id")
	}
}

func TestDojahActionRequiredWhenSelfieMismatch(t *testing.T) {
	verification := dojahFixture(t, http.StatusOK, "testdata/dojah-verify-found-with-selfie-mismatch.json")

	result, err := verification.VerifyIdentity(context.Background(), provider.VerificationRequest{
		UserID:         "user-1",
		Country:        "NG",
		IdentifierType: provider.IdentifierBVN,
		Identifier:     "22233344455",
		SelfieBase64:   "aGVsbG8=",
	})
	if err != nil {
		t.Fatalf("VerifyIdentity() error = %v", err)
	}
	if !result.IdentityFound {
		t.Error("IdentityFound = false, want true even when selfie does not match")
	}
	if result.Status != provider.VerificationActionRequired {
		t.Errorf("Status = %q, want action_required when selfie does not match", result.Status)
	}
	if result.Reason != "selfie did not match identity" {
		t.Errorf("Reason = %q, want 'selfie did not match identity'", result.Reason)
	}
}

func TestDojahReportsAnIdentityItCouldNotFind(t *testing.T) {
	verification := dojahFixture(t, http.StatusOK, "testdata/dojah-verify-not-found.json")

	result, err := verification.VerifyIdentity(context.Background(), provider.VerificationRequest{
		UserID:         "user-2",
		IdentifierType: provider.IdentifierNIN,
		Identifier:     "11122233344",
	})
	if err != nil {
		t.Fatalf("VerifyIdentity() error = %v", err)
	}
	if result.IdentityFound {
		t.Error("IdentityFound = true, want false for an unresolvable identifier")
	}
	if result.Status != provider.VerificationActionRequired {
		t.Errorf("Status = %q, want action_required for a malformed identifier", result.Status)
	}
}

func TestDojahNotFoundWithTopLevelEntity(t *testing.T) {
	verification := dojahFixture(t, http.StatusOK, "testdata/dojah-verify-not-found-top-level.json")

	result, err := verification.VerifyIdentity(context.Background(), provider.VerificationRequest{
		UserID:         "user-2",
		Country:        "NG",
		IdentifierType: provider.IdentifierBVN,
		Identifier:     "99999999999",
		SelfieBase64:   "",
	})
	if err != nil {
		t.Fatalf("VerifyIdentity() error = %v", err)
	}
	if result.IdentityFound {
		t.Error("IdentityFound = true, want false for a top-level entity with no identity data")
	}
	if result.Status != provider.VerificationActionRequired {
		t.Errorf("Status = %q, want action_required for entity with no identity data", result.Status)
	}
}
