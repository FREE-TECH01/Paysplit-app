// Package kyc implements verification-attempt storage, Verification Status
// tracking, and eligibility gating. Raw identifiers and selfies are passed to
// the VerificationProvider port and then discarded; only the masked
// identifier, SHA-256 hash, provider reference, and result are retained.
package kyc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// MaxAttempts bounds retryable action_required attempts before rejection.
const MaxAttempts = 3

// MatchThreshold is the minimum selfie match score for approval.
const MatchThreshold = 90

// Sentinel errors.
var (
	ErrValidation       = errors.New("kyc: validation error")
	ErrTerminalState    = errors.New("kyc: verification is already decided")
	ErrUnknownReference = errors.New("kyc: unknown provider reference")
)

// IsValidation reports whether err is a validation failure.
func IsValidation(err error) bool { return errors.Is(err, ErrValidation) }

// IsTerminal reports whether err blocks further attempts.
func IsTerminal(err error) bool { return errors.Is(err, ErrTerminalState) }

// State is the user's current Verification Status.
type State struct {
	UserID            string
	Status            string
	FailureReason     string
	Attempts          int
	ProviderReference *string
}

// StartInput is one verification attempt. Identifier and SelfieBase64 are
// sensitive and must never be logged or stored.
type StartInput struct {
	IdentifierType string
	Identifier     string
	SelfieBase64   string
}

// Store persists verification attempts and states.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore builds a Store over the given pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Pool exposes the underlying pool for tests.
func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

// MaskIdentifier keeps only the last four digits.
func MaskIdentifier(identifier string) string {
	digits := strings.TrimSpace(identifier)
	if len(digits) <= 4 {
		return "****"
	}
	return "****" + digits[len(digits)-4:]
}

// HashIdentifier returns the hex SHA-256 of the identifier.
func HashIdentifier(identifier string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(identifier)))
	return hex.EncodeToString(sum[:])
}

func validateInput(input StartInput) (idType string, identifier string, err error) {
	idType = strings.ToLower(strings.TrimSpace(input.IdentifierType))
	if idType != string(provider.IdentifierBVN) && idType != string(provider.IdentifierNIN) {
		return "", "", fmt.Errorf("%w: identifier type must be bvn or nin", ErrValidation)
	}
	identifier = strings.TrimSpace(input.Identifier)
	if len(identifier) != 11 {
		return "", "", fmt.Errorf("%w: identifier must be 11 digits", ErrValidation)
	}
	for _, r := range identifier {
		if r < '0' || r > '9' {
			return "", "", fmt.Errorf("%w: identifier must be 11 digits", ErrValidation)
		}
	}
	if strings.TrimSpace(input.SelfieBase64) == "" {
		return "", "", fmt.Errorf("%w: a selfie is required", ErrValidation)
	}
	return idType, identifier, nil
}

// Start validates input, calls the provider, and records only the masked
// identifier, hash, provider reference, and result.
func (s *Store) Start(ctx context.Context, verification provider.VerificationProvider, userID string, input StartInput) (*State, error) {
	idType, identifier, err := validateInput(input)
	if err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("kyc: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var status string
	var attempts int
	err = tx.QueryRow(ctx, `SELECT status, attempts FROM kyc_states WHERE user_id = $1`, userID).Scan(&status, &attempts)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("kyc: read state: %w", err)
	}
	if status == string(provider.VerificationApproved) || status == string(provider.VerificationRejected) {
		return nil, fmt.Errorf("%w", ErrTerminalState)
	}
	if status == string(provider.VerificationActionRequired) && attempts >= MaxAttempts {
		if err := s.markRejected(ctx, tx, userID, "retry attempts exhausted"); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("kyc: commit exhaustion: %w", err)
		}
		return s.GetState(ctx, userID)
	}

	result, err := verification.VerifyIdentity(ctx, provider.VerificationRequest{
		UserID:         userID,
		IdentifierType: provider.IdentifierType(idType),
		Identifier:     identifier,
		SelfieBase64:   strings.TrimSpace(input.SelfieBase64),
	})
	if err != nil {
		if errors.Is(err, provider.ErrProviderUnavailable) {
			return nil, fmt.Errorf("kyc: provider unavailable: %w", err)
		}
		return nil, fmt.Errorf("kyc: verify identity: %w", err)
	}

	outcome := string(result.Status)
	reason := result.Reason
	if outcome == string(provider.VerificationApproved) && result.MatchScore < MatchThreshold {
		outcome = string(provider.VerificationActionRequired)
		if reason == "" {
			reason = "selfie match below threshold"
		}
	}
	if outcome == string(provider.VerificationActionRequired) {
		attempts++
		if attempts >= MaxAttempts {
			outcome = string(provider.VerificationRejected)
			if reason == "" {
				reason = "retry attempts exhausted"
			}
		}
	}

	verificationID, err := newID("kyc_")
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO kyc_verifications
		 (id, user_id, identifier_type, identifier_masked, identifier_hash, provider_reference, status, reason, match_score)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (provider_reference) DO NOTHING`,
		verificationID, userID, idType, MaskIdentifier(identifier), HashIdentifier(identifier),
		result.ProviderReference, outcome, reason, result.MatchScore); err != nil {
		return nil, fmt.Errorf("kyc: record verification: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO kyc_states (user_id, status, failure_reason, attempts, provider_reference)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (user_id) DO UPDATE SET
		   status = EXCLUDED.status,
		   failure_reason = EXCLUDED.failure_reason,
		   attempts = EXCLUDED.attempts,
		   provider_reference = EXCLUDED.provider_reference,
		   updated_at = now()`,
		userID, outcome, reason, attemptsFor(outcome, attempts), result.ProviderReference); err != nil {
		return nil, fmt.Errorf("kyc: record state: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("kyc: commit verification: %w", err)
	}
	return s.GetState(ctx, userID)
}

func attemptsFor(outcome string, attempts int) int {
	if outcome == string(provider.VerificationActionRequired) {
		return attempts
	}
	return attempts
}

func (s *Store) markRejected(ctx context.Context, tx pgx.Tx, userID, reason string) error {
	if _, err := tx.Exec(ctx,
		`INSERT INTO kyc_states (user_id, status, failure_reason, attempts, provider_reference)
		 VALUES ($1, 'rejected', $2, $3, NULL)
		 ON CONFLICT (user_id) DO UPDATE SET
		   status = 'rejected', failure_reason = EXCLUDED.failure_reason,
		   attempts = EXCLUDED.attempts, updated_at = now()`,
		userID, reason, MaxAttempts); err != nil {
		return fmt.Errorf("kyc: mark rejected: %w", err)
	}
	return nil
}

// ApplyWebhook resolves a pending result by provider reference. Duplicate
// deliveries are idempotent.
func (s *Store) ApplyWebhook(ctx context.Context, providerReference string, status provider.VerificationStatus, reason string) (*State, error) {
	if strings.TrimSpace(providerReference) == "" {
		return nil, fmt.Errorf("%w: provider reference is required", ErrValidation)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("kyc: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	err = tx.QueryRow(ctx, `SELECT user_id FROM kyc_verifications WHERE provider_reference = $1`,
		providerReference).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w", ErrUnknownReference)
		}
		return nil, fmt.Errorf("kyc: find verification: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE kyc_verifications SET status = $2, reason = $3 WHERE provider_reference = $1`,
		providerReference, string(status), reason); err != nil {
		return nil, fmt.Errorf("kyc: update verification: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE kyc_states SET status = $2, failure_reason = $3, provider_reference = $1, updated_at = now()
		 WHERE user_id = $4`,
		providerReference, string(status), reason, userID); err != nil {
		return nil, fmt.Errorf("kyc: update state: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("kyc: commit webhook: %w", err)
	}
	return s.GetState(ctx, userID)
}

// GetState returns the user's current Verification Status.
func (s *Store) GetState(ctx context.Context, userID string) (*State, error) {
	state := &State{UserID: userID, Status: string(provider.VerificationNotStarted)}
	err := s.pool.QueryRow(ctx,
		`SELECT status, failure_reason, attempts, provider_reference FROM kyc_states WHERE user_id = $1`,
		userID).Scan(&state.Status, &state.FailureReason, &state.Attempts, &state.ProviderReference)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return state, nil
		}
		return nil, fmt.Errorf("kyc: read state: %w", err)
	}
	return state, nil
}

// IsVerified reports whether the user completed KYC approval.
func (s *Store) IsVerified(ctx context.Context, userID string) (bool, error) {
	state, err := s.GetState(ctx, userID)
	if err != nil {
		return false, err
	}
	return state.Status == string(provider.VerificationApproved), nil
}

func newID(prefix string) (string, error) {
	return newIDRandom(prefix)
}
