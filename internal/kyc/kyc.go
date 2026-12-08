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

	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// MaxAttempts bounds retryable action_required attempts before rejection.
const MaxAttempts = 3

// DefaultMatchThreshold is the minimum selfie match score for approval when the
// deployment configures no override.
const DefaultMatchThreshold = 90

// Sentinel errors.
var (
	ErrValidation       = errors.New("kyc: validation error")
	ErrTerminalState    = errors.New("kyc: verification is already decided")
	ErrPendingState     = errors.New("kyc: a verification attempt is already in progress")
	ErrStaleReference   = errors.New("kyc: provider reference does not match the current attempt")
	ErrUnknownReference = errors.New("kyc: unknown provider reference")
)

// IsValidation reports whether err is a validation failure.
func IsValidation(err error) bool { return errors.Is(err, ErrValidation) }

// IsTerminal reports whether err blocks further attempts.
func IsTerminal(err error) bool { return errors.Is(err, ErrTerminalState) }

// IsPending reports whether err means an attempt is already awaiting a decision.
func IsPending(err error) bool { return errors.Is(err, ErrPendingState) }

// IsStale reports whether an event belongs to a superseded attempt.
func IsStale(err error) bool { return errors.Is(err, ErrStaleReference) }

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
	pool           *pgxpool.Pool
	matchThreshold int
}

// NewStore builds a Store over the given pool. A matchThreshold of zero or less
// falls back to DefaultMatchThreshold.
func NewStore(pool *pgxpool.Pool, matchThreshold int) *Store {
	if matchThreshold <= 0 {
		matchThreshold = DefaultMatchThreshold
	}
	return &Store{pool: pool, matchThreshold: matchThreshold}
}

// Pool exposes the underlying pool for tests.
func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

// MatchThreshold reports the score an approved result must reach to be accepted.
func (s *Store) MatchThreshold() int {
	return s.matchThreshold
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

// isProviderResult reports whether status is a value a provider may report. The
// remaining Verification Status values describe the user's persisted lifecycle
// and must never arrive from a provider.
func isProviderResult(status provider.VerificationStatus) bool {
	switch status {
	case provider.VerificationApproved,
		provider.VerificationActionRequired,
		provider.VerificationRejected,
		provider.VerificationPendingReview:
		return true
	}
	return false
}

// isTerminal reports whether status admits no further attempts.
func isTerminal(status string) bool {
	return status == string(provider.VerificationApproved) || status == string(provider.VerificationRejected)
}

// isAwaiting reports whether status is awaiting a decision that must not be
// replaced by a fresh attempt.
func isAwaiting(status string) bool {
	return status == string(provider.VerificationPendingReview) || status == string(provider.VerificationInProgress)
}

// decideApproval is the rule an approval rests on, and the synchronous answer
// and the asynchronous callback are both held to it. Approval needs an identity
// the provider resolved AND a selfie match at or above the threshold: a match
// score with no identity behind it proves nothing, and neither does a verdict
// the provider sent with no evidence behind it, which is what a callback can
// carry. Both shortfalls are retryable, which is what lets the User correct the
// identifier instead of being rejected outright (spec section 5).
func (s *Store) decideApproval(status provider.VerificationStatus, reason string, identityFound bool, matchScore int) (provider.VerificationStatus, string) {
	if status != provider.VerificationApproved {
		return status, reason
	}
	if !identityFound {
		if reason == "" {
			reason = "identity not found"
		}
		return provider.VerificationActionRequired, reason
	}
	if matchScore < s.matchThreshold {
		if reason == "" {
			reason = "selfie match below threshold"
		}
		return provider.VerificationActionRequired, reason
	}
	return status, reason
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
// identifier, hash, provider reference, and result. The provider call runs
// outside any transaction so a slow provider never holds a pool connection and
// a callback for the new attempt is never blocked by an uncommitted row.
func (s *Store) Start(ctx context.Context, verification provider.VerificationProvider, userID string, input StartInput) (*State, error) {
	idType, identifier, err := validateInput(input)
	if err != nil {
		return nil, err
	}
	if verification == nil {
		return nil, fmt.Errorf("kyc: a VerificationProvider is required")
	}

	status, _, err := s.loadState(ctx, userID)
	if err != nil {
		return nil, err
	}
	if isTerminal(status) {
		return nil, fmt.Errorf("%w", ErrTerminalState)
	}
	if isAwaiting(status) {
		return nil, fmt.Errorf("%w", ErrPendingState)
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
	if !isProviderResult(result.Status) {
		return nil, fmt.Errorf("%w: provider returned an unknown status %q", ErrValidation, result.Status)
	}

	outcome, reason := s.decideApproval(result.Status, result.Reason, result.IdentityFound, result.MatchScore)

	state, err := s.record(ctx, userID, idType, identifier, result.ProviderReference, outcome, reason, result.MatchScore)
	if err != nil {
		return nil, err
	}
	return state, nil
}

// record writes one attempt and its resulting state in a single transaction,
// re-checking the state under a row lock so concurrent attempts cannot silently
// exceed MaxAttempts.
func (s *Store) record(ctx context.Context, userID, idType, identifier, reference string, outcome provider.VerificationStatus, reason string, matchScore int) (*State, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("kyc: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var status string
	var attempts int
	err = tx.QueryRow(ctx,
		`SELECT status, attempts FROM kyc_states WHERE user_id = $1 FOR UPDATE`, userID).Scan(&status, &attempts)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("kyc: read state: %w", err)
	}
	if isTerminal(status) {
		return nil, fmt.Errorf("%w", ErrTerminalState)
	}
	if isAwaiting(status) {
		return nil, fmt.Errorf("%w", ErrPendingState)
	}
	if outcome == provider.VerificationActionRequired {
		attempts++
		if attempts >= MaxAttempts {
			outcome = provider.VerificationRejected
			if reason == "" {
				reason = "retry attempts exhausted"
			}
		}
	}

	verificationID, err := newID("kyc_")
	if err != nil {
		return nil, err
	}
	// A repeated provider reference means the same attempt was retried; keep the
	// latest result on its row rather than dropping it and leaving the state
	// pointing at a stale outcome.
	if _, err := tx.Exec(ctx,
		`INSERT INTO kyc_verifications
		 (id, user_id, identifier_type, identifier_masked, identifier_hash, provider_reference, status, reason, match_score)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (provider_reference) DO UPDATE SET
		   status = EXCLUDED.status,
		   reason = EXCLUDED.reason,
		   match_score = EXCLUDED.match_score`,
		verificationID, userID, idType, MaskIdentifier(identifier), HashIdentifier(identifier),
		reference, string(outcome), reason, matchScore); err != nil {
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
		userID, string(outcome), reason, attempts, reference); err != nil {
		return nil, fmt.Errorf("kyc: record state: %w", err)
	}

	if err := notifyVerificationResult(ctx, tx, userID, reference, verificationID, string(outcome)); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("kyc: commit verification: %w", err)
	}
	return s.GetState(ctx, userID)
}

// notifyVerificationResult writes the matrix's verification-result notice in
// the caller's transaction (spec §13). Only a decided outcome notifies; an
// attempt still awaiting action is not a result. The provider reference is
// the occurrence, so a retried attempt never notifies twice (story 98).
func notifyVerificationResult(ctx context.Context, tx pgx.Tx, userID, reference, fallback, outcome string) error {
	if outcome != string(provider.VerificationApproved) && outcome != string(provider.VerificationRejected) {
		return nil
	}
	occurrence := reference
	if occurrence == "" {
		occurrence = fallback
	}
	title := "Verification approved"
	body := "Your identity verification was approved. You can now receive salary and run splits."
	if outcome == string(provider.VerificationRejected) {
		title = "Verification rejected"
		body = "Your identity verification was not approved. You can try again with corrected details."
	}
	return notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey: notifications.EventVerificationResult, UserID: userID,
		Title: title, Body: body,
		OccurrenceID: occurrence + ":" + outcome,
	})
}

// loadState reads the user's current status without opening a transaction.
func (s *Store) loadState(ctx context.Context, userID string) (status string, attempts int, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT status, attempts FROM kyc_states WHERE user_id = $1`, userID).Scan(&status, &attempts)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return string(provider.VerificationNotStarted), 0, nil
		}
		return "", 0, fmt.Errorf("kyc: read state: %w", err)
	}
	return status, attempts, nil
}

// ApplyWebhook resolves a result awaiting a decision. A duplicate delivery is
// idempotent; an event for a superseded attempt or a decided user is refused so
// a replayed callback can never move a terminal Verification Status.
//
// The callback is held to the same approval rule as the synchronous answer: an
// event that says "approved" without the evidence that rule needs resolves to
// action_required rather than unlocking money movement (spec section 5). A
// downgraded callback does not spend one of MaxAttempts itself; the User's next
// attempt is what counts, and that is where the cap is enforced.
func (s *Store) ApplyWebhook(ctx context.Context, event provider.VerificationEvent) (*State, error) {
	providerReference := strings.TrimSpace(event.ProviderReference)
	if providerReference == "" {
		return nil, fmt.Errorf("%w: provider reference is required", ErrValidation)
	}
	if !isProviderResult(event.Status) {
		return nil, fmt.Errorf("%w: unknown provider status %q", ErrValidation, event.Status)
	}
	outcome, reason := s.decideApproval(event.Status, event.Reason, event.IdentityFound, event.MatchScore)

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

	var currentStatus string
	var currentReference *string
	if err := tx.QueryRow(ctx,
		`SELECT status, provider_reference FROM kyc_states WHERE user_id = $1 FOR UPDATE`,
		userID).Scan(&currentStatus, &currentReference); err != nil {
		return nil, fmt.Errorf("kyc: read state: %w", err)
	}
	if currentReference == nil || *currentReference != providerReference {
		return nil, fmt.Errorf("%w", ErrStaleReference)
	}
	if isTerminal(currentStatus) {
		// A repeat of the decision that was already applied is a harmless
		// duplicate delivery; anything else would rewrite a final outcome.
		if currentStatus != string(outcome) {
			return nil, fmt.Errorf("%w", ErrTerminalState)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("kyc: commit duplicate webhook: %w", err)
		}
		return s.GetState(ctx, userID)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE kyc_verifications SET status = $2, reason = $3, match_score = $4 WHERE provider_reference = $1`,
		providerReference, string(outcome), reason, event.MatchScore); err != nil {
		return nil, fmt.Errorf("kyc: update verification: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE kyc_states SET status = $1, failure_reason = $2, updated_at = now()
		WHERE user_id = $3`,
		string(outcome), reason, userID); err != nil {
		return nil, fmt.Errorf("kyc: update state: %w", err)
	}
	if err := notifyVerificationResult(ctx, tx, userID, providerReference, providerReference, string(outcome)); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("kyc: commit webhook: %w", err)
	}
	return s.GetState(ctx, userID)
} // GetState returns the user's current Verification Status.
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
