package auth_test

import (
	"strings"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
)

func TestPasswordHashIsArgon2idAndVerifies(t *testing.T) {
	hash, err := auth.HashPassword("correct-horse-12")
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Errorf("hash = %q, want $argon2id$ prefix", hash)
	}
	if ok, err := auth.VerifyPassword(hash, "correct-horse-12"); err != nil || !ok {
		t.Errorf("VerifyPassword() = %v, %v; want true, nil", ok, err)
	}
	if ok, err := auth.VerifyPassword(hash, "wrong-password-99"); err != nil || ok {
		t.Errorf("VerifyPassword(wrong) = %v, %v; want false, nil", ok, err)
	}
}

func TestPasswordPolicy(t *testing.T) {
	if err := auth.ValidatePassword("long-enough-123"); err != nil {
		t.Errorf("ValidatePassword(valid) error = %v", err)
	}
	for _, weak := range []string{"short-1", "all-letters-no-digits-here", "123456789012", ""} {
		if err := auth.ValidatePassword(weak); err == nil {
			t.Errorf("ValidatePassword(%q) = nil, want an error", weak)
		}
	}
}

func TestEmailNormalizationAndValidation(t *testing.T) {
	if got := auth.NormalizeEmail("  Foo@Bar.COM "); got != "foo@bar.com" {
		t.Errorf("NormalizeEmail() = %q, want foo@bar.com", got)
	}
	if err := auth.ValidateEmail("user@example.com"); err != nil {
		t.Errorf("ValidateEmail(valid) error = %v", err)
	}
	for _, bad := range []string{"not-an-email", "a@b", "@example.com", "", "user @example.com"} {
		if err := auth.ValidateEmail(bad); err == nil {
			t.Errorf("ValidateEmail(%q) = nil, want an error", bad)
		}
	}
}

func TestTokenHashIsStableSha256Hex(t *testing.T) {
	hashed := auth.HashToken("sometoken")
	if len(hashed) != 64 {
		t.Errorf("len(HashToken()) = %d, want 64 hex chars", len(hashed))
	}
	if auth.HashToken("sometoken") != hashed {
		t.Error("HashToken() is not deterministic")
	}
	if auth.HashToken("othertoken") == hashed {
		t.Error("HashToken() collides for different inputs")
	}
}

func TestAccessTokenRoundTrip(t *testing.T) {
	secret := "test-secret-that-is-long-enough-1234"
	token, err := auth.MintAccessToken(secret, "usr_123", "ses_456", "user@example.com", 15*time.Minute)
	if err != nil {
		t.Fatalf("MintAccessToken() error = %v", err)
	}
	claims, err := auth.ParseAccessToken(secret, token)
	if err != nil {
		t.Fatalf("ParseAccessToken() error = %v", err)
	}
	if claims.Subject != "usr_123" || claims.SessionID != "ses_456" {
		t.Errorf("claims = %+v, want user usr_123 session ses_456", claims)
	}
}

func TestAccessTokenRejectsTamperingExpiryAndWrongSecret(t *testing.T) {
	secret := "test-secret-that-is-long-enough-1234"
	token, err := auth.MintAccessToken(secret, "usr_123", "ses_456", "", 15*time.Minute)
	if err != nil {
		t.Fatalf("MintAccessToken() error = %v", err)
	}

	if _, err := auth.ParseAccessToken(secret, token+"tampered"); err == nil {
		t.Error("ParseAccessToken(tampered) = nil, want an error")
	}
	if _, err := auth.ParseAccessToken("a-different-secret-value-000000", token); err == nil {
		t.Error("ParseAccessToken(wrong secret) = nil, want an error")
	}

	expired, err := auth.MintAccessToken(secret, "usr_123", "ses_456", "", -time.Minute)
	if err != nil {
		t.Fatalf("MintAccessToken() error = %v", err)
	}
	if _, err := auth.ParseAccessToken(secret, expired); err == nil {
		t.Error("ParseAccessToken(expired) = nil, want an error")
	}
}
