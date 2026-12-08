package kyc_test

import (
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/kyc"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// Approval needs two things from the provider (spec section 5): an identity it
// could resolve, and a selfie match at or above the threshold. A score with no
// identity behind it approves nobody.

func TestApprovalNeedsAnIdentityTheProviderFound(t *testing.T) {
	store, verification, userID := newFixture(t)

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-no-identity",
		Status:            provider.VerificationApproved,
		MatchScore:        99,
		IdentityFound:     false,
	})
	state, err := store.Start(t.Context(), verification, userID, startInput("bvn", "12345678901"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if state.Status != string(provider.VerificationActionRequired) {
		t.Errorf("status = %q, want action_required when no identity was found", state.Status)
	}
	if state.FailureReason == "" {
		t.Error("failure reason is empty, want an explanation")
	}
}

func TestApprovalNeedsBothAnIdentityAndAMatchingSelfie(t *testing.T) {
	store, verification, userID := newFixture(t)

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-identity-and-score",
		Status:            provider.VerificationApproved,
		MatchScore:        kyc.DefaultMatchThreshold,
		IdentityFound:     true,
	})
	state, err := store.Start(t.Context(), verification, userID, startInput("bvn", "12345678901"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if state.Status != string(provider.VerificationApproved) {
		t.Errorf("status = %q, want approved", state.Status)
	}
}

func TestAnIdentityNotFoundIsRetryableNotTerminal(t *testing.T) {
	store, verification, userID := newFixture(t)

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-first-miss",
		Status:            provider.VerificationApproved,
		IdentityFound:     false,
	})
	if _, err := store.Start(t.Context(), verification, userID, startInput("nin", "12345678901")); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	// The User corrects the identifier and tries again.
	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-second-miss",
		Status:            provider.VerificationApproved,
		IdentityFound:     false,
	})
	state, err := store.Start(t.Context(), verification, userID, startInput("nin", "98765432100"))
	if err != nil {
		t.Fatalf("second Start() error = %v", err)
	}
	if state.Status != string(provider.VerificationActionRequired) {
		t.Errorf("status = %q, want action_required on the second attempt too", state.Status)
	}
}

// The asynchronous callback is the path a real Dojah integration actually
// resolves on (spec story 26), so the approval rule has to hold there too: a
// callback that says "approved" without the evidence the synchronous answer
// carried must not unlock money movement.
func TestWebhookApprovalNeedsAnIdentityTheProviderFound(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-webhook-no-identity",
		Status:            provider.VerificationPendingReview,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	state, err := store.ApplyWebhook(ctx, provider.VerificationEvent{
		ProviderReference: "dojah-webhook-no-identity",
		Status:            provider.VerificationApproved,
		IdentityFound:     false,
		MatchScore:        99,
	})
	if err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	if state.Status != string(provider.VerificationActionRequired) {
		t.Errorf("status = %q, want action_required when the callback resolves no identity", state.Status)
	}
	if state.FailureReason == "" {
		t.Error("failure reason is empty, want an explanation")
	}
	verified, err := store.IsVerified(ctx, userID)
	if err != nil {
		t.Fatalf("IsVerified() error = %v", err)
	}
	if verified {
		t.Error("IsVerified() = true after an unevidenced webhook approval; the eligibility gate is bypassed")
	}
}

func TestWebhookApprovalNeedsAMatchAtOrAboveTheThreshold(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-webhook-low-score",
		Status:            provider.VerificationPendingReview,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	state, err := store.ApplyWebhook(ctx, provider.VerificationEvent{
		ProviderReference: "dojah-webhook-low-score",
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        kyc.DefaultMatchThreshold - 1,
	})
	if err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	if state.Status != string(provider.VerificationActionRequired) {
		t.Errorf("status = %q, want action_required for a below-threshold match", state.Status)
	}
}

// A callback carrying the same evidence the synchronous answer carried is
// approved, so the rule refuses unevidenced approvals rather than approvals.
func TestWebhookApprovalWithEvidenceIsApproved(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-webhook-evidenced",
		Status:            provider.VerificationPendingReview,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	state, err := store.ApplyWebhook(ctx, provider.VerificationEvent{
		ProviderReference: "dojah-webhook-evidenced",
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        kyc.DefaultMatchThreshold,
	})
	if err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	if state.Status != string(provider.VerificationApproved) {
		t.Errorf("status = %q, want approved", state.Status)
	}
}
