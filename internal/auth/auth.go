// Package auth holds the credential and token primitives for account
// authentication: Argon2id password hashing, email normalization, SHA-256
// token hashing, and short-lived JWT access tokens.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/argon2"
)

// AccessTokenTTL is the lifetime of a login access token.
const AccessTokenTTL = 15 * time.Minute

// RefreshTokenTTL is the lifetime of a login refresh token.
const RefreshTokenTTL = 30 * 24 * time.Hour

// VerificationTokenTTL is the lifetime of an email verification token.
const VerificationTokenTTL = 24 * time.Hour

// RefreshTokenBytes is the entropy of a generated refresh token.
const RefreshTokenBytes = 32

// VerificationTokenBytes is the entropy of a generated verification token.
const VerificationTokenBytes = 32

// PasswordPolicy bounds enforced at registration and password change.
const (
	MinPasswordLength = 12
	MaxPasswordLength = 128
)

var (
	argonTime    uint32 = 2
	argonMemory  uint32 = 19 * 1024
	argonThreads uint8  = 1
	argonKeyLen  uint32 = 32
	argonSaltLen        = 16
)

// ValidatePassword enforces the minimum password policy: length bounds plus at
// least one letter and one digit.
func ValidatePassword(password string) error {
	if len(password) < MinPasswordLength || len(password) > MaxPasswordLength {
		return fmt.Errorf("auth: password must be between %d and %d characters", MinPasswordLength, MaxPasswordLength)
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			hasLetter = true
		case r >= '0' && r <= '9':
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return fmt.Errorf("auth: password must contain at least one letter and one digit")
	}
	return nil
}

// HashPassword hashes a password with Argon2id and a random salt.
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: generate salt: %w", err)
	}
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash)), nil
}

// VerifyPassword reports whether the password matches the stored hash.
func VerifyPassword(encodedHash, password string) (bool, error) {
	salt, expected, params, err := decodeHash(encodedHash)
	if err != nil {
		return false, err
	}
	computed := argon2.IDKey([]byte(password), salt, params.time, params.memory, params.threads, uint32(len(expected)))
	if len(computed) != len(expected) {
		return false, nil
	}
	return subtle.ConstantTimeCompare(computed, expected) == 1, nil
}

type argonParams struct {
	time    uint32
	memory  uint32
	threads uint8
}

func decodeHash(encoded string) (salt, hash []byte, params argonParams, err error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		err = fmt.Errorf("auth: unsupported password hash format")
		return
	}
	var memory, time uint32
	var threads uint8
	if _, err = fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		err = fmt.Errorf("auth: malformed password hash parameters: %w", err)
		return
	}
	params = argonParams{time: time, memory: memory, threads: threads}
	if salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil {
		err = fmt.Errorf("auth: malformed password hash salt: %w", err)
		return
	}
	if hash, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil {
		err = fmt.Errorf("auth: malformed password hash digest: %w", err)
		return
	}
	return salt, hash, params, nil
}

// NormalizeEmail lowercases and trims an email address.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ValidateEmail checks the normalized address parses and has a plausible shape.
func ValidateEmail(email string) error {
	normalized := NormalizeEmail(email)
	if len(normalized) < 3 || len(normalized) > 254 || strings.Contains(normalized, " ") {
		return fmt.Errorf("auth: email address is invalid")
	}
	parsed, err := mail.ParseAddress(normalized)
	if err != nil || parsed.Address != normalized {
		return fmt.Errorf("auth: email address is invalid")
	}
	if parts := strings.Split(normalized, "@"); len(parts) != 2 || !strings.Contains(parts[1], ".") {
		return fmt.Errorf("auth: email address is invalid")
	}
	return nil
}

// HashToken returns the hex SHA-256 of a token. Only this digest is stored.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewOpaqueToken generates a URL-safe random token of the given byte length.
func NewOpaqueToken(nbytes int) (string, error) {
	buf := make([]byte, nbytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("auth: generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// Account roles. Admin access comes only from the seeded admin account, never
// from self-signup (spec §14).
const (
	RoleUser  = "user"
	RoleAdmin = "admin"
)

// AccessClaims are the JWT claims for a short-lived access token.
type AccessClaims struct {
	jwt.RegisteredClaims
	SessionID string `json:"sid"`
	Role      string `json:"role,omitempty"`
}

// MintAccessToken issues a signed JWT for a User session.
func MintAccessToken(secret, userID, sessionID string, ttl time.Duration) (string, error) {
	return MintAccessTokenForRole(secret, userID, sessionID, RoleUser, ttl)
}

// MintAccessTokenForRole issues a signed JWT bound to an account role, so a
// User token cannot be used on admin routes and an admin token cannot be used
// on User routes.
func MintAccessTokenForRole(secret, userID, sessionID, role string, ttl time.Duration) (string, error) {
	if role == "" {
		role = RoleUser
	}
	now := time.Now()
	claims := AccessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
		SessionID: sessionID,
		Role:      role,
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("auth: sign access token: %w", err)
	}
	return signed, nil
}

// ParseAccessToken verifies the signature and expiry and returns the claims.
func ParseAccessToken(secret, token string) (*AccessClaims, error) {
	parsed, err := jwt.ParseWithClaims(token, &AccessClaims{}, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("auth: unexpected signing method")
		}
		return []byte(secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil {
		return nil, fmt.Errorf("auth: invalid access token: %w", err)
	}
	claims, ok := parsed.Claims.(*AccessClaims)
	if !ok || !parsed.Valid {
		return nil, fmt.Errorf("auth: invalid access token")
	}
	if claims.Subject == "" || claims.SessionID == "" {
		return nil, fmt.Errorf("auth: invalid access token")
	}
	if claims.Role == "" {
		// Tokens minted before roles existed are User tokens.
		claims.Role = RoleUser
	}
	return claims, nil
}
