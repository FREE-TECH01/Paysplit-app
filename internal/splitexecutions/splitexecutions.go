// Package splitexecutions implements the Split Engine: one processing run of
// a User's active Split Rules against exactly one Salary Payment (issue 11,
// ADR 0007). The execution and its Allocations are one transaction; wallet
// Allocations post internal Ledger moves and beneficiary Allocations hand off
// to the transfer path.
package splitexecutions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/dblock"
	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitrules"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitstate"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
	"github.com/FREE-TECH01/Paysplit-app/internal/wallets"
)

func salaryAccountName(userID string) string { return "SALARY_ACCOUNT:" + userID }

// Sentinel errors.
var (
	// ErrPaymentNotFound reports a Salary Payment that does not exist.
	ErrPaymentNotFound = errors.New("splitexecutions: salary payment not found")
	// ErrNoActiveRules reports a Salary Payment whose User has no active
	// Split Rules; no Split Execution is created (spec §8, story 55).
	ErrNoActiveRules = errors.New("splitexecutions: no active split rules")
	// ErrAlreadyExecuted reports a second automatic execution for a Salary
	// Payment; the unique constraint is the backstop (spec §6).
	ErrAlreadyExecuted = errors.New("splitexecutions: salary payment already executed")
	// ErrNoAvailableFunds reports that Run Now has nothing to allocate: either
	// no Salary Payment has Remaining Salary, or every rule for the oldest one
	// is already satisfied for it. The endpoint maps it to
	// 409 no_available_funds (spec §8, story 66).
	ErrNoAvailableFunds = errors.New("splitexecutions: no available funds")
	// ErrExecutionNotFound reports a Split Execution the User does not own.
	ErrExecutionNotFound = errors.New("splitexecutions: split execution not found")
)

// Execution and Allocation status values (spec §8 and §2). The Split Engine
// and the Transfer path share one state machine, so the vocabulary lives in
// splitstate.
const (
	StatusPending            = splitstate.ExecutionPending
	StatusSuccessful         = splitstate.ExecutionSuccessful
	StatusPartiallyCompleted = splitstate.ExecutionPartiallyCompleted
	StatusFailed             = splitstate.ExecutionFailed

	AllocationPending  = splitstate.AllocationPending
	AllocationSuccess  = splitstate.AllocationSuccess
	AllocationSkipped  = splitstate.AllocationSkipped
	AllocationFailed   = splitstate.AllocationFailed
	AllocationRetrying = splitstate.AllocationRetrying
)

// Store runs Split Executions over a pool.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore builds a Store.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// rule is an active Split Rule loaded for evaluation.
type rule struct {
	ID              string
	Name            string
	DestinationType splitrules.DestinationType
	DestinationID   string
	Method          splitrules.Method
	FixedMinor      int64
	BasisPoints     int
	Priority        int
}

// ExecuteAutomatic runs the automatic Split Execution for one Salary
// Payment: it locks the payment row, evaluates the User's active Split Rules
// in deterministic order, and reports the outcome (spec §8).
func (s *Store) ExecuteAutomatic(ctx context.Context, paymentID string) (*Execution, error) {
	var execution *Execution
	err := s.withPaymentLock(ctx, paymentID, func(ctx context.Context, tx pgx.Tx) error {
		userID, amountMinor, remainingMinor, currency, err := lockPayment(ctx, tx, paymentID)
		if err != nil {
			return err
		}
		rules, err := activeRules(ctx, tx, userID)
		if err != nil {
			return err
		}
		if len(rules) == 0 {
			return ErrNoActiveRules
		}
		execution, err = s.runExecution(ctx, tx, "automatic", paymentID, userID, amountMinor, remainingMinor, currency, rules)
		return err
	})
	if err != nil {
		return nil, err
	}
	return execution, nil
}

// RunNow is the manual Split Execution (issue 13, spec §8): it runs the
// User's active Split Rules against the oldest Salary Payment that still has
// Remaining Salary, excluding rules already satisfied for that payment and
// retrying ones that were skipped or failed. The run is its own manual
// execution; the percentage base stays the payment amount so the rules have
// an unambiguous basis (story 63).
//
// Concurrency is controlled the same way as the automatic path: the payment
// row is locked for the whole run, so a second simultaneous call sees the
// first's committed allocations and either funds what is left or reports the
// empty state (story 67).
func (s *Store) RunNow(ctx context.Context, userID string) (*Execution, error) {
	paymentID, err := s.oldestFundedPayment(ctx, userID)
	if err != nil {
		return nil, err
	}

	var execution *Execution
	err = s.withPaymentLock(ctx, paymentID, func(ctx context.Context, tx pgx.Tx) error {
		_, amountMinor, remainingMinor, currency, err := lockPayment(ctx, tx, paymentID)
		if err != nil {
			return err
		}
		// The payment was picked with Remaining Salary; re-check under the
		// lock in case a webhook or another Run Now spent it meanwhile.
		if remainingMinor <= 0 {
			return ErrNoAvailableFunds
		}
		rules, err := activeRules(ctx, tx, userID)
		if err != nil {
			return err
		}
		satisfied, err := satisfiedRuleIDs(ctx, tx, paymentID)
		if err != nil {
			return err
		}
		eligible := make([]rule, 0, len(rules))
		for _, r := range rules {
			if satisfied[r.ID] {
				continue
			}
			eligible = append(eligible, r)
		}
		if len(eligible) == 0 {
			// Every rule for this payment is already satisfied: there is
			// nothing left to allocate, the same empty state as no funds.
			return ErrNoAvailableFunds
		}
		execution, err = s.runExecution(ctx, tx, "manual", paymentID, userID, amountMinor, remainingMinor, currency, eligible)
		return err
	})
	if err != nil {
		return nil, err
	}
	return execution, nil
}

// oldestFundedPayment picks the Salary Payment Run Now runs against: the
// oldest one with Remaining Salary (stories 62 and 63).
func (s *Store) oldestFundedPayment(ctx context.Context, userID string) (string, error) {
	var paymentID string
	err := s.pool.QueryRow(ctx,
		`SELECT id FROM salary_payments
		 WHERE user_id = $1 AND remaining_minor > 0
		 ORDER BY created_at ASC, id ASC
		 LIMIT 1`,
		userID).Scan(&paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNoAvailableFunds
	}
	if err != nil {
		return "", fmt.Errorf("splitexecutions: oldest funded payment: %w", err)
	}
	return paymentID, nil
}

// satisfiedRuleIDs reports the Split Rules that already have a successful,
// pending, or retrying Allocation for one Salary Payment (story 64), plus any
// rule whose Allocation has a Transfer. A rule handed to the Transfer path is
// retried through that Transfer, under its stable provider reference, so
// funding it again from Run Now would create a second payment (story 75).
func satisfiedRuleIDs(ctx context.Context, tx pgx.Tx, paymentID string) (map[string]bool, error) {
	rows, err := tx.Query(ctx,
		`SELECT DISTINCT sa.split_rule_id
		 FROM split_allocations sa
		 JOIN split_executions se ON se.id = sa.split_execution_id
		 WHERE se.salary_payment_id = $1
		   AND (sa.status IN ($2, $3, $4)
		        OR EXISTS (SELECT 1 FROM transfers t WHERE t.allocation_id = sa.id))`,
		paymentID, AllocationSuccess, AllocationPending, AllocationRetrying)
	if err != nil {
		return nil, fmt.Errorf("splitexecutions: satisfied rules: %w", err)
	}
	defer rows.Close()

	satisfied := map[string]bool{}
	for rows.Next() {
		var ruleID string
		if err := rows.Scan(&ruleID); err != nil {
			return nil, fmt.Errorf("splitexecutions: scan satisfied rule: %w", err)
		}
		satisfied[ruleID] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("splitexecutions: satisfied rules: %w", err)
	}
	return satisfied, nil
}

// runExecution inserts the execution row, evaluates the given rules in order,
// and finalizes the execution status (spec §8). It runs inside the caller's
// transaction, which already holds the payment's lock.
func (s *Store) runExecution(ctx context.Context, tx pgx.Tx, trigger, paymentID, userID string, amountMinor, remainingMinor int64, currency string, rules []rule) (*Execution, error) {
	executionID, err := id.New("se_")
	if err != nil {
		return nil, fmt.Errorf("splitexecutions: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO split_executions
		 (id, salary_payment_id, user_id, trigger_kind, base_amount_minor, currency, status)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		executionID, paymentID, userID, trigger, amountMinor, currency, StatusPending); err != nil {
		// The unique constraint only exists for automatic executions; a
		// manual run always inserts a separate row (ADR 0007).
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrAlreadyExecuted
		}
		return nil, fmt.Errorf("splitexecutions: insert execution: %w", err)
	}

	remaining := remainingMinor
	for i, r := range rules {
		alloc, err := allocateRule(ctx, tx, executionID, paymentID, userID, currency, amountMinor, r, remaining, i+1)
		if err != nil {
			return nil, err
		}
		remaining -= alloc.AllocatedAmountMinor
	}

	// Status (spec §8): any in-flight Transfer makes the execution pending;
	// otherwise every rule decided means successful, partially_completed, or
	// failed. The Transfer path finalizes a pending run when its last Transfer
	// settles or fails, using the same state machine.
	if err := splitstate.Finalize(ctx, tx, executionID, userID); err != nil {
		return nil, err
	}
	return s.load(ctx, tx, executionID)
}

// withPaymentLock serialises work on one Salary Payment with a row lock, so
// concurrent webhook deliveries and Run Now calls cannot double-allocate
// (spec §8, story 67).
func (s *Store) withPaymentLock(ctx context.Context, paymentID string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	key, err := dblock.Key("salary-payment", paymentID)
	if err != nil {
		return fmt.Errorf("splitexecutions: lock key: %w", err)
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("splitexecutions: begin: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, key); err != nil {
		_ = tx.Rollback(ctx)
		return fmt.Errorf("splitexecutions: lock: %w", err)
	}
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("splitexecutions: commit: %w", err)
	}
	return nil
}

func lockPayment(ctx context.Context, tx pgx.Tx, paymentID string) (userID string, amountMinor, remainingMinor int64, currency string, err error) {
	err = tx.QueryRow(ctx,
		`SELECT user_id, amount_minor, remaining_minor, currency
		 FROM salary_payments WHERE id = $1 FOR UPDATE`,
		paymentID).Scan(&userID, &amountMinor, &remainingMinor, &currency)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, 0, "", ErrPaymentNotFound
	}
	if err != nil {
		return "", 0, 0, "", fmt.Errorf("splitexecutions: lock payment: %w", err)
	}
	return userID, amountMinor, remainingMinor, currency, nil
}

// activeRules loads the User's active Split Rules in evaluation order:
// priority ascending, then creation time, then ID (spec §7).
func activeRules(ctx context.Context, tx pgx.Tx, userID string) ([]rule, error) {
	rows, err := tx.Query(ctx,
		`SELECT id, name, destination_type, destination_id, method,
		        COALESCE(amount_minor, 0), COALESCE(basis_points, 0), priority
		 FROM split_rules
		 WHERE user_id = $1 AND status = 'active'
		 ORDER BY priority ASC, created_at ASC, id ASC`,
		userID)
	if err != nil {
		return nil, fmt.Errorf("splitexecutions: load rules: %w", err)
	}
	defer rows.Close()

	rules := []rule{}
	for rows.Next() {
		var r rule
		if err := rows.Scan(&r.ID, &r.Name, &r.DestinationType, &r.DestinationID,
			&r.Method, &r.FixedMinor, &r.BasisPoints, &r.Priority); err != nil {
			return nil, fmt.Errorf("splitexecutions: load rules: %w", err)
		}
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("splitexecutions: load rules: %w", err)
	}
	return rules, nil
}

// Execution is one Split Execution with its Allocations.
type Execution struct {
	ID              string
	SalaryPaymentID string
	UserID          string
	Trigger         string
	BaseAmountMinor int64
	Currency        string
	Status          string
	FailureReason   string
	CreatedAt       time.Time
	Allocations     []*Allocation
}

// Allocation is one Split Rule's outcome inside an Execution, snapshotted
// from the rule (story 68). Ordinal is the evaluation position, so history
// keeps the deterministic order even when rows share a creation timestamp.
type Allocation struct {
	ID                   string
	Ordinal              int
	SplitExecutionID     string
	SplitRuleID          string
	RuleName             string
	DestinationType      string
	DestinationID        string
	Method               string
	FixedMinor           *int64
	BasisPoints          *int
	Priority             int
	RequestedAmountMinor int64
	AllocatedAmountMinor int64
	Status               string
	SkipReason           string
	TransferID           string
	// DestinationName and DestinationAccountMasked are the Beneficiary
	// detail the Allocation keeps for its own history (issue 26). They are
	// read from the Destination row whatever its status: a Beneficiary is
	// soft-deleted and never removed, so a run's recipient stays readable
	// after it is deleted (spec §7). Both stay empty for a Wallet Destination.
	DestinationName          string
	DestinationAccountMasked string
}

func (s *Store) load(ctx context.Context, q queryer, executionID string) (*Execution, error) {
	execution := &Execution{}
	err := q.QueryRow(ctx,
		`SELECT id, salary_payment_id, user_id, trigger_kind, base_amount_minor, currency, status, failure_reason, created_at
		 FROM split_executions WHERE id = $1`,
		executionID).Scan(&execution.ID, &execution.SalaryPaymentID, &execution.UserID,
		&execution.Trigger, &execution.BaseAmountMinor, &execution.Currency,
		&execution.Status, &execution.FailureReason, &execution.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("splitexecutions: load execution: %w", err)
	}
	rows, err := q.Query(ctx,
		`SELECT a.id, a.split_execution_id, a.split_rule_id, a.ordinal, a.rule_name,
		        a.destination_type, a.destination_id, a.method,
		        a.fixed_minor, a.basis_points, a.priority,
		        a.requested_amount_minor, a.allocated_amount_minor, a.status, a.skip_reason,
	        t.id, COALESCE(b.name, ''), COALESCE(b.account_number_masked, '')
	FROM split_allocations a
	LEFT JOIN transfers t ON t.allocation_id = a.id
	-- No status filter on the Destination: a soft-deleted Beneficiary is
	-- still the recipient this Allocation was made to (issue 26).
	LEFT JOIN beneficiaries b ON b.id = a.destination_id
		AND a.destination_type = 'beneficiary'
	WHERE a.split_execution_id = $1
		 ORDER BY a.ordinal ASC`,
		executionID)
	if err != nil {
		return nil, fmt.Errorf("splitexecutions: load allocations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		alloc := &Allocation{}
		var fixed *int64
		var basis *int
		var transferID *string
		if err := rows.Scan(&alloc.ID, &alloc.SplitExecutionID, &alloc.SplitRuleID,
			&alloc.Ordinal, &alloc.RuleName, &alloc.DestinationType, &alloc.DestinationID, &alloc.Method,
			&fixed, &basis, &alloc.Priority,
			&alloc.RequestedAmountMinor, &alloc.AllocatedAmountMinor, &alloc.Status, &alloc.SkipReason,
			&transferID, &alloc.DestinationName, &alloc.DestinationAccountMasked); err != nil {
			return nil, fmt.Errorf("splitexecutions: load allocations: %w", err)
		}
		alloc.FixedMinor = fixed
		alloc.BasisPoints = basis
		if transferID != nil {
			alloc.TransferID = *transferID
		}
		execution.Allocations = append(execution.Allocations, alloc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("splitexecutions: load allocations: %w", err)
	}
	return execution, nil
}

// queryer is the read surface load needs, so a Split Execution can be read both
// inside the run that produced it and afterwards over the pool.
type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Execution reads one stored Split Execution with its Allocations for the User
// who owns it. The Allocations come back carrying the snapshots they were
// recorded with, so the history of a run stays readable after the Split Rule
// and the Beneficiary behind it are deleted (issue 26, spec §7).
func (s *Store) Execution(ctx context.Context, userID, executionID string) (*Execution, error) {
	var one int
	err := s.pool.QueryRow(ctx,
		`SELECT 1 FROM split_executions WHERE id = $1 AND user_id = $2`,
		executionID, userID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrExecutionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("splitexecutions: load execution: %w", err)
	}
	return s.load(ctx, s.pool, executionID)
}

// allocateRule evaluates one Split Rule against the payment's remaining
// amount and records its Allocation (spec §8). The percentage base is the
// Salary Payment amount, not the remaining amount; percentage allocations
// are floored to the kobo (ADR 0002). Fixed rules are all-or-nothing.
func allocateRule(ctx context.Context, tx pgx.Tx, executionID, paymentID, userID, currency string, baseAmountMinor int64, r rule, remaining int64, ordinal int) (*Allocation, error) {
	requested := r.FixedMinor
	if r.Method == splitrules.MethodPercentage {
		requested = baseAmountMinor * int64(r.BasisPoints) / splitrules.MaxBasisPoints
	}

	alloc := &Allocation{
		SplitExecutionID:     executionID,
		Ordinal:              ordinal,
		SplitRuleID:          r.ID,
		RuleName:             r.Name,
		DestinationType:      string(r.DestinationType),
		DestinationID:        r.DestinationID,
		Method:               string(r.Method),
		Priority:             r.Priority,
		RequestedAmountMinor: requested,
		Status:               AllocationSuccess,
	}
	if r.Method == splitrules.MethodFixed {
		fixed := r.FixedMinor
		alloc.FixedMinor = &fixed
	} else {
		basis := r.BasisPoints
		alloc.BasisPoints = &basis
	}

	allocID, err := id.New("al_")
	if err != nil {
		return nil, fmt.Errorf("splitexecutions: %w", err)
	}
	alloc.ID = allocID

	// Skip rules (spec §8): zero requested amount, a fixed amount that cannot
	// be fully funded from the remaining amount, or a Wallet the engine may not
	// pay into (issue 26).
	destinationOK := true
	if r.DestinationType == splitrules.DestinationWallet {
		available, err := walletActive(ctx, tx, userID, r.DestinationID)
		if err != nil {
			return nil, err
		}
		destinationOK = available
	}
	switch {
	case requested == 0:
		alloc.Status, alloc.SkipReason = AllocationSkipped, splitstate.SkipZeroAmount
	case requested > remaining:
		alloc.Status, alloc.SkipReason = AllocationSkipped, splitstate.SkipInsufficientFunds
	case !destinationOK:
		alloc.Status, alloc.SkipReason = AllocationSkipped, splitstate.SkipDestinationUnavailable
	}
	if alloc.Status == AllocationSkipped {
		return alloc, insertAllocation(ctx, tx, userID, alloc)
	}

	alloc.AllocatedAmountMinor = requested
	if r.DestinationType == "beneficiary" {
		// The Transfer intent is created before its row references the
		// Allocation, so the Allocation row is written first.
		alloc.Status = AllocationPending
	}
	if err := insertAllocation(ctx, tx, userID, alloc); err != nil {
		return nil, err
	}

	switch r.DestinationType {
	case splitrules.DestinationWallet:
		// Wallet allocation: SALARY_ACCOUNT debited, WALLET credited
		// (spec §9 posting rules).
		if err := ledger.PostIn(ctx, tx, ledger.Entry{
			Reference:   "wallet-allocation:" + executionID + ":" + allocID,
			Description: "wallet allocation",
			Postings: []ledger.Posting{
				{Account: salaryAccountName(userID), Direction: ledger.Debit, AmountMinor: requested},
				{Account: wallets.AccountName(r.DestinationID), Direction: ledger.Credit, AmountMinor: requested},
			},
		}); err != nil {
			return nil, err
		}
		// A wallet allocation is a disbursement: the matrix writes its
		// mandatory receipt in the same transaction as the money move
		// (spec §13). The Allocation is the occurrence, so a retried run
		// finds the receipt already written.
		if err := notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
			EventKey: notifications.EventDisbursementReceipt, UserID: userID,
			Title: "Wallet allocation receipt", Body: "Your wallet allocation completed. Your receipt is available in your transaction history.",
			OccurrenceID: allocID,
		}); err != nil {
			return nil, err
		}
	case splitrules.DestinationBeneficiary:
		// The Transfer owns its own money movement: it is recorded and the
		// Salary Account is debited into TRANSFERS_PAYABLE in this same
		// transaction (issue 12).
		transfer, err := transfers.RecordInitiation(ctx, tx, transfers.Initiation{
			AllocationID:    allocID,
			UserID:          userID,
			BeneficiaryID:   r.DestinationID,
			SalaryPaymentID: paymentID,
			AmountMinor:     requested,
			Currency:        currency,
		})
		if err != nil {
			return nil, err
		}
		alloc.TransferID = transfer.ID
	default:
		return nil, fmt.Errorf("splitexecutions: unknown destination type %q", r.DestinationType)
	}

	// The Salary Payment's remaining amount is decremented atomically
	// (spec §8, story 34).
	if _, err := tx.Exec(ctx,
		`UPDATE salary_payments
		 SET allocated_minor = allocated_minor + $2, remaining_minor = remaining_minor - $2
		 WHERE id = $1`,
		paymentID, requested); err != nil {
		return nil, fmt.Errorf("splitexecutions: decrement remaining: %w", err)
	}
	return alloc, nil
}

// walletActive reports whether the Wallet is still an active Wallet the User
// owns. The Split Engine builds its Ledger account from the Wallet ID, so it
// re-checks liveness inside the execution transaction instead of relying only
// on the delete guard over HTTP (issue 26, spec §7: a soft-deleted Wallet is
// not a Destination).
func walletActive(ctx context.Context, tx pgx.Tx, userID, walletID string) (bool, error) {
	var one int
	err := tx.QueryRow(ctx,
		`SELECT 1 FROM wallets WHERE id = $1 AND user_id = $2 AND status = 'active'`,
		walletID, userID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("splitexecutions: check wallet: %w", err)
	}
	return true, nil
}

func insertAllocation(ctx context.Context, tx pgx.Tx, userID string, alloc *Allocation) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO split_allocations
		 (id, split_execution_id, split_rule_id, user_id, ordinal, rule_name,
		  destination_type, destination_id, method, fixed_minor, basis_points,
		  priority, requested_amount_minor, allocated_amount_minor, status, skip_reason)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		alloc.ID, alloc.SplitExecutionID, alloc.SplitRuleID, userID, alloc.Ordinal, alloc.RuleName,
		alloc.DestinationType, alloc.DestinationID, alloc.Method,
		alloc.FixedMinor, alloc.BasisPoints, alloc.Priority,
		alloc.RequestedAmountMinor, alloc.AllocatedAmountMinor, alloc.Status, alloc.SkipReason)
	if err != nil {
		return fmt.Errorf("splitexecutions: insert allocation: %w", err)
	}
	return nil
}
