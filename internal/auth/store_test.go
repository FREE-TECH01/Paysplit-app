package auth_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

func newStore(t *testing.T) *auth.Store {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	return auth.NewStore(pool)
}

func TestRegisterCreatesUserAndQueuesVerificationEmail(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()

	user, token, err := store.Register(ctx, "Ada", "Lovelace", "Ada@Example.COM", "correct-horse-12")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if user.Email != "ada@example.com" {
		t.Errorf("Email = %q, want lowercased ada@example.com", user.Email)
	}
	if token == "" {
		t.Error("Register() returned an empty verification token")
	}
	if ok, err := auth.VerifyPassword(user.PasswordHash, "correct-horse-12"); err != nil || !ok {
		t.Errorf("stored hash does not verify: ok=%v err=%v", ok, err)
	}
	if user.EmailVerifiedAt != nil {
		t.Errorf("EmailVerifiedAt = %v, want nil before verification", user.EmailVerifiedAt)
	}

	var outboxCount int
	err = store.Pool().QueryRow(ctx,
		`SELECT count(*) FROM outbox WHERE type='email_verification' AND recipient='ada@example.com'`).Scan(&outboxCount)
	if err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if outboxCount != 1 {
		t.Errorf("outbox verification emails = %d, want exactly 1", outboxCount)
	}
}

// TestRegisterWritesTheWelcomeNotice covers the matrix's welcome/verify row:
// registration writes both channels in the same transaction as the account.
func TestRegisterWritesTheWelcomeNotice(t *testing.T) {
	store := newStore(t)
	if _, _, err := store.Register(t.Context(), "Ada", "Lovelace", "ada@example.com", "correct-horse-12"); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	var email, inApp int
	if err := store.Pool().QueryRow(t.Context(),
		`SELECT count(*) FILTER (WHERE channel = 'email'),
		        count(*) FILTER (WHERE channel = 'in_app')
		 FROM notifications WHERE type = 'welcome'`).Scan(&email, &inApp); err != nil {
		t.Fatalf("read welcome rows: %v", err)
	}
	if email != 1 || inApp != 1 {
		t.Errorf("welcome email/in-app rows = %d/%d, want 1/1", email, inApp)
	}

	// A resend is a fresh occurrence, so it is not deduplicated away.
	if _, err := store.ResendVerification(t.Context(), "ada@example.com"); err != nil {
		t.Fatalf("ResendVerification() error = %v", err)
	}
	if err := store.Pool().QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE type = 'welcome' AND channel = 'email'`).Scan(&email); err != nil {
		t.Fatalf("count welcome email rows: %v", err)
	}
	if email != 2 {
		t.Errorf("welcome email rows after resend = %d, want 2", email)
	}
}

func TestRegisterRejectsDuplicateEmail(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()

	if _, _, err := store.Register(ctx, "Ada", "Lovelace", "ada@example.com", "correct-horse-12"); err != nil {
		t.Fatalf("first Register() error = %v", err)
	}
	if _, _, err := store.Register(ctx, "Ada", "Other", "ADA@example.com", "correct-horse-34"); err == nil {
		t.Fatal("second Register() = nil, want a conflict error")
	} else if !auth.IsConflict(err) {
		t.Fatalf("second Register() error = %v, want a conflict", err)
	}
}

func TestVerifyEmailMarksUserVerifiedAndIsSingleUse(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()

	user, token, err := store.Register(ctx, "Ada", "Lovelace", "ada@example.com", "correct-horse-12")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	verified, err := store.VerifyEmail(ctx, token)
	if err != nil {
		t.Fatalf("VerifyEmail() error = %v", err)
	}
	if verified.ID != user.ID || verified.EmailVerifiedAt == nil {
		t.Errorf("VerifyEmail() = %+v, want verified user", verified)
	}

	if _, err := store.VerifyEmail(ctx, token); err == nil {
		t.Error("VerifyEmail(reused token) = nil, want an error")
	}
	if _, err := store.VerifyEmail(ctx, "bogus-token-value"); err == nil {
		t.Error("VerifyEmail(bogus) = nil, want an error")
	}
}

func TestResendExpiresOldTokensAndQueuesNewEmail(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()

	_, firstToken, err := store.Register(ctx, "Ada", "Lovelace", "ada@example.com", "correct-horse-12")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	secondToken, err := store.ResendVerification(ctx, "ada@example.com")
	if err != nil {
		t.Fatalf("ResendVerification() error = %v", err)
	}
	if secondToken == firstToken {
		t.Error("ResendVerification() returned the same token; want a fresh one")
	}

	if _, err := store.VerifyEmail(ctx, firstToken); err == nil {
		t.Error("VerifyEmail(old token after resend) = nil, want an error")
	}
	if _, err := store.VerifyEmail(ctx, secondToken); err != nil {
		t.Errorf("VerifyEmail(new token) error = %v", err)
	}

	var outboxCount int
	if err := store.Pool().QueryRow(ctx,
		`SELECT count(*) FROM outbox WHERE type='email_verification' AND recipient='ada@example.com'`).Scan(&outboxCount); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if outboxCount != 2 {
		t.Errorf("outbox verification emails = %d, want 2 (register + resend)", outboxCount)
	}
}

func TestVerifyEmailRejectsExpiredToken(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()

	_, token, err := store.Register(ctx, "Ada", "Lovelace", "ada@example.com", "correct-horse-12")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if _, err := store.Pool().Exec(ctx,
		`UPDATE email_verification_tokens SET expires_at = now() - interval '1 minute' WHERE token_hash = $1`,
		auth.HashToken(token)); err != nil {
		t.Fatalf("expire token: %v", err)
	}
	if _, err := store.VerifyEmail(ctx, token); err == nil {
		t.Error("VerifyEmail(expired) = nil, want an error")
	}
}

func TestRegisterRejectsBadInput(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()

	tests := []struct {
		name                         string
		first, last, email, password string
	}{
		{"empty first name", "", "Lovelace", "ada@example.com", "correct-horse-12"},
		{"bad email", "Ada", "Lovelace", "not-an-email", "correct-horse-12"},
		{"weak password", "Ada", "Lovelace", "ada@example.com", "short-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := store.Register(ctx, tt.first, tt.last, tt.email, tt.password); err == nil {
				t.Error("Register() = nil, want a validation error")
			} else if auth.IsConflict(err) {
				t.Errorf("Register() error = %v, want validation not conflict", err)
			}
		})
	}

	var userCount int
	if err := store.Pool().QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&userCount); err != nil {
		if err != pgx.ErrNoRows {
			t.Fatalf("count users: %v", err)
		}
	}
	_ = userCount
	_ = time.Now
}
