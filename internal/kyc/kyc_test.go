package kyc_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/kyc"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

func newFixture(t *testing.T) (*kyc.Store, *fake.Verification, string) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	authStore := auth.NewStore(pool)
	_, _, err := authStore.Register(t.Context(), "Ada", "Lovelace", "ada@example.com", "correct-horse-12")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	var userID string
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email='ada@example.com'`).Scan(&userID); err != nil {
		t.Fatalf("find user: %v", err)
	}
	verification := fake.NewVerification()
	return kyc.NewStore(pool, 0), verification, userID
}

func newUser(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	authStore := auth.NewStore(pool)
	_, _, err := authStore.Register(t.Context(), "Ada", "Lovelace", "ada@example.com", "correct-horse-12")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	var userID string
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email='ada@example.com'`).Scan(&userID); err != nil {
		t.Fatalf("find user: %v", err)
	}
	return pool, userID
}

// approvalEvent is an approval callback carrying the evidence the approval
// rests on, which is what the KYC slice requires of one.
func approvalEvent(reference string) provider.VerificationEvent {
	return provider.VerificationEvent{
		ProviderReference: reference,
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        kyc.DefaultMatchThreshold,
	}
}

func startInput(idType, identifier string) kyc.StartInput {
	return kyc.StartInput{IdentifierType: idType, Identifier: identifier, SelfieBase64: "aGVsbG8="}
}

func TestStartAndVerifyApproved(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-ref-1",
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        95,
	})
	state, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if state.Status != string(provider.VerificationApproved) {
		t.Errorf("status = %q, want approved", state.Status)
	}

	var rawCount int
	if err := store.Pool().QueryRow(ctx,
		`SELECT count(*) FROM kyc_verifications WHERE user_id=$1 AND (identifier_masked LIKE '%12345678901%' OR identifier_masked LIKE '%aGVsbG8%')`,
		userID).Scan(&rawCount); err != nil {
		t.Fatalf("count raw leaks: %v", err)
	}
	if rawCount != 0 {
		t.Error("raw identifier or selfie stored; want only masked value and hash")
	}

	var masked, hash, ref string
	if err := store.Pool().QueryRow(ctx,
		`SELECT identifier_masked, identifier_hash, provider_reference FROM kyc_verifications WHERE user_id=$1`,
		userID).Scan(&masked, &hash, &ref); err != nil {
		t.Fatalf("read verification: %v", err)
	}
	if masked == "12345678901" {
		t.Error("masked identifier equals the raw identifier")
	}
	if want := kyc.HashIdentifier("12345678901"); hash != want {
		t.Errorf("identifier hash = %q, want %q", hash, want)
	}
	if hash == kyc.HashIdentifier("98765432109") {
		t.Error("identifier hash does not depend on the identifier")
	}
	if ref != "dojah-ref-1" {
		t.Errorf("provider reference = %q, want dojah-ref-1", ref)
	}
}

func TestActionRequiredAllowsThreeAttemptsThenRejects(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	for attempt := 1; attempt <= 2; attempt++ {
		verification.QueueResult(provider.VerificationResult{
			ProviderReference: "dojah-retry",
			Status:            provider.VerificationActionRequired,
			Reason:            "low match",
			MatchScore:        40,
		})
		state, err := store.Start(ctx, verification, userID, startInput("nin", "12345678901"))
		if err != nil {
			t.Fatalf("attempt %d Start() error = %v", attempt, err)
		}
		if state.Status != string(provider.VerificationActionRequired) {
			t.Fatalf("attempt %d status = %q, want action_required", attempt, state.Status)
		}
	}

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-retry",
		Status:            provider.VerificationActionRequired,
		Reason:            "low match",
	})
	state, err := store.Start(ctx, verification, userID, startInput("nin", "12345678901"))
	if err != nil {
		t.Fatalf("third Start() error = %v", err)
	}
	if state.Status != string(provider.VerificationRejected) {
		t.Errorf("third status = %q, want rejected (attempts exhausted)", state.Status)
	}
}

func TestTerminalRejectionIsDistinct(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-fraud",
		Status:            provider.VerificationRejected,
		Reason:            "fraud",
	})
	state, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if state.Status != string(provider.VerificationRejected) {
		t.Errorf("status = %q, want rejected", state.Status)
	}
	if state.FailureReason != "fraud" {
		t.Errorf("reason = %q, want fraud", state.FailureReason)
	}

	// Terminal rejection blocks further attempts.
	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-late",
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        99,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); err == nil {
		t.Error("Start() after terminal rejection = nil, want an error")
	}
}

func TestPendingResolvedByWebhook(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-pending-1",
		Status:            provider.VerificationPendingReview,
		Reason:            "manual review",
	})
	state, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if state.Status != string(provider.VerificationPendingReview) {
		t.Fatalf("status = %q, want pending_review", state.Status)
	}

	// A pending review resolves by callback, not by submitting again.
	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-pending-2",
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        99,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); !kyc.IsPending(err) {
		t.Errorf("Start() while pending error = %v, want pending", err)
	}

	updated, err := store.ApplyWebhook(ctx, approvalEvent("dojah-pending-1"))
	if err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	if updated.Status != string(provider.VerificationApproved) {
		t.Errorf("webhook status = %q, want approved", updated.Status)
	}

	// Duplicate delivery is idempotent.
	again, err := store.ApplyWebhook(ctx, approvalEvent("dojah-pending-1"))
	if err != nil {
		t.Fatalf("duplicate ApplyWebhook() error = %v", err)
	}
	if again.Status != string(provider.VerificationApproved) {
		t.Errorf("duplicate webhook status = %q, want approved", again.Status)
	}

	// A later event must not move a decided Verification Status.
	if _, err := store.ApplyWebhook(ctx, provider.VerificationEvent{
		ProviderReference: "dojah-pending-1",
		Status:            provider.VerificationRejected,
		Reason:            "late",
	}); !kyc.IsTerminal(err) {
		t.Errorf("webhook after approval error = %v, want terminal", err)
	}
}

// TestVerificationResultWritesTheMatrixNotice covers the verification-result
// row: a pending attempt writes nothing, the decided webhook writes both
// channels once, and a duplicate delivery does not add rows (spec §13).
func TestVerificationResultWritesTheMatrixNotice(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-result",
		Status:            provider.VerificationPendingReview,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if got := notificationCount(t, store, userID, "verification_result"); got != 0 {
		t.Fatalf("notifications before a decision = %d, want 0", got)
	}

	if _, err := store.ApplyWebhook(ctx, approvalEvent("dojah-result")); err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	if got := notificationCount(t, store, userID, "verification_result"); got != 2 {
		t.Errorf("notifications after approval = %d, want 2 (email + in-app)", got)
	}

	if _, err := store.ApplyWebhook(ctx, approvalEvent("dojah-result")); err != nil {
		t.Fatalf("duplicate ApplyWebhook() error = %v", err)
	}
	if got := notificationCount(t, store, userID, "verification_result"); got != 2 {
		t.Errorf("notifications after duplicate = %d, want 2 (deduplicated)", got)
	}
}

func notificationCount(t *testing.T, store *kyc.Store, userID, kind string) int {
	t.Helper()
	var count int
	if err := store.Pool().QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = $2`, userID, kind).Scan(&count); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	return count
}

func TestWebhookRejectsUnknownStatus(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-pending-9",
		Status:            provider.VerificationPendingReview,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	for _, status := range []provider.VerificationStatus{"pending", "verified", ""} {
		if _, err := store.ApplyWebhook(ctx, provider.VerificationEvent{
			ProviderReference: "dojah-pending-9",
			Status:            status,
		}); !kyc.IsValidation(err) {
			t.Errorf("status %q error = %v, want validation", status, err)
		}
	}
	state, err := store.GetState(ctx, userID)
	if err != nil {
		t.Fatalf("GetState() error = %v", err)
	}
	if state.Status != string(provider.VerificationPendingReview) {
		t.Errorf("status = %q, want pending_review to be unchanged", state.Status)
	}
}

func TestWebhookRejectsSupersededReference(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-old",
		Status:            provider.VerificationPendingReview,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if _, err := store.ApplyWebhook(ctx, provider.VerificationEvent{
		ProviderReference: "dojah-old",
		Status:            provider.VerificationRejected,
		Reason:            "no match",
	}); err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}

	// A replayed event for the superseded attempt must not resurrect it.
	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-new",
		Status:            provider.VerificationPendingReview,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); !kyc.IsTerminal(err) {
		t.Fatalf("Start() after rejection error = %v, want terminal", err)
	}
	if _, err := store.ApplyWebhook(ctx, approvalEvent("dojah-old")); err == nil {
		t.Error("replayed webhook = nil error, want refusal")
	}
}

func TestApprovedBelowThresholdIsActionRequired(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-low",
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        kyc.DefaultMatchThreshold - 1,
	})
	state, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if state.Status != string(provider.VerificationActionRequired) {
		t.Errorf("status = %q, want action_required for a below-threshold match", state.Status)
	}
	if state.FailureReason == "" {
		t.Error("failure reason is empty, want an explanation")
	}
}

func TestMatchThresholdIsConfigurable(t *testing.T) {
	pool, userID := newUser(t)
	verification := fake.NewVerification()
	ctx := t.Context()
	store := kyc.NewStore(pool, 50)

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-tuned",
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        60,
	})
	state, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if state.Status != string(provider.VerificationApproved) {
		t.Errorf("status = %q, want approved at a 50 threshold", state.Status)
	}
}

func TestStartRejectsBadInput(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	for name, input := range map[string]kyc.StartInput{
		"bad type":  {IdentifierType: "passport", Identifier: "12345678901", SelfieBase64: "aGVsbG8="},
		"short bvn": {IdentifierType: "bvn", Identifier: "123", SelfieBase64: "aGVsbG8="},
		"empty id":  {IdentifierType: "nin", Identifier: "", SelfieBase64: "aGVsbG8="},
		"no selfie": {IdentifierType: "bvn", Identifier: "12345678901", SelfieBase64: ""},
		"non-digit": {IdentifierType: "bvn", Identifier: "1234567890a", SelfieBase64: "aGVsbG8="},
	} {
		if _, err := store.Start(ctx, verification, userID, input); err == nil {
			t.Errorf("%s: Start() = nil, want validation error", name)
		}
	}
	if verification.Calls() != 0 {
		t.Errorf("provider calls = %d, want 0 (validation must precede provider call)", verification.Calls())
	}
}

func TestIsVerifiedGatesRestrictedActions(t *testing.T) {
	store, verification, userID := newFixture(t)
	ctx := t.Context()

	verified, err := store.IsVerified(ctx, userID)
	if err != nil {
		t.Fatalf("IsVerified() error = %v", err)
	}
	if verified {
		t.Error("IsVerified() = true before approval; want false")
	}

	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-ref-9",
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        95,
	})
	if _, err := store.Start(ctx, verification, userID, startInput("bvn", "12345678901")); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	verified, err = store.IsVerified(ctx, userID)
	if err != nil {
		t.Fatalf("IsVerified() error = %v", err)
	}
	if !verified {
		t.Error("IsVerified() = false after approval; want true")
	}
}
