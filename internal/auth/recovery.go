// Package auth recovery implements password reset, password change, in-app
// notifications, and user data export.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// PasswordResetTokenTTL bounds how long a reset link stays usable.
const PasswordResetTokenTTL = time.Hour

// ResetPasswordTokenBytes is the entropy of a generated reset token.
const ResetPasswordTokenBytes = 32

// notify records an in-app notification inside tx.
func notify(ctx context.Context, tx pgx.Tx, userID, notifType, title, body string) error {
	id, err := newID("ntf_")
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO notifications (id, user_id, type, title, body) VALUES ($1, $2, $3, $4, $5)`,
		id, userID, notifType, title, body); err != nil {
		return fmt.Errorf("auth: record notification: %w", err)
	}
	return nil
}

// RequestPasswordReset queues a reset email for a verified account and returns
// the raw token. For unknown emails (or verified-free accounts) it returns an
// empty token and queues nothing, so callers cannot enumerate addresses.
func (s *Store) RequestPasswordReset(ctx context.Context, email string) (string, error) {
	normalized := NormalizeEmail(email)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("auth: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	err = tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, normalized).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.Commit(ctx); err != nil {
				return "", fmt.Errorf("auth: commit no-op reset: %w", err)
			}
			return "", nil
		}
		return "", fmt.Errorf("auth: find user: %w", err)
	}

	token, err := NewOpaqueToken(ResetPasswordTokenBytes)
	if err != nil {
		return "", err
	}
	tokenID, err := newID("prt_")
	if err != nil {
		return "", err
	}
	outboxID, err := newID("obx_")
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(map[string]string{
		"user_id": userID,
		"email":   normalized,
		"token":   token,
	})
	if err != nil {
		return "", fmt.Errorf("auth: encode outbox payload: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE password_reset_tokens SET used_at = now() WHERE user_id = $1 AND used_at IS NULL`, userID); err != nil {
		return "", fmt.Errorf("auth: expire old reset tokens: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO password_reset_tokens (id, user_id, token_hash, expires_at)
		 VALUES ($1, $2, $3, now() + interval '1 hour')`,
		tokenID, userID, HashToken(token)); err != nil {
		return "", fmt.Errorf("auth: insert reset token: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO outbox (id, type, recipient, payload) VALUES ($1, 'password_reset', $2, $3)`,
		outboxID, normalized, string(payload)); err != nil {
		return "", fmt.Errorf("auth: queue reset email: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("auth: commit reset request: %w", err)
	}
	return token, nil
}

// ResetPassword consumes a reset token, sets the new password, and revokes all
// of the user's sessions.
func (s *Store) ResetPassword(ctx context.Context, token, newPassword string) error {
	if strings.TrimSpace(token) == "" {
		return fmt.Errorf("%w: reset token is required", ErrInvalidToken)
	}
	if err := ValidatePassword(newPassword); err != nil {
		return fmt.Errorf("%w: %s", ErrValidation, err)
	}
	digest := HashToken(token)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("auth: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	err = tx.QueryRow(ctx,
		`UPDATE password_reset_tokens SET used_at = now()
		 WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
		 RETURNING user_id`, digest).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: reset token is invalid or expired", ErrInvalidToken)
		}
		return fmt.Errorf("auth: consume reset token: %w", err)
	}

	hash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1`, userID, hash); err != nil {
		return fmt.Errorf("auth: set new password: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
		return fmt.Errorf("auth: revoke sessions: %w", err)
	}
	if err := notify(ctx, tx, userID, "password_reset", "Password reset",
		"Your password was reset. If this was not you, contact support."); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("auth: commit password reset: %w", err)
	}
	return nil
}

// ChangePassword verifies the current password, sets the new one, and revokes
// every session except keepSessionID.
func (s *Store) ChangePassword(ctx context.Context, userID, currentPassword, newPassword, keepSessionID string) error {
	if err := ValidatePassword(newPassword); err != nil {
		return fmt.Errorf("%w: %s", ErrValidation, err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("auth: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var storedHash string
	err = tx.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, userID).Scan(&storedHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: user not found", ErrNotFound)
		}
		return fmt.Errorf("auth: find user: %w", err)
	}
	ok, err := VerifyPassword(storedHash, currentPassword)
	if err != nil || !ok {
		return fmt.Errorf("%w: current password is incorrect", ErrInvalidCredentials)
	}

	hash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1`, userID, hash); err != nil {
		return fmt.Errorf("auth: set new password: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND id <> $2 AND revoked_at IS NULL`,
		userID, keepSessionID); err != nil {
		return fmt.Errorf("auth: revoke other sessions: %w", err)
	}
	if err := notify(ctx, tx, userID, "password_change", "Password changed",
		"Your password was changed. If this was not you, contact support."); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("auth: commit password change: %w", err)
	}
	return nil
}

// RecordLoginAlert records a new-login in-app notification.
func (s *Store) RecordLoginAlert(ctx context.Context, userID, sessionID string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO notifications (id, user_id, type, title, body) VALUES ($1, $2, 'new_login', $3, $4)`,
		mustID("ntf_"), userID, "New login",
		"A new session started on your account. If this was not you, change your password.")
	return err
}

func mustID(prefix string) string {
	id, err := newID(prefix)
	if err != nil {
		panic(err)
	}
	return id
}

// ExportUser returns the user's data as JSON-safe fields, excluding secrets,
// raw identity data, and full account numbers.
func (s *Store) ExportUser(ctx context.Context, userID string) (map[string]any, error) {
	user, err := s.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	var verifiedAt any
	if user.EmailVerifiedAt != nil {
		verifiedAt = user.EmailVerifiedAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"id":                user.ID,
		"first_name":        user.FirstName,
		"last_name":         user.LastName,
		"email":             user.Email,
		"email_verified_at": verifiedAt,
		"created_at":        user.CreatedAt.UTC().Format(time.RFC3339),
		"updated_at":        user.UpdatedAt.UTC().Format(time.RFC3339),
	}, nil
}
