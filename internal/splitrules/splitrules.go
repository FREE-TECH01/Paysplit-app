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
	if methodOf(input) == "" {
		return "", "", fmt.Errorf("%w: a rule uses exactly one method: fixed or percentage", ErrValidation)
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

// methodOf derives the method from whichever value is set.
func methodOf(input Input) Method {
	switch {
	case input.FixedMinor > 0 && input.BasisPoints == 0:
		return MethodFixed
	case input.BasisPoints > 0 && input.FixedMinor == 0:
		if input.BasisPoints > MaxBasisPoints {
			return ""
		}
		return MethodPercentage
	default:
		return ""
	}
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

// Get returns one non-deleted rule the User owns, or ErrNotFound.
func (s *Store) Get(ctx context.Context, userID, ruleID string) (*Rule, error) {
	row := s.pool.QueryRow(ctx, ruleSelect+`
		 WHERE id = $1 AND user_id = $2 AND status <> 'deleted'`,
		ruleID, userID)
	return scanRule(row)
}

// List returns the User's non-deleted rules in evaluation order: priority
// ascending, then creation time, then ID (spec §7).
func (s *Store) List(ctx context.Context, userID string) ([]*Rule, error) {
	rows, err := s.pool.Query(ctx, ruleSelect+`
		 WHERE user_id = $1 AND status <> 'deleted'
		 ORDER BY priority ASC, created_at ASC, id ASC`,
		userID)
	if err != nil {
		return nil, fmt.Errorf("splitrules: list: %w", err)
	}
	defer rows.Close()

	rules := []*Rule{}
	for rows.Next() {
		rule, err := scanRuleRows(rows)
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

const ruleSelect = `SELECT id, user_id, name, destination_type, destination_id, method,
	amount_minor, basis_points, priority, status
	FROM split_rules`

func scanRule(row pgx.Row) (*Rule, error) {
	rule := &Rule{}
	var (
		destType string
		method   string
		status   string
		fixed    *int64
		basis    *int
	)
	err := row.Scan(&rule.ID, &rule.UserID, &rule.Name, &destType, &rule.DestinationID,
		&method, &fixed, &basis, &rule.Priority, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("splitrules: get: %w", err)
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

func scanRuleRows(rows pgx.Rows) (*Rule, error) {
	rule := &Rule{}
	var (
		destType string
		method   string
		status   string
		fixed    *int64
		basis    *int
	)
	if err := rows.Scan(&rule.ID, &rule.UserID, &rule.Name, &destType, &rule.DestinationID,
		&method, &fixed, &basis, &rule.Priority, &status); err != nil {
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
// it is the rule's identity for the one-per-Destination guard.
func (s *Store) Update(ctx context.Context, userID, ruleID string, input Input) (*Rule, error) {
	current, err := s.Get(ctx, userID, ruleID)
	if err != nil {
		return nil, err
	}
	destinationType, destinationID, err := validateInput(input)
	if err != nil {
		return nil, err
	}
	if destinationType != current.DestinationType || destinationID != current.DestinationID {
		return nil, fmt.Errorf("%w: the destination cannot change", ErrValidation)
	}

	tag, err := s.pool.Exec(ctx,
		`UPDATE split_rules
		 SET name = $3, method = $4, amount_minor = $5, basis_points = $6,
		     priority = $7, updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND status <> 'deleted'`,
		ruleID, userID, input.Name, string(methodOf(input)),
		fixedMinorOf(input), basisPointsOf(input), input.Priority)
	if err != nil {
		return nil, fmt.Errorf("splitrules: update: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.Get(ctx, userID, ruleID)
}

// Activate moves a draft or paused rule to active. It rejects when the
// User's active percentage rules would sum above 100% (spec §7), and warns
// when a fixed rule joins a full percentage set.
func (s *Store) Activate(ctx context.Context, userID, ruleID string) (*Rule, error) {
	rule, err := s.Get(ctx, userID, ruleID)
	if err != nil {
		return nil, err
	}
	if rule.Status != StatusDraft && rule.Status != StatusPaused {
		return nil, fmt.Errorf("%w: %s rules cannot be activated", ErrInvalidTransition, rule.Status)
	}

	rules, err := s.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	percentageTotal := 0
	hasFixed := rule.Method == MethodFixed
	for _, other := range rules {
		if other.ID == rule.ID || other.Status != StatusActive {
			continue
		}
		if other.Method == MethodPercentage {
			percentageTotal += other.BasisPoints
		}
		if other.Method == MethodFixed {
			hasFixed = true
		}
	}
	if rule.Method == MethodPercentage {
		percentageTotal += rule.BasisPoints
	}
	if percentageTotal > MaxBasisPoints {
		return nil, ErrOverAllocated
	}

	if _, err := s.pool.Exec(ctx,
		`UPDATE split_rules SET status = 'active', updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND status <> 'deleted'`,
		ruleID, userID); err != nil {
		return nil, fmt.Errorf("splitrules: activate: %w", err)
	}
	activated, err := s.Get(ctx, userID, ruleID)
	if err != nil {
		return nil, err
	}
	// A full percentage set plus a fixed rule is allowed, with a warning that
	// the fixed rule may be skipped (spec §7).
	if percentageTotal == MaxBasisPoints && hasFixed {
		activated.Warning = "Your percentage splits already total 100%; fixed rules may be skipped when funds are tight."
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
