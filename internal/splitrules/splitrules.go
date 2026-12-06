// Package splitrules implements Split Rules: a User's instructions to
// allocate a fixed amount or a percentage of a Salary Payment to one
// Destination (a Wallet or a Beneficiary), with a priority and a lifecycle
// (spec §7). At most one non-deleted rule may target a Destination; the
// partial unique index is the database backstop.
package splitrules

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/dblock"
	"github.com/FREE-TECH01/Paysplit-app/internal/id"
)

// Sentinel errors for split-rule operations.
var (
	// ErrNotFound reports a Split Rule the User does not own.
	ErrNotFound = errors.New("splitrules: split rule not found")
	// ErrValidation reports malformed split-rule input.
	ErrValidation = errors.New("splitrules: invalid input")
	// ErrDestinationTaken reports a second non-deleted rule for one Destination.
	ErrDestinationTaken = errors.New("splitrules: a split rule already targets this destination")
	// ErrOverAllocated reports an activation whose active percentage rules
	// would sum above 100% (spec §7).
	ErrOverAllocated = errors.New("splitrules: active percentage rules exceed 100%")
	// ErrInvalidTransition reports a lifecycle step the rule's status forbids.
	ErrInvalidTransition = errors.New("splitrules: invalid status transition")
	// ErrDestinationUnavailable reports a Destination that does not exist or
	// is not an active, owned Wallet or Beneficiary (spec §7).
	ErrDestinationUnavailable = errors.New("splitrules: destination unavailable")
)

// IsValidation reports whether an error is a splitrules validation failure.
func IsValidation(err error) bool { return errors.Is(err, ErrValidation) }

// MaxBasisPoints is 100%: the cap on summed active percentage rules.
const MaxBasisPoints = 10000

// DestinationType is which kind of Destination a rule targets.
type DestinationType string

const (
	DestinationWallet      DestinationType = "wallet"
	DestinationBeneficiary DestinationType = "beneficiary"
)

// Method is how a rule computes its requested amount.
type Method string

const (
	MethodFixed      Method = "fixed"
	MethodPercentage Method = "percentage"
)

// Status is the Split Rule lifecycle: draft -> active <-> paused -> deleted.
type Status string

const (
	StatusDraft   Status = "draft"
	StatusActive  Status = "active"
	StatusPaused  Status = "paused"
	StatusDeleted Status = "deleted"
)

// Rule is one of a User's Split Rules.
type Rule struct {
	ID              string
	UserID          string
	Name            string
	DestinationType DestinationType
	DestinationID   string
	Method          Method
	FixedMinor      int64
	BasisPoints     int
	Priority        int
	Status          Status
	Warning         string
}

// Input is the create or update request. Exactly one of WalletID and
// BeneficiaryID names the Destination; exactly one of FixedMinor and
// BasisPoints names the method.
type Input struct {
	Name          string
	WalletID      string
	BeneficiaryID string
	FixedMinor    int64
	BasisPoints   int
	Priority      int
}

// Store persists Split Rules.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore builds a Store.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Create validates the input and inserts a draft rule. The partial unique
// index rejects a second non-deleted rule for one Destination.
func (s *Store) Create(ctx context.Context, userID string, input Input) (*Rule, error) {
	destinationType, destinationID, err := validateInput(input)
	if err != nil {
		return nil, err
	}
	if err := validateDestination(ctx, s.pool, userID, destinationType, destinationID); err != nil {
		return nil, err
	}
	ruleID, err := id.New("sr_")
	if err != nil {
		return nil, fmt.Errorf("splitrules: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO split_rules
		 (id, user_id, name, destination_type, destination_id, method,
		  amount_minor, basis_points, priority, status)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		ruleID, userID, input.Name, string(destinationType), destinationID,
		string(methodOf(input)), fixedMinorOf(input), basisPointsOf(input),
		input.Priority, string(StatusDraft))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrDestinationTaken
		}
		return nil, fmt.Errorf("splitrules: insert: %w", err)
	}
	return s.Get(ctx, userID, ruleID)
}

// validateInput enforces exactly one Destination, exactly one method, and
// priority 1-10 (spec §7).
func validateInput(input Input) (DestinationType, string, error) {
	wallet, beneficiary := input.WalletID != "", input.BeneficiaryID != ""
	switch {
	case wallet && beneficiary:
		return "", "", fmt.Errorf("%w: a rule targets exactly one destination", ErrValidation)
	case !wallet && !beneficiary:
		return "", "", fmt.Errorf("%w: a rule must target a wallet or a beneficiary", ErrValidation)
	}
	if err := validateMethod(input); err != nil {
		return "", "", err
	}
	if input.Priority < 1 || input.Priority > 10 {
		return "", "", fmt.Errorf("%w: priority must be 1-10", ErrValidation)
	}
	if input.Name == "" || len(input.Name) > 100 {
		return "", "", fmt.Errorf("%w: name must be 1-100 characters", ErrValidation)
	}
	if wallet {
		return DestinationWallet, input.WalletID, nil
	}
	return DestinationBeneficiary, input.BeneficiaryID, nil
}

// validateMethod enforces exactly one method per rule, with range checks
// (spec §7: fixed kobo, or percentage in basis points up to 100%).
func validateMethod(input Input) error {
	switch {
	case input.FixedMinor > 0 && input.BasisPoints > 0:
		return fmt.Errorf("%w: a rule uses exactly one method: fixed or percentage", ErrValidation)
	case input.FixedMinor < 0 || input.BasisPoints < 0:
		return fmt.Errorf("%w: fixed amount and basis points must not be negative", ErrValidation)
	case input.FixedMinor == 0 && input.BasisPoints == 0:
		return fmt.Errorf("%w: a rule must set either a fixed amount or a percentage", ErrValidation)
	case input.BasisPoints > MaxBasisPoints:
		return fmt.Errorf("%w: percentage must be 0-%d basis points", ErrValidation, MaxBasisPoints)
	}
	return nil
}

// methodOf derives the method; validateMethod has already confirmed exactly
// one of the two values is set.
func methodOf(input Input) Method {
	if input.BasisPoints > 0 {
		return MethodPercentage
	}
	return MethodFixed
}

// validateDestination confirms the Destination exists and belongs to the
// User: an active Wallet or a non-deleted Beneficiary (spec §7).
func validateDestination(ctx context.Context, q executor, userID string, destinationType DestinationType, destinationID string) error {
	table := "beneficiaries"
	if destinationType == DestinationWallet {
		table = "wallets"
	}
	var one int
	err := q.QueryRow(ctx,
		`SELECT 1 FROM `+table+` WHERE id = $1 AND user_id = $2 AND status = 'active'`,
		destinationID, userID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: %s does not exist or is not available", ErrDestinationUnavailable, destinationType)
	}
	if err != nil {
		return fmt.Errorf("splitrules: destination check: %w", err)
	}
	return nil
}

func fixedMinorOf(input Input) *int64 {
	if input.FixedMinor > 0 {
		return &input.FixedMinor
	}
	return nil
}

func basisPointsOf(input Input) *int {
	if input.BasisPoints > 0 {
		return &input.BasisPoints
	}
	return nil
}

// executor is the subset of *pgxpool.Pool and *pgx.Tx this package uses, so
// read-modify-write sequences can run inside a user-scoped advisory lock.
type executor interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// lockUser serialises one User's Split Rule lifecycle changes, so a cap
// check cannot pass against a stale set and concurrent transitions cannot
// interleave (spec §7).
func (s *Store) lockUser(ctx context.Context, userID string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	key, err := dblock.Key("split-rules", userID)
	if err != nil {
		return fmt.Errorf("splitrules: lock key: %w", err)
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("splitrules: begin: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, key); err != nil {
		_ = tx.Rollback(ctx)
		return fmt.Errorf("splitrules: lock: %w", err)
	}
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("splitrules: commit: %w", err)
	}
	return nil
}

// Get returns one non-deleted rule the User owns, or ErrNotFound.
func (s *Store) Get(ctx context.Context, userID, ruleID string) (*Rule, error) {
	return s.getRule(ctx, s.pool, userID, ruleID)
}

func (s *Store) getRule(ctx context.Context, q executor, userID, ruleID string) (*Rule, error) {
	return scanRule(q.QueryRow(ctx, ruleSelect+`
		 WHERE id = $1 AND user_id = $2 AND status <> 'deleted'`,
		ruleID, userID))
}

// List returns the User's non-deleted rules in evaluation order: priority
// ascending, then creation time, then ID (spec §7).
func (s *Store) List(ctx context.Context, userID string) ([]*Rule, error) {
	return s.listRules(ctx, s.pool, userID)
}

func (s *Store) listRules(ctx context.Context, q executor, userID string) ([]*Rule, error) {
	rows, err := q.Query(ctx, ruleSelect+`
		 WHERE user_id = $1 AND status <> 'deleted'
		 ORDER BY priority ASC, created_at ASC, id ASC`,
		userID)
	if err != nil {
		return nil, fmt.Errorf("splitrules: list: %w", err)
	}
	defer rows.Close()

	rules := []*Rule{}
	for rows.Next() {
		rule, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("splitrules: rows: %w", err)
	}
	return rules, nil
}

// percentageState sums the User's active percentage basis points and reports
// whether any active fixed rule participates, excluding excludeID. Fixed
// rules do not count toward the 100% cap (spec §7).
func percentageState(ctx context.Context, q executor, userID, excludeID string) (total int, hasFixed bool, err error) {
	rows, err := q.Query(ctx,
		`SELECT method, basis_points FROM split_rules
		 WHERE user_id = $1 AND status = 'active' AND id <> $2`,
		userID, excludeID)
	if err != nil {
		return 0, false, fmt.Errorf("splitrules: percentage state: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var method string
		var basis *int
		if err := rows.Scan(&method, &basis); err != nil {
			return 0, false, fmt.Errorf("splitrules: percentage state: %w", err)
		}
		switch Method(method) {
		case MethodPercentage:
			if basis != nil {
				total += *basis
			}
		case MethodFixed:
			hasFixed = true
		}
	}
	if err := rows.Err(); err != nil {
		return 0, false, fmt.Errorf("splitrules: percentage state: %w", err)
	}
	return total, hasFixed, nil
}

const ruleSelect = `SELECT id, user_id, name, destination_type, destination_id, method,
	amount_minor, basis_points, priority, status
	FROM split_rules`

// scanner is the Scan half of pgx.Row and pgx.Rows.
type scanner interface {
	Scan(...any) error
}

func scanRule(scan scanner) (*Rule, error) {
	rule := &Rule{}
	var (
		destType string
		method   string
		status   string
		fixed    *int64
		basis    *int
	)
	if err := scan.Scan(&rule.ID, &rule.UserID, &rule.Name, &destType, &rule.DestinationID,
		&method, &fixed, &basis, &rule.Priority, &status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("splitrules: scan: %w", err)
	}
	rule.DestinationType = DestinationType(destType)
	rule.Method = Method(method)
	rule.Status = Status(status)
	if fixed != nil {
		rule.FixedMinor = *fixed
	}
	if basis != nil {
		rule.BasisPoints = *basis
	}
	return rule, nil
}

// Update replaces a non-deleted rule's fields. The Destination cannot change:
// it is the rule's identity for the one-per-Destination guard. Editing an
// active rule re-checks the percentage cap, so the 100% invariant cannot be
// bypassed through PATCH (spec §7).
func (s *Store) Update(ctx context.Context, userID, ruleID string, input Input) (*Rule, error) {
	var updated *Rule
	err := s.lockUser(ctx, userID, func(ctx context.Context, tx pgx.Tx) error {
		current, err := s.getRule(ctx, tx, userID, ruleID)
		if err != nil {
			return err
		}
		destinationType, destinationID, err := validateInput(input)
		if err != nil {
			return err
		}
		if destinationType != current.DestinationType || destinationID != current.DestinationID {
			return fmt.Errorf("%w: the destination cannot change", ErrValidation)
		}
		if err := validateDestination(ctx, tx, userID, destinationType, destinationID); err != nil {
			return err
		}
		if current.Status == StatusActive && input.BasisPoints > 0 {
			total, _, err := percentageState(ctx, tx, userID, ruleID)
			if err != nil {
				return err
			}
			if total+input.BasisPoints > MaxBasisPoints {
				return ErrOverAllocated
			}
		}
		if _, err := tx.Exec(ctx,
			`UPDATE split_rules
			 SET name = $3, method = $4, amount_minor = $5, basis_points = $6,
			 priority = $7, updated_at = now()
			 WHERE id = $1 AND user_id = $2 AND status <> 'deleted'`,
			ruleID, userID, input.Name, string(methodOf(input)),
			fixedMinorOf(input), basisPointsOf(input), input.Priority); err != nil {
			return fmt.Errorf("splitrules: update: %w", err)
		}
		updated, err = s.getRule(ctx, tx, userID, ruleID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// Activate moves a draft or paused rule to active. It rejects when the
// User's active percentage rules would sum above 100% (spec §7), and warns
// when a fixed rule joins a full percentage set. The user-scoped advisory
// lock keeps concurrent activations from both passing the cap check.
func (s *Store) Activate(ctx context.Context, userID, ruleID string) (*Rule, error) {
	var activated *Rule
	err := s.lockUser(ctx, userID, func(ctx context.Context, tx pgx.Tx) error {
		rule, err := s.getRule(ctx, tx, userID, ruleID)
		if err != nil {
			return err
		}
		if rule.Status != StatusDraft && rule.Status != StatusPaused {
			return fmt.Errorf("%w: %s rules cannot be activated", ErrInvalidTransition, rule.Status)
		}
		percentageTotal, hasFixed, err := percentageState(ctx, tx, userID, ruleID)
		if err != nil {
			return err
		}
		if rule.Method == MethodPercentage {
			percentageTotal += rule.BasisPoints
		}
		if rule.Method == MethodFixed {
			hasFixed = true
		}
		if percentageTotal > MaxBasisPoints {
			return ErrOverAllocated
		}
		tag, err := tx.Exec(ctx,
			`UPDATE split_rules SET status = 'active', updated_at = now()
			 WHERE id = $1 AND user_id = $2 AND status IN ('draft', 'paused')`,
			ruleID, userID)
		if err != nil {
			return fmt.Errorf("splitrules: activate: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: the rule's status changed concurrently", ErrInvalidTransition)
		}
		activated, err = s.getRule(ctx, tx, userID, ruleID)
		if err != nil {
			return err
		}
		// A full percentage set plus a fixed rule is allowed, with a warning
		// that the fixed rule may be skipped (spec §7).
		if percentageTotal == MaxBasisPoints && hasFixed {
			activated.Warning = "Your percentage splits already total 100%; fixed rules may be skipped when funds are tight."
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return activated, nil
}

// Pause moves an active rule to paused.
func (s *Store) Pause(ctx context.Context, userID, ruleID string) (*Rule, error) {
	return s.transition(ctx, userID, ruleID, StatusActive, StatusPaused)
}

// transition applies a lifecycle step, enforcing the rule's current status.
func (s *Store) transition(ctx context.Context, userID, ruleID string, from, to Status) (*Rule, error) {
	rule, err := s.Get(ctx, userID, ruleID)
	if err != nil {
		return nil, err
	}
	if rule.Status != from {
		return nil, fmt.Errorf("%w: cannot %s a %s rule", ErrInvalidTransition, to, rule.Status)
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE split_rules SET status = $3, updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND status = $4`,
		ruleID, userID, string(to), string(from))
	if err != nil {
		return nil, fmt.Errorf("splitrules: transition: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.Get(ctx, userID, ruleID)
}

// Delete soft-deletes a non-deleted rule, freeing its Destination.
func (s *Store) Delete(ctx context.Context, userID, ruleID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE split_rules SET status = 'deleted', updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND status <> 'deleted'`,
		ruleID, userID)
	if err != nil {
		return fmt.Errorf("splitrules: delete: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// WalletInUse reports whether a non-deleted rule targets the Wallet. It is
// the destinationChecker implementation the wallet and beneficiary delete
// guards call (issues 08, 09).
func (s *Store) WalletInUse(ctx context.Context, userID, walletID string) (bool, error) {
	return s.inUse(ctx, userID, string(DestinationWallet), walletID)
}

// BeneficiaryInUse reports whether a non-deleted rule targets the Beneficiary.
func (s *Store) BeneficiaryInUse(ctx context.Context, userID, beneficiaryID string) (bool, error) {
	return s.inUse(ctx, userID, string(DestinationBeneficiary), beneficiaryID)
}

func (s *Store) inUse(ctx context.Context, userID, destinationType, destinationID string) (bool, error) {
	var count int
	err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM split_rules
		 WHERE user_id = $1 AND destination_type = $2 AND destination_id = $3 AND status <> 'deleted'`,
		userID, destinationType, destinationID).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("splitrules: in-use check: %w", err)
	}
	return count > 0, nil
}
