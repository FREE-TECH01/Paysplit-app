// Run Now's database-level backstop (issue 25).
//
// Issue 13 keeps two simultaneous Run Now calls apart with an advisory lock on
// the Salary Payment and by excluding Split Rules that already have an
// Allocation for it. These tests hold the same invariant at the database layer:
// they write the rows Run Now writes, from sessions that take no advisory lock,
// so what is being measured is the schema's own guarantee rather than the
// service's.

package splitexecutions_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/splitexecutions"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

const (
	// fundingIndex is the constraint the backstop lives in.
	fundingIndex = "split_allocations_one_funding_idx"
	// errCodeUniqueViolation is SQLSTATE 23505, unique_violation.
	errCodeUniqueViolation = "23505"
)

// backstopEnv is a Store over an isolated schema, plus the connection string
// the tests use to open sessions of their own.
type backstopEnv struct {
	store *splitexecutions.Store
	pool  *pgxpool.Pool
	dsn   string
}

func newBackstopEnv(t *testing.T) backstopEnv {
	t.Helper()
	pool, dsn := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ($1, 'Ada', 'L', 'ada@example.com', 'hash')`, userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return backstopEnv{store: splitexecutions.NewStore(pool), pool: pool, dsn: dsn}
}

// fundRule is one Split Execution funding one Split Rule against one Salary
// Payment: the two rows Run Now writes.
type fundRule struct {
	executionID  string
	allocationID string
	ruleID       string
	paymentID    string
	amountMinor  int64
	status       string
}

// insertFundingAllocation writes the execution and its Allocation into tx.
//
// It takes no advisory lock and leaves salary_payment_id out of the INSERT,
// exactly as the service does, so the test measures what the database does
// rather than what the caller remembered to pass.
func insertFundingAllocation(ctx context.Context, tx pgx.Tx, in fundRule) error {
	// A rule that was skipped or failed moved no money; one that funded does.
	allocated := int64(0)
	switch in.status {
	case splitexecutions.AllocationSuccess, splitexecutions.AllocationPending,
		splitexecutions.AllocationRetrying:
		allocated = in.amountMinor
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO split_executions
		 (id, salary_payment_id, user_id, trigger_kind, base_amount_minor, currency, status)
		 VALUES ($1, $2, $3, 'manual', $4, 'NGN', 'pending')`,
		in.executionID, in.paymentID, userID, in.amountMinor); err != nil {
		return err
	}
	_, err := tx.Exec(ctx,
		`INSERT INTO split_allocations
		 (id, split_execution_id, split_rule_id, user_id, ordinal, rule_name,
		  destination_type, destination_id, method, fixed_minor, basis_points,
		  priority, requested_amount_minor, allocated_amount_minor, status, skip_reason)
		 VALUES ($1, $2, $3, $4, 1, 'Rent', 'wallet', 'w_backstop', 'fixed',
		  $5, NULL, 1, $5, $6, $7, '')`,
		in.allocationID, in.executionID, in.ruleID, userID,
		in.amountMinor, allocated, in.status)
	return err
}

// fundRuleInNewSession opens its own session and transaction, writes the
// funding Allocation, and commits it. The returned error is the first one that
// stopped the run, so a unique violation surfaces here.
func fundRuleInNewSession(ctx context.Context, dsn string, in fundRule) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := insertFundingAllocation(ctx, tx, in); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// isDuplicateFunding reports whether err is the database refusing a second
// funding Allocation for one (Split Rule, Salary Payment) pair.
func isDuplicateFunding(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) &&
		pgErr.Code == errCodeUniqueViolation &&
		pgErr.ConstraintName == fundingIndex
}

// fundingCount counts the Allocations that have committed money for one
// (Split Rule, Salary Payment) pair.
func fundingCount(t *testing.T, pool *pgxpool.Pool, ruleID, paymentID string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM split_allocations
		 WHERE split_rule_id = $1 AND salary_payment_id = $2
		   AND status IN ('success', 'pending', 'retrying')`,
		ruleID, paymentID).Scan(&count); err != nil {
		t.Fatalf("count funding allocations: %v", err)
	}
	return count
}

// seedRentRule activates the one Split Rule these tests fund, a fixed 30000
// wallet rule, and returns its ID.
func seedRentRule(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	seedWallet(t, pool, "w_backstop")
	return seedRule(t, pool, splitRuleSeed{
		name: "Rent", destinationType: "wallet", destinationID: "w_backstop",
		method: "fixed", fixedMinor: ptr64(30000), priority: 1,
	})
}

// TestTwoUnlockedRunsCannotBothFundTheSameRuleForOnePayment covers story 67 at
// the database layer: with the advisory lock bypassed, two Split Executions
// writing the same (Split Rule, Salary Payment) funding Allocation collide, and
// exactly one of them lands.
func TestTwoUnlockedRunsCannotBothFundTheSameRuleForOnePayment(t *testing.T) {
	env := newBackstopEnv(t)
	ruleID := seedRentRule(t, env.pool)
	paymentID := seedPayment(t, env.pool, "sp_backstop", 100000)
	fund := func(executionID, allocationID string) fundRule {
		return fundRule{
			executionID: executionID, allocationID: allocationID,
			ruleID: ruleID, paymentID: paymentID,
			amountMinor: 30000, status: splitexecutions.AllocationSuccess,
		}
	}

	ctx := t.Context()

	// The first run writes its Allocation and holds the transaction open: this
	// is the state a Run Now is in while it disburses.
	first, err := pgx.Connect(ctx, env.dsn)
	if err != nil {
		t.Fatalf("connect first run: %v", err)
	}
	defer func() { _ = first.Close(context.Background()) }()
	firstTx, err := first.Begin(ctx)
	if err != nil {
		t.Fatalf("begin first run: %v", err)
	}
	if err := insertFundingAllocation(ctx, firstTx, fund("se_first", "al_first")); err != nil {
		t.Fatalf("first run wrote its allocation: %v", err)
	}

	// The second run saw no satisfied rule, so it writes the identical
	// Allocation. Nothing but the schema stands between it and paying twice.
	// Its context is bounded so a missing backstop fails this test instead of
	// hanging it.
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	secondErr := make(chan error, 1)
	go func() {
		secondErr <- fundRuleInNewSession(runCtx, env.dsn, fund("se_second", "al_second"))
	}()

	// Give the second run time to reach its INSERT and block on the first
	// before the first commits. Whichever order the two take, one lands and
	// one is refused.
	time.Sleep(100 * time.Millisecond)
	firstErr := firstTx.Commit(ctx)
	second := <-secondErr

	succeeded, rejected := 0, 0
	for _, err := range []error{firstErr, second} {
		switch {
		case err == nil:
			succeeded++
		case isDuplicateFunding(err):
			rejected++
		default:
			t.Fatalf("funding allocation failed unexpectedly (first: %v, second: %v)",
				firstErr, second)
		}
	}
	if succeeded != 1 || rejected != 1 {
		t.Errorf("succeeded/rejected = %d/%d, want 1/1 (first: %v, second: %v)",
			succeeded, rejected, firstErr, second)
	}
	if got := fundingCount(t, env.pool, ruleID, paymentID); got != 1 {
		t.Errorf("funding allocations for the pair = %d, want 1", got)
	}
}

// TestFundingBackstopBoundary draws the exact shape of the guarantee: a rule
// that moved no money may still be funded, the same rule may be funded once per
// Salary Payment, and only a second funding Allocation for one
// (Split Rule, Salary Payment) pair is refused.
func TestFundingBackstopBoundary(t *testing.T) {
	env := newBackstopEnv(t)
	ruleID := seedRentRule(t, env.pool)
	paymentID := seedPayment(t, env.pool, "sp_backstop", 100000)
	laterPaymentID := seedPaymentAt(t, env.pool, "sp_backstop_feb", 100000, "2026-02-01T00:00:00Z")

	steps := []struct {
		name     string
		payment  string
		status   string
		rejected bool
	}{
		{"a rule skipped for want of funds has not been funded", paymentID, splitexecutions.AllocationSkipped, false},
		{"a rule that failed has not been funded", paymentID, splitexecutions.AllocationFailed, false},
		{"the retry funds the rule once", paymentID, splitexecutions.AllocationSuccess, false},
		{"funding the same rule for the same payment again is refused", paymentID, splitexecutions.AllocationSuccess, true},
		{"a further skip against a funded pair is still allowed", paymentID, splitexecutions.AllocationSkipped, false},
		{"the same rule funded against another Salary Payment is allowed", laterPaymentID, splitexecutions.AllocationSuccess, false},
		{"a pending funding counts against the pair too", laterPaymentID, splitexecutions.AllocationPending, true},
	}
	for i, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			err := fundRuleInNewSession(t.Context(), env.dsn, fundRule{
				executionID:  fmt.Sprintf("se_boundary_%d", i),
				allocationID: fmt.Sprintf("al_boundary_%d", i),
				ruleID:       ruleID,
				paymentID:    step.payment,
				amountMinor:  30000,
				status:       step.status,
			})
			if step.rejected {
				if !isDuplicateFunding(err) {
					t.Fatalf("error = %v, want the funding backstop to refuse it", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("error = %v, want the allocation to land", err)
			}
		})
	}

	if got := fundingCount(t, env.pool, ruleID, paymentID); got != 1 {
		t.Errorf("funding allocations for the first payment = %d, want 1", got)
	}
	if got := fundingCount(t, env.pool, ruleID, laterPaymentID); got != 1 {
		t.Errorf("funding allocations for the second payment = %d, want 1", got)
	}
}

// TestRunNowStillRefusesToFundTwiceAfterTheBackstop pins the behaviour the
// backstop has to leave alone (acceptance criterion 3): Run Now keeps excluding
// a rule it has already funded for the payment, so a second call reports the
// empty state instead of colliding with the database.
func TestRunNowStillRefusesToFundTwiceAfterTheBackstop(t *testing.T) {
	env := newBackstopEnv(t)
	ruleID := seedRentRule(t, env.pool)
	paymentID := seedPayment(t, env.pool, "sp_backstop", 100000)

	execution, err := env.store.RunNow(t.Context(), userID)
	if err != nil {
		t.Fatalf("RunNow() error = %v", err)
	}
	if execution.Trigger != "manual" || execution.SalaryPaymentID != paymentID {
		t.Errorf("run = trigger %q against %q, want manual against %q",
			execution.Trigger, execution.SalaryPaymentID, paymentID)
	}
	if len(execution.Allocations) != 1 ||
		execution.Allocations[0].AllocatedAmountMinor != 30000 {
		t.Fatalf("allocations = %+v, want one for 30000", execution.Allocations)
	}

	if _, err := env.store.RunNow(t.Context(), userID); !errors.Is(err, splitexecutions.ErrNoAvailableFunds) {
		t.Errorf("second RunNow() error = %v, want ErrNoAvailableFunds", err)
	}
	if got := fundingCount(t, env.pool, ruleID, paymentID); got != 1 {
		t.Errorf("funding allocations for the pair = %d, want 1", got)
	}
}
