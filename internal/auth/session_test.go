package auth_test

import (
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
)

func registerVerified(t *testing.T, store *auth.Store, email string) (string, string) {
	t.Helper()
	ctx := t.Context()
	_, token, err := store.Register(ctx, "Ada", "Lovelace", email, "correct-horse-12")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if _, err := store.VerifyEmail(ctx, token); err != nil {
		t.Fatalf("VerifyEmail() error = %v", err)
	}
	return email, "correct-horse-12"
}

func TestLoginReturnsSessionAndRefreshToken(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, password := registerVerified(t, store, "ada@example.com")

	session, user, raw, err := store.Login(ctx, email, password)
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if session.ID == "" || raw == "" {
		t.Error("Login() returned an empty session or refresh token")
	}
	if user.Email != email {
		t.Errorf("Login() user email = %q, want %q", user.Email, email)
	}

	var storedHash string
	if err := store.Pool().QueryRow(ctx,
		`SELECT refresh_token_hash FROM sessions WHERE id = $1`, session.ID).Scan(&storedHash); err != nil {
		t.Fatalf("read session hash: %v", err)
	}
	if storedHash != auth.HashToken(raw) {
		t.Error("refresh token is not stored as its hash")
	}
	if storedHash == raw {
		t.Error("refresh token appears to be stored in the clear")
	}
}

func TestLoginRejectsBadCredentials(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	registerVerified(t, store, "ada@example.com")

	if _, _, _, err := store.Login(ctx, "ada@example.com", "wrong-password-99"); !auth.IsInvalidCredentials(err) {
		t.Errorf("Login(wrong password) error = %v, want invalid credentials", err)
	}
	if _, _, _, err := store.Login(ctx, "nobody@example.com", "correct-horse-12"); !auth.IsInvalidCredentials(err) {
		t.Errorf("Login(unknown email) error = %v, want invalid credentials", err)
	}
}

func TestRefreshRotatesToken(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, password := registerVerified(t, store, "ada@example.com")

	session, _, first, err := store.Login(ctx, email, password)
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}

	rotated, second, err := store.Refresh(ctx, first)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if rotated.ID != session.ID {
		t.Errorf("Refresh() session = %q, want %q", rotated.ID, session.ID)
	}
	if second == first {
		t.Error("Refresh() returned the same token; want rotation")
	}
}

func TestRefreshReuseRevokesSessionAndAlerts(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, password := registerVerified(t, store, "ada@example.com")

	session, user, first, err := store.Login(ctx, email, password)
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if _, _, err := store.Refresh(ctx, first); err != nil {
		t.Fatalf("first Refresh() error = %v", err)
	}

	if _, _, err := store.Refresh(ctx, first); !auth.IsTokenReuse(err) {
		t.Fatalf("replayed Refresh() error = %v, want token reuse", err)
	}

	if _, err := store.FindSession(ctx, session.ID); !auth.IsInvalidToken(err) {
		t.Errorf("FindSession(after reuse) error = %v, want invalid token (revoked)", err)
	}

	var alertCount int
	if err := store.Pool().QueryRow(ctx,
		`SELECT count(*) FROM security_alerts WHERE user_id = $1 AND type = 'refresh_token_reuse'`,
		user.ID).Scan(&alertCount); err != nil {
		t.Fatalf("count alerts: %v", err)
	}
	if alertCount != 1 {
		t.Errorf("security alerts = %d, want 1", alertCount)
	}
}

func TestLogoutRevokesSession(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, password := registerVerified(t, store, "ada@example.com")

	session, _, _, err := store.Login(ctx, email, password)
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if err := store.Logout(ctx, session.ID); err != nil {
		t.Fatalf("Logout() error = %v", err)
	}
	if _, err := store.FindSession(ctx, session.ID); !auth.IsInvalidToken(err) {
		t.Errorf("FindSession(after logout) error = %v, want invalid token", err)
	}
	if err := store.Logout(ctx, session.ID); err != nil {
		t.Errorf("second Logout() error = %v, want idempotent nil", err)
	}
}

func TestUpdateProfile(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, password := registerVerified(t, store, "ada@example.com")

	_, user, _, err := store.Login(ctx, email, password)
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	updated, err := store.UpdateProfile(ctx, user.ID, "Augusta", "King")
	if err != nil {
		t.Fatalf("UpdateProfile() error = %v", err)
	}
	if updated.FirstName != "Augusta" || updated.LastName != "King" {
		t.Errorf("UpdateProfile() = %q %q, want Augusta King", updated.FirstName, updated.LastName)
	}
	if updated.Email != email {
		t.Errorf("UpdateProfile() email = %q, want unchanged %q", updated.Email, email)
	}
	if _, err := store.UpdateProfile(ctx, user.ID, "", "King"); !auth.IsValidation(err) {
		t.Errorf("UpdateProfile(empty name) error = %v, want validation", err)
	}
}
