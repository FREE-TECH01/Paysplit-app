// Package auth implements account registration, email verification, and
// session authentication backed by PostgreSQL.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
)

// Sentinel errors. Use IsConflict, IsNotFound, and IsInvalidCredentials to
// classify them without depending on messages.
var (
	ErrConflict           = errors.New("auth: conflict")
	ErrNotFound           = errors.New("auth: not found")
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrInvalidToken       = errors.New("auth: invalid or expired token")
	ErrTokenReuse         = errors.New("auth: refresh token reuse detected")
	ErrAlreadyVerified    = errors.New("auth: email already verified")
	ErrValidation         = errors.New("auth: validation error")
)

// IsConflict reports whether err is a uniqueness conflict.
func IsConflict(err error) bool { return errors.Is(err, ErrConflict) }

// IsNotFound reports whether err is a missing record.
func IsNotFound(err error) bool { return errors.Is(err, ErrNotFound) }

// IsInvalidCredentials reports whether err is a login failure.
func IsInvalidCredentials(err error) bool { return errors.Is(err, ErrInvalidCredentials) }

// IsInvalidToken reports whether err is a bad or expired token.
func IsInvalidToken(err error) bool { return errors.Is(err, ErrInvalidToken) }

// IsTokenReuse reports whether err is refresh-token replay.
func IsTokenReuse(err error) bool { return errors.Is(err, ErrTokenReuse) }

// IsValidation reports whether err is a validation failure.
func IsValidation(err error) bool { return errors.Is(err, ErrValidation) }

// User is the authenticated account owner.
type User struct {
	ID              string
	FirstName       string
	LastName        string
	Email           string
	Role            string
	PasswordHash    string
	EmailVerifiedAt *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Session is one login session. Only the refresh-token hash is persisted.
type Session struct {
	ID         string
	UserID     string
	ExpiresAt  time.Time
	RevokedAt  *time.Time
	CreatedAt  time.Time
	LastUsedAt time.Time
}

// Store persists users, tokens, sessions, outbox rows, and security alerts.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore builds a Store over the given pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Pool exposes the underlying pool for tests and transaction-scoped callers.
func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

func newID(prefix string) (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("auth: generate id: %w", err)
	}
	return prefix + hex.EncodeToString(buf[:]), nil
}

func validateName(field, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || len(trimmed) > 100 {
		return "", fmt.Errorf("%w: %s must be between 1 and 100 characters", ErrValidation, field)
	}
	return trimmed, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// Register creates exactly one User with a lowercased unique email and an
// Argon2id password hash, and queues the verification email in the outbox in
// the same transaction. It returns the User and the raw verification token.
func (s *Store) Register(ctx context.Context, firstName, lastName, email, password string) (*User, string, error) {
	first, err := validateName("first_name", firstName)
	if err != nil {
		return nil, "", err
	}
	last, err := validateName("last_name", lastName)
	if err != nil {
		return nil, "", err
	}
	normalized := NormalizeEmail(email)
	if err := ValidateEmail(normalized); err != nil {
		return nil, "", fmt.Errorf("%w: %s", ErrValidation, err)
	}
	if err := ValidatePassword(password); err != nil {
		return nil, "", fmt.Errorf("%w: %s", ErrValidation, err)
	}

	hash, err := HashPassword(password)
	if err != nil {
		return nil, "", err
	}
	userID, err := newID("usr_")
	if err != nil {
		return nil, "", err
	}
	token, err := NewOpaqueToken(VerificationTokenBytes)
	if err != nil {
		return nil, "", err
	}
	tokenID, err := newID("evt_")
	if err != nil {
		return nil, "", err
	}
	outboxID, err := newID("obx_")
	if err != nil {
		return nil, "", err
	}
	payload, err := json.Marshal(map[string]string{
		"user_id": userID,
		"email":   normalized,
		"token":   token,
	})
	if err != nil {
		return nil, "", fmt.Errorf("auth: encode outbox payload: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("auth: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	user := &User{ID: userID, FirstName: first, LastName: last, Email: normalized, Role: RoleUser, PasswordHash: hash}
	err = tx.QueryRow(ctx,
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
   VALUES ($1, $2, $3, $4, $5)
   RETURNING email_verified_at, created_at, updated_at`,
		userID, first, last, normalized, hash).Scan(&user.EmailVerifiedAt, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, "", fmt.Errorf("%w: email is already registered", ErrConflict)
		}
		return nil, "", fmt.Errorf("auth: insert user: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO email_verification_tokens (id, user_id, token_hash, expires_at)
   VALUES ($1, $2, $3, now() + interval '24 hours')`,
		tokenID, userID, HashToken(token)); err != nil {
		return nil, "", fmt.Errorf("auth: insert verification token: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO outbox (id, type, recipient, payload) VALUES ($1, 'email_verification', $2, $3)`,
		outboxID, normalized, string(payload)); err != nil {
		return nil, "", fmt.Errorf("auth: queue verification email: %w", err)
	}
	// The matrix's welcome/verify notice, written in the registration
	// transaction so the account and its email commit together (spec §13).
	if err := notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey: notifications.EventWelcome, UserID: userID,
		Title:        "Welcome to PaySplit",
		Body:         "Welcome! Verify your email address to activate your account and start splitting your salary. Verification token: " + token,
		OccurrenceID: userID,
	}); err != nil {
		return nil, "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, "", fmt.Errorf("auth: commit registration: %w", err)
	}
	return user, token, nil
}

// VerifyEmail consumes a verification token and marks the User verified.
// Tokens are single-use: reuse, unknown, or expired tokens fail.
func (s *Store) VerifyEmail(ctx context.Context, token string) (*User, error) {
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("%w: verification token is required", ErrInvalidToken)
	}
	digest := HashToken(token)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("auth: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var tokenID, userID string
	err = tx.QueryRow(ctx,
		`UPDATE email_verification_tokens SET used_at = now()
   WHERE token_hash = $1 AND used_at IS NULL AND superseded_at IS NULL AND expires_at > now()
   RETURNING id, user_id`, digest).Scan(&tokenID, &userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: verification token is invalid or expired", ErrInvalidToken)
		}
		return nil, fmt.Errorf("auth: consume verification token: %w", err)
	}

	user := &User{}
	err = tx.QueryRow(ctx,
		`UPDATE users SET email_verified_at = coalesce(email_verified_at, now()), updated_at = now()
   WHERE id = $1
   RETURNING id, first_name, last_name, email, role, password_hash, email_verified_at, created_at, updated_at`,
		userID).Scan(&user.ID, &user.FirstName, &user.LastName, &user.Email, &user.Role,
		&user.PasswordHash, &user.EmailVerifiedAt, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("auth: mark user verified: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("auth: commit verification: %w", err)
	}
	return user, nil
}

// ResendVerification expires outstanding tokens, issues a fresh one, and
// queues a new verification email in the same transaction.
func (s *Store) ResendVerification(ctx context.Context, email string) (string, error) {
	normalized := NormalizeEmail(email)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("auth: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	var verifiedAt *time.Time
	err = tx.QueryRow(ctx, `SELECT id, email_verified_at FROM users WHERE email = $1`, normalized).Scan(&userID, &verifiedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", fmt.Errorf("%w: user not found", ErrNotFound)
		}
		return "", fmt.Errorf("auth: find user: %w", err)
	}
	if verifiedAt != nil {
		return "", fmt.Errorf("%w", ErrAlreadyVerified)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE email_verification_tokens SET superseded_at = now() WHERE user_id = $1 AND used_at IS NULL AND superseded_at IS NULL`, userID); err != nil {
		return "", fmt.Errorf("auth: expire old tokens: %w", err)
	}

	token, err := NewOpaqueToken(VerificationTokenBytes)
	if err != nil {
		return "", err
	}
	tokenID, err := newID("evt_")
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
		`INSERT INTO email_verification_tokens (id, user_id, token_hash, expires_at)
   VALUES ($1, $2, $3, now() + interval '24 hours')`,
		tokenID, userID, HashToken(token)); err != nil {
		return "", fmt.Errorf("auth: insert verification token: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO outbox (id, type, recipient, payload) VALUES ($1, 'email_verification', $2, $3)`,
		outboxID, normalized, string(payload)); err != nil {
		return "", fmt.Errorf("auth: queue verification email: %w", err)
	}
	// A resend is a new occurrence (the fresh token), so it is not swallowed
	// by the earlier welcome row's deduplication (story 98).
	if err := notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey: notifications.EventWelcome, UserID: userID,
		Title:        "Verify your email",
		Body:         "Verify your email address to activate your PaySplit account. Verification token: " + token,
		OccurrenceID: tokenID,
	}); err != nil {
		return "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("auth: commit resend: %w", err)
	}
	return token, nil
}

// Login verifies credentials and opens a session, returning the session and
// the raw refresh token (stored only as a hash).
func (s *Store) Login(ctx context.Context, email, password string) (*Session, *User, string, error) {
	normalized := NormalizeEmail(email)

	user := &User{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, first_name, last_name, email, role, password_hash, email_verified_at, created_at, updated_at
   FROM users WHERE email = $1`, normalized).Scan(
		&user.ID, &user.FirstName, &user.LastName, &user.Email, &user.Role,
		&user.PasswordHash, &user.EmailVerifiedAt, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, "", fmt.Errorf("%w", ErrInvalidCredentials)
		}
		return nil, nil, "", fmt.Errorf("auth: find user: %w", err)
	}

	ok, err := VerifyPassword(user.PasswordHash, password)
	if err != nil || !ok {
		return nil, nil, "", fmt.Errorf("%w", ErrInvalidCredentials)
	}

	raw, err := NewOpaqueToken(RefreshTokenBytes)
	if err != nil {
		return nil, nil, "", err
	}
	sessionID, err := newID("ses_")
	if err != nil {
		return nil, nil, "", err
	}

	session := &Session{ID: sessionID, UserID: user.ID}
	tx, txErr := s.pool.Begin(ctx)
	if txErr != nil {
		return nil, nil, "", fmt.Errorf("auth: begin transaction: %w", txErr)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx,
		`INSERT INTO sessions (id, user_id, refresh_token_hash, expires_at)
   VALUES ($1, $2, $3, now() + interval '30 days')
   RETURNING expires_at, created_at, last_used_at`,
		sessionID, user.ID, HashToken(raw)).Scan(&session.ExpiresAt, &session.CreatedAt, &session.LastUsedAt)
	if err != nil {
		return nil, nil, "", fmt.Errorf("auth: create session: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO session_refresh_token_history (session_id, token_hash) VALUES ($1, $2)`,
		sessionID, HashToken(raw)); err != nil {
		return nil, nil, "", fmt.Errorf("auth: record refresh token: %w", err)
	}
	// The event matrix's New login / security alert row, written through the
	// outbox in the session's transaction (spec §13). The session is the
	// occurrence: a second login is a new alert, a redelivered one is not.
	if err := notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey: notifications.EventSecurityAlert, UserID: user.ID,
		Title: "New login", Body: "A new session started on your account. If this was not you, change your password.",
		OccurrenceID: sessionID,
	}); err != nil {
		return nil, nil, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, "", fmt.Errorf("auth: commit session: %w", err)
	}
	return session, user, raw, nil
}

// Refresh rotates the refresh token. Replaying an already-rotated token
// revokes the session and records a security alert.
func (s *Store) Refresh(ctx context.Context, rawToken string) (*Session, string, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, "", fmt.Errorf("%w: refresh token is required", ErrInvalidToken)
	}
	digest := HashToken(rawToken)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("auth: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	session := &Session{}
	err = tx.QueryRow(ctx,
		`SELECT id, user_id, expires_at, revoked_at, created_at, last_used_at
   FROM sessions WHERE refresh_token_hash = $1`, digest).Scan(
		&session.ID, &session.UserID, &session.ExpiresAt, &session.RevokedAt, &session.CreatedAt, &session.LastUsedAt)
	if err == nil {
		if session.RevokedAt != nil || !time.Now().Before(session.ExpiresAt) {
			return nil, "", fmt.Errorf("%w: session is no longer active", ErrInvalidToken)
		}
		next, err := NewOpaqueToken(RefreshTokenBytes)
		if err != nil {
			return nil, "", err
		}
		err = tx.QueryRow(ctx,
			`UPDATE sessions
    SET
        refresh_token_hash = $2,
        expires_at = now() + interval '30 days',
        last_used_at = now()
    WHERE id = $1
    RETURNING expires_at, last_used_at`,
			session.ID, HashToken(next)).Scan(&session.ExpiresAt, &session.LastUsedAt)
		if err != nil {
			return nil, "", fmt.Errorf("auth: rotate refresh token: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO session_refresh_token_history (session_id, token_hash) VALUES ($1, $2)
			 ON CONFLICT DO NOTHING`,
			session.ID, HashToken(next)); err != nil {
			return nil, "", fmt.Errorf("auth: record refresh token: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, "", fmt.Errorf("auth: commit refresh: %w", err)
		}
		return session, next, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, "", fmt.Errorf("auth: find session: %w", err)
	}

	// Not the current token: it may be a replayed (rotated) token.
	var sessionID, userID string
	var alreadyRevoked *time.Time
	err = tx.QueryRow(ctx,
		`SELECT s.id, s.user_id, s.revoked_at FROM sessions s
 JOIN session_refresh_token_history h ON h.session_id = s.id
   WHERE h.token_hash = $1`, digest).Scan(&sessionID, &userID, &alreadyRevoked)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", fmt.Errorf("%w: refresh token is invalid", ErrInvalidToken)
		}
		return nil, "", fmt.Errorf("auth: find rotated session: %w", err)
	}

	if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE id = $1`, sessionID); err != nil {
		return nil, "", fmt.Errorf("auth: revoke compromised session: %w", err)
	}
	alertID, err := newID("sal_")
	if err != nil {
		return nil, "", err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO security_alerts (id, user_id, type, detail) VALUES ($1, $2, 'refresh_token_reuse', $3)`,
		alertID, userID, "a rotated refresh token was replayed; the session was revoked"); err != nil {
		return nil, "", fmt.Errorf("auth: record security alert: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, "", fmt.Errorf("auth: commit revocation: %w", err)
	}
	return nil, "", fmt.Errorf("%w: session was revoked", ErrTokenReuse)
}

// CleanupSessions removes sessions whose refresh window has expired and
// returns how many it removed. The daily lifecycle job calls it; expired
// sessions are refused even between cleanups.
func (s *Store) CleanupSessions(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now()`)
	if err != nil {
		return 0, fmt.Errorf("auth: cleanup sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Logout revokes the session. It is idempotent.
func (s *Store) Logout(ctx context.Context, sessionID string) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE sessions SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, sessionID); err != nil {
		return fmt.Errorf("auth: revoke session: %w", err)
	}
	return nil
}

// GetUserByID returns the user or ErrNotFound.
func (s *Store) GetUserByID(ctx context.Context, userID string) (*User, error) {
	user := &User{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, first_name, last_name, email, role, password_hash, email_verified_at, created_at, updated_at
   FROM users WHERE id = $1`, userID).Scan(
		&user.ID, &user.FirstName, &user.LastName, &user.Email, &user.Role,
		&user.PasswordHash, &user.EmailVerifiedAt, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: user not found", ErrNotFound)
		}
		return nil, fmt.Errorf("auth: find user: %w", err)
	}
	return user, nil
}

// UpdateProfile changes the user's first and last name.
func (s *Store) UpdateProfile(ctx context.Context, userID, firstName, lastName string) (*User, error) {
	first, err := validateName("first_name", firstName)
	if err != nil {
		return nil, err
	}
	last, err := validateName("last_name", lastName)
	if err != nil {
		return nil, err
	}
	user := &User{}
	err = s.pool.QueryRow(ctx,
		`UPDATE users SET first_name = $2, last_name = $3, updated_at = now() WHERE id = $1
   RETURNING id, first_name, last_name, email, role, password_hash, email_verified_at, created_at, updated_at`,
		userID, first, last).Scan(
		&user.ID, &user.FirstName, &user.LastName, &user.Email, &user.Role,
		&user.PasswordHash, &user.EmailVerifiedAt, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: user not found", ErrNotFound)
		}
		return nil, fmt.Errorf("auth: update profile: %w", err)
	}
	return user, nil
}

// FindSession returns an active session by ID, or ErrInvalidToken when the
// session is missing, revoked, or expired.
func (s *Store) FindSession(ctx context.Context, sessionID string) (*Session, error) {
	session := &Session{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, user_id, expires_at, revoked_at, created_at, last_used_at
   FROM sessions WHERE id = $1`, sessionID).Scan(
		&session.ID, &session.UserID, &session.ExpiresAt, &session.RevokedAt, &session.CreatedAt, &session.LastUsedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: session not found", ErrInvalidToken)
		}
		return nil, fmt.Errorf("auth: find session: %w", err)
	}
	if session.RevokedAt != nil || !time.Now().Before(session.ExpiresAt) {
		return nil, fmt.Errorf("%w: session is no longer active", ErrInvalidToken)
	}
	return session, nil
}
