package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/kyc"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// TestRequireVerifiedGatesRestrictedActions covers the eligibility gate seam
// that restricted routes (salary account, activation, disbursement) will mount.
func TestRequireVerifiedGatesRestrictedActions(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	if _, _, err := authStore.Register(ctx, "Ada", "Lovelace", "ada@example.com", "correct-horse-12"); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	var userID string
	if err := pool.QueryRow(ctx, `SELECT id FROM users WHERE email='ada@example.com'`).Scan(&userID); err != nil {
		t.Fatalf("find user: %v", err)
	}

	api := &api{
		logger: slog.New(slog.NewJSONHandler(&strings.Builder{}, nil)),
		kyc:    kyc.NewStore(pool, 0),
	}
	restricted := api.requireVerified(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	invoke := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/salary-account", nil)
		request = request.WithContext(context.WithValue(request.Context(), authContextKey{},
			authContext{user: &auth.User{ID: userID}, session: &auth.Session{UserID: userID}}))
		recorder := httptest.NewRecorder()
		restricted.ServeHTTP(recorder, request)
		return recorder
	}

	refused := invoke()
	if refused.Code != http.StatusForbidden {
		t.Fatalf("unverified status = %d, want 403", refused.Code)
	}
	if !strings.Contains(refused.Body.String(), KYCRequired) {
		t.Errorf("body = %s, want code %q", refused.Body.String(), KYCRequired)
	}

	verification := fake.NewVerification()
	verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-gate",
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		MatchScore:        99,
	})
	if _, err := api.kyc.Start(ctx, verification, userID, kyc.StartInput{
		IdentifierType: "bvn", Identifier: "12345678901", SelfieBase64: "aGVsbG8=",
	}); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	if allowed := invoke(); allowed.Code != http.StatusNoContent {
		t.Errorf("verified status = %d, want 204; body = %s", allowed.Code, allowed.Body.String())
	}
}
