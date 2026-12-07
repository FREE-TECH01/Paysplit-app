package auth_test

import (
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
)

func TestForgotPasswordIsConsistentForUnknownEmail(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()

	token, err := store.RequestPasswordReset(ctx, "nobody@example.com")
	if err != nil {
		t.Fatalf("RequestPasswordReset(unknown) error = %v", err)
	}
	if token != "" {
		t.Error("RequestPasswordReset(unknown) returned a token; want empty to avoid enumeration")
	}

	var outboxCount int
	if err := store.Pool().QueryRow(ctx,
		`SELECT count(*) FROM outbox WHERE type='password_reset'`).Scan(&outboxCount); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if outboxCount != 0 {
		t.Errorf("outbox password_reset rows = %d, want 0 for unknown email", outboxCount)
	}
}

func TestPasswordResetFlowRevokesSessionsAndIsSingleUse(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, password := registerVerified(t, store, "ada@example.com")

	session, _, _, err := store.Login(ctx, email, password)
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}

	token, err := store.RequestPasswordReset(ctx, email)
	if err != nil {
		t.Fatalf("RequestPasswordReset() error = %v", err)
	}
	if token == "" {
		t.Fatal("RequestPasswordReset() returned an empty token")
	}

	var storedHash string
	if err := store.Pool().QueryRow(ctx,
		`SELECT token_hash FROM password_reset_tokens WHERE user_id = $1`, session.UserID).Scan(&storedHash); err != nil {
		t.Fatalf("read reset token hash: %v", err)
	}
	if storedHash != auth.HashToken(token) {
		t.Error("reset token is not stored as its hash")
	}

	if err := store.ResetPassword(ctx, token, "new-password-99"); err != nil {
		t.Fatalf("ResetPassword() error = %v", err)
	}

	// Old password no longer works; new one does.
	if _, _, _, err := store.Login(ctx, email, password); !auth.IsInvalidCredentials(err) {
		t.Errorf("Login(old password) error = %v, want invalid credentials", err)
	}
	if _, _, _, err := store.Login(ctx, email, "new-password-99"); err != nil {
		t.Errorf("Login(new password) error = %v", err)
	}

	// All sessions revoked by the reset.
	if _, err := store.FindSession(ctx, session.ID); !auth.IsInvalidToken(err) {
		t.Errorf("FindSession(after reset) error = %v, want invalid token", err)
	}

	// Token cannot be reused.
	if err := store.ResetPassword(ctx, token, "another-pass-11"); err == nil {
		t.Error("ResetPassword(reused token) = nil, want an error")
	}
	if err := store.ResetPassword(ctx, "bogus-token", "another-pass-11"); err == nil {
		t.Error("ResetPassword(bogus) = nil, want an error")
	}
}

func TestPasswordResetRejectsExpiredToken(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, _ := registerVerified(t, store, "ada@example.com")

	token, err := store.RequestPasswordReset(ctx, email)
	if err != nil {
		t.Fatalf("RequestPasswordReset() error = %v", err)
	}
	if _, err := store.Pool().Exec(ctx,
		`UPDATE password_reset_tokens SET expires_at = now() - interval '1 minute' WHERE token_hash = $1`,
		auth.HashToken(token)); err != nil {
		t.Fatalf("expire token: %v", err)
	}
	if err := store.ResetPassword(ctx, token, "new-password-99"); err == nil {
		t.Error("ResetPassword(expired) = nil, want an error")
	}
}

func TestChangePasswordRequiresCurrentAndRevokesOthers(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, password := registerVerified(t, store, "ada@example.com")

	keep, _, _, err := store.Login(ctx, email, password)
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	other, _, _, err := store.Login(ctx, email, password)
	if err != nil {
		t.Fatalf("second Login() error = %v", err)
	}

	if err := store.ChangePassword(ctx, keep.UserID, "wrong-password-99", "new-password-99", keep.ID); err == nil {
		t.Error("ChangePassword(wrong current) = nil, want an error")
	}

	if err := store.ChangePassword(ctx, keep.UserID, password, "new-password-99", keep.ID); err != nil {
		t.Fatalf("ChangePassword() error = %v", err)
	}

	// Current session survives; the other is revoked.
	if _, err := store.FindSession(ctx, keep.ID); err != nil {
		t.Errorf("FindSession(current) error = %v, want active", err)
	}
	if _, err := store.FindSession(ctx, other.ID); !auth.IsInvalidToken(err) {
		t.Errorf("FindSession(other) error = %v, want invalid token", err)
	}
	if _, _, _, err := store.Login(ctx, email, "new-password-99"); err != nil {
		t.Errorf("Login(new password) error = %v", err)
	}
}

func TestLoginCreatesNotification(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, password := registerVerified(t, store, "ada@example.com")

	session, user, _, err := store.Login(ctx, email, password)
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}

	var count int
	if err := store.Pool().QueryRow(ctx,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = 'security_alert'`, user.ID).Scan(&count); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if count != 1 {
		t.Errorf("security_alert notifications = %d, want 1", count)
	}
	_ = session
}

func TestExportExcludesSecrets(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	email, _ := registerVerified(t, store, "ada@example.com")

	user, err := store.GetUserByID(ctx, mustUserID(t, store, email))
	if err != nil {
		t.Fatalf("GetUserByID() error = %v", err)
	}
	exported, err := store.ExportUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("ExportUser() error = %v", err)
	}
	for _, key := range []string{"password_hash", "password", "token", "secret", "bvn", "nin", "account_number"} {
		if _, ok := exported[key]; ok {
			t.Errorf("export contains %q; want secrets excluded", key)
		}
	}
	if exported["email"] != email {
		t.Errorf("export email = %v, want %q", exported["email"], email)
	}
}

func mustUserID(t *testing.T, store *auth.Store, email string) string {
	t.Helper()
	var id string
	if err := store.Pool().QueryRow(t.Context(),
		`SELECT id FROM users WHERE email = $1`, email).Scan(&id); err != nil {
		t.Fatalf("find user: %v", err)
	}
	return id
}
