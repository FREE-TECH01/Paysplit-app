// Package splitexecutions_test verifies Split Execution through its public
// interface: ExecuteAutomatic against a real Postgres schema (issue 11).
package splitexecutions_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"

	"github.com/FREE-TECH01/Paysplit-app/internal/splitexecutions"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitstate"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
)

const userID = "u_ada"

func newStore(t *testing.T) (*splitexecutions.Store, *pgxpool.Pool) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ($1, 'Ada', 'L', 'ada@example.com', 'hash')`, userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return splitexecutions.NewStore(pool), pool
}

// seedPayment inserts a confirmed Salary Payment of the given amount, with
// the full amount still remaining.
func seedPayment(t *testing.T, pool *pgxpool.Pool, id string, amountMinor int64) string {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO salary_payments
		 (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, occurred_at)
		 VALUES ($1, $2, 'paystack', $1, '2026-01', $3, 0, $3, now())`,
		id, userID, amountMinor); err != nil {
		t.Fatalf("seed salary payment: %v", err)
	}
	return id
}

func seedWallet(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO wallets (id, user_id, name) VALUES ($1, $2, $3)`, id, userID, "Wallet "+id); err != nil {
		t.Fatalf("seed wallet: %v", err)
	}
}

// seedRule activates a Split Rule and returns its ID.
func seedRule(t *testing.T, pool *pgxpool.Pool, input splitRuleSeed) string {
	t.Helper()
	ruleID := input.name + "_rule"
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO split_rules
		 (id, user_id, name, destination_type, destination_id, method,
		  amount_minor, basis_points, priority, status)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'active')`,
		ruleID, userID, input.name, input.destinationType, input.destinationID,
		input.method, input.fixedMinor, input.basisPoints, input.priority); err != nil {
		t.Fatalf("seed split rule: %v", err)
	}
	return ruleID
}

type splitRuleSeed struct {
	name            string
	destinationType string
	destinationID   string
	method          string
	fixedMinor      *int64
	basisPoints     *int
	priority        int
}

// TestExecuteAutomaticWithNoActiveRules covers story 55: no active Split
// Rules means no Split Execution and the full amount remains Remaining
// Salary.
func TestExecuteAutomaticWithNoActiveRules(t *testing.T) {
	store, pool := newStore(t)
	paymentID := seedPayment(t, pool, "sp_none", 100000)

	_, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if !errors.Is(err, splitexecutions.ErrNoActiveRules) {
		t.Fatalf("ExecuteAutomatic() error = %v, want ErrNoActiveRules", err)
	}
}

func ptr64(v int64) *int64 { return &v }
func ptrInt(v int) *int    { return &v }

// TestExecuteAutomaticWalletFixedAllocation covers stories 56 and 34: a
// fixed wallet rule allocates, posts the internal Ledger move, and the
// Salary Payment's remaining amount is decremented (spec §8).
func TestExecuteAutomaticWalletFixedAllocation(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_rent")
	seedRule(t, pool, splitRuleSeed{
		name: "Rent", destinationType: "wallet", destinationID: "w_rent",
		method: "fixed", fixedMinor: ptr64(50000), priority: 1,
	})
	paymentID := seedPayment(t, pool, "sp_wallet_fixed", 100000)

	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	if execution.Status != splitexecutions.StatusSuccessful {
		t.Errorf("status = %q, want successful", execution.Status)
	}
	if len(execution.Allocations) != 1 {
		t.Fatalf("allocations = %d, want 1", len(execution.Allocations))
	}
	alloc := execution.Allocations[0]
	if alloc.Status != splitexecutions.AllocationSuccess {
		t.Errorf("allocation status = %q, want success", alloc.Status)
	}
	if alloc.RequestedAmountMinor != 50000 || alloc.AllocatedAmountMinor != 50000 {
		t.Errorf("allocation amounts = %d/%d, want 50000/50000", alloc.RequestedAmountMinor, alloc.AllocatedAmountMinor)
	}

	// The internal Ledger move credits the Wallet (spec §9 posting rules).
	ledgerStore := ledger.NewStore(pool)
	balance, err := ledgerStore.Balance(t.Context(), "WALLET:w_rent")
	if err != nil {
		t.Fatalf("wallet balance: %v", err)
	}
	if balance != 50000 {
		t.Errorf("wallet balance = %d, want 50000", balance)
	}

	// The Salary Payment reconciles: allocated plus remaining equals amount.
	var allocated, remaining int64
	if err := pool.QueryRow(t.Context(),
		`SELECT allocated_minor, remaining_minor FROM salary_payments WHERE id = $1`,
		paymentID).Scan(&allocated, &remaining); err != nil {
		t.Fatalf("read payment: %v", err)
	}
	if allocated != 50000 || remaining != 50000 {
		t.Errorf("payment allocated/remaining = %d/%d, want 50000/50000", allocated, remaining)
	}

	// A decided outcome writes the matrix's optional in-app alert (spec §13:
	// split completed is in-app only, so exactly one row).
	var splitNotifications, receipts int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FILTER (WHERE type = 'split_completed'),
		        count(*) FILTER (WHERE type = 'disbursement_receipt')
		 FROM notifications WHERE user_id = $1`,
		userID).Scan(&splitNotifications, &receipts); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if splitNotifications != 1 {
		t.Errorf("split_completed notifications = %d, want 1 in-app row", splitNotifications)
	}
	// The wallet move is a disbursement, so its mandatory receipt writes
	// both channels (spec §13).
	if receipts != 2 {
		t.Errorf("disbursement_receipt notifications = %d, want 2 (email + in-app)", receipts)
	}
}

// TestExecuteAutomaticPercentageFloorsToKobo covers story 47 and ADR 0002:
// allocation is floor(amount * bps / 10000) with no floats, and the base is
// the Salary Payment amount, not the remaining amount.
func TestExecuteAutomaticPercentageFloorsToKobo(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_a")
	seedWallet(t, pool, "w_b")
	// 33.33% floors to 33330 kobo on a 100000 kobo payment; the odd kobo
	// stays in the Salary Account.
	seedRule(t, pool, splitRuleSeed{
		name: "Third A", destinationType: "wallet", destinationID: "w_a",
		method: "percentage", basisPoints: ptrInt(3333), priority: 1,
	})
	seedRule(t, pool, splitRuleSeed{
		name: "Third B", destinationType: "wallet", destinationID: "w_b",
		method: "percentage", basisPoints: ptrInt(3333), priority: 2,
	})
	paymentID := seedPayment(t, pool, "sp_floor", 100000)

	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	if execution.Status != splitexecutions.StatusSuccessful {
		t.Errorf("status = %q, want successful", execution.Status)
	}
	for _, alloc := range execution.Allocations {
		if alloc.AllocatedAmountMinor != 33330 {
			t.Errorf("%s allocated = %d, want 33330 (floored)", alloc.RuleName, alloc.AllocatedAmountMinor)
		}
	}
	var remaining int64
	if err := pool.QueryRow(t.Context(),
		`SELECT remaining_minor FROM salary_payments WHERE id = $1`, paymentID).Scan(&remaining); err != nil {
		t.Fatalf("read payment: %v", err)
	}
	if remaining != 100000-66660 {
		t.Errorf("remaining = %d, want %d (leftover kobo stays)", remaining, 100000-66660)
	}
}

// TestExecuteAutomaticSkipsUnfundedRules covers stories 57 and 61: fixed
// rules that cannot be fully funded are skipped whole, zero-amount rules are
// skipped, and an all-skipped execution is failed with insufficient_funds.
func TestExecuteAutomaticSkipsUnfundedRules(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_big")
	seedWallet(t, pool, "w_tiny")
	// A fixed rule larger than the payment, then a percentage that floors to
	// zero on a 1 kobo payment.
	seedRule(t, pool, splitRuleSeed{
		name: "Big rent", destinationType: "wallet", destinationID: "w_big",
		method: "fixed", fixedMinor: ptr64(200000), priority: 1,
	})
	seedRule(t, pool, splitRuleSeed{
		name: "Dust", destinationType: "wallet", destinationID: "w_tiny",
		method: "percentage", basisPoints: ptrInt(50), priority: 2,
	})
	paymentID := seedPayment(t, pool, "sp_poor", 1)

	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	if execution.Status != splitexecutions.StatusFailed {
		t.Errorf("status = %q, want failed", execution.Status)
	}
	if execution.FailureReason != "insufficient_funds" {
		t.Errorf("failure reason = %q, want insufficient_funds", execution.FailureReason)
	}
	reasons := map[string]string{}
	for _, alloc := range execution.Allocations {
		reasons[alloc.RuleName] = alloc.SkipReason
	}
	if reasons["Big rent"] != "insufficient_funds" {
		t.Errorf("Big rent skip = %q, want insufficient_funds", reasons["Big rent"])
	}
	if reasons["Dust"] != "zero_amount" {
		t.Errorf("Dust skip = %q, want zero_amount", reasons["Dust"])
	}
}

// TestExecuteAutomaticPartialSuccess covers story 60: some rules funded and
// some skipped reports partially_completed.
func TestExecuteAutomaticPartialSuccess(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_rent")
	seedWallet(t, pool, "w_savings")
	seedRule(t, pool, splitRuleSeed{
		name: "Rent", destinationType: "wallet", destinationID: "w_rent",
		method: "fixed", fixedMinor: ptr64(60000), priority: 1,
	})
	seedRule(t, pool, splitRuleSeed{
		name: "Savings", destinationType: "wallet", destinationID: "w_savings",
		method: "fixed", fixedMinor: ptr64(60000), priority: 2,
	})
	paymentID := seedPayment(t, pool, "sp_partial", 100000)

	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	if execution.Status != splitexecutions.StatusPartiallyCompleted {
		t.Errorf("status = %q, want partially_completed", execution.Status)
	}
}

// TestExecuteAutomaticOrderingIsDeterministic covers story 48: rules run in
// priority, creation-time, ID order, so the same inputs always produce the
// same allocations.
func TestExecuteAutomaticOrderingIsDeterministic(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_low")
	seedWallet(t, pool, "w_high")
	seedRule(t, pool, splitRuleSeed{
		name: "Low priority", destinationType: "wallet", destinationID: "w_low",
		method: "fixed", fixedMinor: ptr64(90000), priority: 5,
	})
	seedRule(t, pool, splitRuleSeed{
		name: "High priority", destinationType: "wallet", destinationID: "w_high",
		method: "fixed", fixedMinor: ptr64(90000), priority: 1,
	})
	paymentID := seedPayment(t, pool, "sp_order", 100000)

	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	if len(execution.Allocations) != 2 {
		t.Fatalf("allocations = %d, want 2", len(execution.Allocations))
	}
	// The priority-1 rule is funded first; the priority-5 rule is skipped
	// because only 10000 kobo remain.
	if execution.Allocations[0].RuleName != "High priority" || execution.Allocations[0].Status != splitexecutions.AllocationSuccess {
		t.Errorf("first allocation = %s/%s, want High priority/success", execution.Allocations[0].RuleName, execution.Allocations[0].Status)
	}
	if execution.Allocations[1].RuleName != "Low priority" || execution.Allocations[1].SkipReason != "insufficient_funds" {
		t.Errorf("second allocation = %s/%s, want Low priority/insufficient_funds", execution.Allocations[1].RuleName, execution.Allocations[1].SkipReason)
	}
}

// TestExecuteAutomaticBeneficiaryTransferIntent covers stories 58 and 60:
// a Beneficiary Allocation creates the Transfer intent from SALARY_ACCOUNT
// to TRANSFERS_PAYABLE, and the execution is pending while it is in flight.
func TestExecuteAutomaticBeneficiaryTransferIntent(t *testing.T) {
	store, pool := newStore(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO beneficiaries (id, user_id, name, bank_code, account_number_enc, account_number_masked)
		 VALUES ('ben_1', $1, 'Ben', '058B', '\x00', '***0000')`, userID); err != nil {
		t.Fatalf("seed beneficiary: %v", err)
	}
	seedRule(t, pool, splitRuleSeed{
		name: "Send", destinationType: "beneficiary", destinationID: "ben_1",
		method: "fixed", fixedMinor: ptr64(40000), priority: 1,
	})
	// A rule the remaining salary cannot fund: its alert is known now even
	// though the run itself is still waiting on the Transfer.
	seedWallet(t, pool, "w_too_big")
	seedRule(t, pool, splitRuleSeed{
		name: "Too big", destinationType: "wallet", destinationID: "w_too_big",
		method: "fixed", fixedMinor: ptr64(90000), priority: 2,
	})
	paymentID := seedPayment(t, pool, "sp_transfer", 100000)

	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	if execution.Status != splitexecutions.StatusPending {
		t.Errorf("status = %q, want pending", execution.Status)
	}
	// A pending run has no outcome yet: it must not announce completion.
	var premature int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = 'split_completed'`,
		userID).Scan(&premature); err != nil {
		t.Fatalf("count split notifications: %v", err)
	}
	if premature != 0 {
		t.Errorf("split_completed notifications while pending = %d, want 0", premature)
	}
	// The skipped rule's alert does not wait for the Transfer (spec §13:
	// insufficient funds is its own optional in-app alert).
	var insufficient int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = 'insufficient_funds'`,
		userID).Scan(&insufficient); err != nil {
		t.Fatalf("count insufficient-funds notifications: %v", err)
	}
	if insufficient != 1 {
		t.Errorf("insufficient_funds notifications = %d, want 1 in-app row", insufficient)
	}
	alloc := execution.Allocations[0]
	if alloc.Status != splitexecutions.AllocationPending || alloc.TransferID == "" {
		t.Errorf("allocation = %s transfer %q, want pending with a Transfer intent", alloc.Status, alloc.TransferID)
	}

	// The Transfer intent debits the Salary Account and credits
	// TRANSFERS_PAYABLE (spec §9).
	ledgerStore := ledger.NewStore(pool)
	balance, err := ledgerStore.Balance(t.Context(), transfers.TransfersPayableAccount)
	if err != nil {
		t.Fatalf("transfers payable balance: %v", err)
	}
	if balance != 40000 {
		t.Errorf("TRANSFERS_PAYABLE balance = %d, want 40000", balance)
	}
}

// TestRetryingAllocationKeepsTheExecutionPending covers spec §8: an execution
// is pending while at least one Transfer is in flight or retrying, so a
// retrying Allocation must not be finalized as a decided outcome.
func TestRetryingAllocationKeepsTheExecutionPending(t *testing.T) {
	store, pool := newStore(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO beneficiaries (id, user_id, name, bank_code, account_number_enc, account_number_masked)
		 VALUES ('ben_retry', $1, 'Ben', '058B', '\x00', '***0000')`, userID); err != nil {
		t.Fatalf("seed beneficiary: %v", err)
	}
	seedRule(t, pool, splitRuleSeed{
		name: "Send", destinationType: "beneficiary", destinationID: "ben_retry",
		method: "fixed", fixedMinor: ptr64(40000), priority: 1,
	})
	paymentID := seedPayment(t, pool, "sp_retrying", 100000)

	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	if _, err := pool.Exec(t.Context(),
		`UPDATE split_allocations SET status = $2 WHERE split_execution_id = $1`,
		execution.ID, splitexecutions.AllocationRetrying); err != nil {
		t.Fatalf("mark allocation retrying: %v", err)
	}

	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if err := splitstate.Finalize(t.Context(), tx, execution.ID, userID); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatalf("commit: %v", err)
	}

	var status string
	if err := pool.QueryRow(t.Context(),
		`SELECT status FROM split_executions WHERE id = $1`, execution.ID).Scan(&status); err != nil {
		t.Fatalf("read execution: %v", err)
	}
	if status != splitexecutions.StatusPending {
		t.Errorf("status = %q, want pending while an Allocation is retrying", status)
	}
}

// TestExecuteAutomaticOncePerPayment covers story 54: a second automatic
// execution for the same Salary Payment is refused by the unique constraint.
func TestExecuteAutomaticOncePerPayment(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_rent")
	seedRule(t, pool, splitRuleSeed{
		name: "Rent", destinationType: "wallet", destinationID: "w_rent",
		method: "fixed", fixedMinor: ptr64(10000), priority: 1,
	})
	paymentID := seedPayment(t, pool, "sp_once", 100000)

	if _, err := store.ExecuteAutomatic(t.Context(), paymentID); err != nil {
		t.Fatalf("first ExecuteAutomatic() error = %v", err)
	}
	_, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if !errors.Is(err, splitexecutions.ErrAlreadyExecuted) {
		t.Fatalf("second ExecuteAutomatic() error = %v, want ErrAlreadyExecuted", err)
	}
}

// TestExecuteAutomaticAllZeroAmountReportsZeroAmount covers the case where
// nothing was skipped for funds: every rule floored to zero, so the failure
// reason is zero_amount rather than insufficient_funds.
func TestExecuteAutomaticAllZeroAmountReportsZeroAmount(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_dust")
	seedRule(t, pool, splitRuleSeed{
		name: "Dust", destinationType: "wallet", destinationID: "w_dust",
		method: "percentage", basisPoints: ptrInt(50), priority: 1,
	})
	paymentID := seedPayment(t, pool, "sp_dust_only", 1)

	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	if execution.Status != splitexecutions.StatusFailed {
		t.Errorf("status = %q, want failed", execution.Status)
	}
	if execution.FailureReason != "zero_amount" {
		t.Errorf("failure reason = %q, want zero_amount", execution.FailureReason)
	}
}

// --- Run Now (issue 13) -----------------------------------------------------

// seedPaymentAt inserts a confirmed Salary Payment with an explicit
// creation time, so "oldest" is deterministic in tests.
func seedPaymentAt(t *testing.T, pool *pgxpool.Pool, id string, amountMinor int64, createdAt string) string {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO salary_payments
		 (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, occurred_at, created_at)
		 VALUES ($1, $2, 'paystack', $1, '2026-01', $3, 0, $3, $4::timestamptz, $4::timestamptz)`,
		id, userID, amountMinor, createdAt); err != nil {
		t.Fatalf("seed salary payment: %v", err)
	}
	return id
}

// TestRunNowSelectsOldestPaymentWithFunds covers stories 62 and 63: Run Now
// runs against the oldest Salary Payment that still has Remaining Salary,
// even when a newer payment also has funds.
func TestRunNowSelectsOldestPaymentWithFunds(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_savings")
	seedRule(t, pool, splitRuleSeed{
		name: "Savings", destinationType: "wallet", destinationID: "w_savings",
		method: "fixed", fixedMinor: ptr64(30000), priority: 1,
	})
	// The newest payment has funds, but the oldest one is fully spent.
	seedPaymentAt(t, pool, "sp_old", 100000, "2026-01-01T00:00:00Z")
	if _, err := pool.Exec(t.Context(),
		`UPDATE salary_payments SET allocated_minor = 100000, remaining_minor = 0 WHERE id = 'sp_old'`); err != nil {
		t.Fatalf("spend old payment: %v", err)
	}
	seedPaymentAt(t, pool, "sp_new", 50000, "2026-02-01T00:00:00Z")

	execution, err := store.RunNow(t.Context(), userID)
	if err != nil {
		t.Fatalf("RunNow() error = %v", err)
	}
	if execution.SalaryPaymentID != "sp_new" {
		t.Errorf("payment = %q, want sp_new (oldest with remaining funds)", execution.SalaryPaymentID)
	}
	if execution.Trigger != "manual" {
		t.Errorf("trigger = %q, want manual", execution.Trigger)
	}
	if len(execution.Allocations) != 1 {
		t.Fatalf("allocations = %d, want 1", len(execution.Allocations))
	}
	if execution.Allocations[0].AllocatedAmountMinor != 30000 {
		t.Errorf("allocated = %d, want 30000", execution.Allocations[0].AllocatedAmountMinor)
	}
}

// TestRunNowReturnsNoAvailableFunds covers story 66: a User with no
// remaining funds gets the sentinel the endpoint maps to
// 409 no_available_funds, and no execution is created.
func TestRunNowReturnsNoAvailableFunds(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_x")
	seedRule(t, pool, splitRuleSeed{
		name: "X", destinationType: "wallet", destinationID: "w_x",
		method: "fixed", fixedMinor: ptr64(10000), priority: 1,
	})
	seedPayment(t, pool, "sp_spent", 100000)
	if _, err := pool.Exec(t.Context(),
		`UPDATE salary_payments SET allocated_minor = 100000, remaining_minor = 0 WHERE id = 'sp_spent'`); err != nil {
		t.Fatalf("spend payment: %v", err)
	}

	_, err := store.RunNow(t.Context(), userID)
	if !errors.Is(err, splitexecutions.ErrNoAvailableFunds) {
		t.Fatalf("RunNow() error = %v, want ErrNoAvailableFunds", err)
	}
	var executions int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM split_executions WHERE user_id = $1`, userID).Scan(&executions); err != nil {
		t.Fatalf("count executions: %v", err)
	}
	if executions != 0 {
		t.Errorf("executions = %d, want 0", executions)
	}
}

// TestRunNowExcludesSatisfiedRules covers story 64: a Rule that already has
// a successful Allocation for the payment is excluded, and the run is its own
// manual execution. When every rule is satisfied there is nothing to run and
// the User gets the same empty-state sentinel.
func TestRunNowExcludesSatisfiedRules(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_rent")
	seedRule(t, pool, splitRuleSeed{
		name: "Rent", destinationType: "wallet", destinationID: "w_rent",
		method: "fixed", fixedMinor: ptr64(50000), priority: 1,
	})
	paymentID := seedPayment(t, pool, "sp_auto", 100000)
	if _, err := store.ExecuteAutomatic(t.Context(), paymentID); err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}

	// The only rule already succeeded for this payment: Run Now has nothing
	// to allocate and reports the empty state without creating an execution.
	_, err := store.RunNow(t.Context(), userID)
	if !errors.Is(err, splitexecutions.ErrNoAvailableFunds) {
		t.Fatalf("RunNow() error = %v, want ErrNoAvailableFunds", err)
	}

	// A second rule that was never satisfied is NOT excluded, so adding it
	// gives the run something to do against the same payment's remainder.
	seedWallet(t, pool, "w_savings")
	seedRule(t, pool, splitRuleSeed{
		name: "Savings", destinationType: "wallet", destinationID: "w_savings",
		method: "fixed", fixedMinor: ptr64(40000), priority: 2,
	})
	execution, err := store.RunNow(t.Context(), userID)
	if err != nil {
		t.Fatalf("RunNow() error = %v", err)
	}
	if execution.SalaryPaymentID != paymentID {
		t.Errorf("payment = %q, want %q", execution.SalaryPaymentID, paymentID)
	}
	if len(execution.Allocations) != 1 || execution.Allocations[0].RuleName != "Savings" {
		t.Fatalf("allocations = %+v, want only the Savings rule", execution.Allocations)
	}
	if execution.Status != splitexecutions.StatusSuccessful {
		t.Errorf("status = %q, want successful", execution.Status)
	}
	var remaining int64
	if err := pool.QueryRow(t.Context(),
		`SELECT remaining_minor FROM salary_payments WHERE id = $1`, paymentID).Scan(&remaining); err != nil {
		t.Fatalf("read payment: %v", err)
	}
	if remaining != 10000 {
		t.Errorf("remaining = %d, want 10000", remaining)
	}
}

// TestRunNowRetriesSkippedRuleWhenFundsAvailable covers story 65: a Rule that
// was skipped for insufficient funds is retried by Run Now once a payment
// with funds to cover it exists.
func TestRunNowRetriesSkippedRuleWhenFundsAvailable(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_a")
	seedWallet(t, pool, "w_b")
	// Rent consumes the whole first payment; Savings is skipped for want of funds.
	seedRule(t, pool, splitRuleSeed{
		name: "Rent", destinationType: "wallet", destinationID: "w_a",
		method: "fixed", fixedMinor: ptr64(100000), priority: 1,
	})
	seedRule(t, pool, splitRuleSeed{
		name: "Savings", destinationType: "wallet", destinationID: "w_b",
		method: "fixed", fixedMinor: ptr64(20000), priority: 2,
	})
	seedPaymentAt(t, pool, "sp_jan", 100000, "2026-01-01T00:00:00Z")
	if _, err := store.ExecuteAutomatic(t.Context(), "sp_jan"); err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	// A smaller February pay arrives: sp_jan is fully spent, so Run Now runs
	// against sp_feb, where the skipped Savings rule is retried. Rent is
	// evaluated there too (exclusion is per payment) and skips for want of
	// funds, which is the correct outcome for a rule that cannot be funded.
	seedPaymentAt(t, pool, "sp_feb", 30000, "2026-02-01T00:00:00Z")

	execution, err := store.RunNow(t.Context(), userID)
	if err != nil {
		t.Fatalf("RunNow() error = %v", err)
	}
	if execution.SalaryPaymentID != "sp_feb" {
		t.Fatalf("payment = %q, want sp_feb", execution.SalaryPaymentID)
	}
	var savings *splitexecutions.Allocation
	for _, alloc := range execution.Allocations {
		if alloc.RuleName == "Savings" {
			savings = alloc
		}
	}
	if savings == nil {
		t.Fatalf("Savings allocation missing from %+v", execution.Allocations)
	}
	if savings.Status != splitexecutions.AllocationSuccess {
		t.Errorf("Savings status = %q, want success (retried with funds available)", savings.Status)
	}
	if savings.AllocatedAmountMinor != 20000 {
		t.Errorf("Savings allocated = %d, want 20000", savings.AllocatedAmountMinor)
	}
}

// TestRunNowDoesNotRefundARuleWithAFailedTransfer covers story 75: a rule
// handed to the Transfer path is retried through that Transfer, under its
// stable provider reference. Run Now must not fund the same rule again, or
// both paths could pay the Beneficiary.
func TestRunNowDoesNotRefundARuleWithAFailedTransfer(t *testing.T) {
	store, pool := newStore(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO beneficiaries (id, user_id, name, bank_code, account_number_enc, account_number_masked)
		 VALUES ('ben_failed', $1, 'Ben', '058B', '\x00', '***0000')`, userID); err != nil {
		t.Fatalf("seed beneficiary: %v", err)
	}
	seedRule(t, pool, splitRuleSeed{
		name: "Send", destinationType: "beneficiary", destinationID: "ben_failed",
		method: "fixed", fixedMinor: ptr64(40000), priority: 1,
	})
	paymentID := seedPayment(t, pool, "sp_failed", 100000)
	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	alloc := execution.Allocations[0]
	if _, err := pool.Exec(t.Context(),
		`UPDATE transfers SET status = 'failed', failure_reason = 'invalid_account_number'
		 WHERE allocation_id = $1`, alloc.ID); err != nil {
		t.Fatalf("fail transfer: %v", err)
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := splitstate.RecordAllocation(t.Context(), tx, alloc.ID, splitexecutions.AllocationFailed); err != nil {
		t.Fatalf("RecordAllocation() error = %v", err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// The rule's Transfer is still retryable, so Run Now must leave it alone
	// even though the Salary Payment still has Remaining Salary.
	if _, err := store.RunNow(t.Context(), userID); !errors.Is(err, splitexecutions.ErrNoAvailableFunds) {
		t.Errorf("RunNow() error = %v, want ErrNoAvailableFunds", err)
	}
}

// TestConcurrentRunNowCannotDoubleAllocate covers story 67: two simultaneous
// Run Now calls serialise on the payment row lock, so the second sees the
// first's committed allocations and cannot fund the same rule twice.
func TestConcurrentRunNowCannotDoubleAllocate(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_first")
	seedWallet(t, pool, "w_second")
	// The automatic run funds only the first rule, leaving a remainder.
	seedRule(t, pool, splitRuleSeed{
		name: "First", destinationType: "wallet", destinationID: "w_first",
		method: "fixed", fixedMinor: ptr64(60000), priority: 1,
	})
	seedPaymentAt(t, pool, "sp_once", 100000, "2026-01-01T00:00:00Z")
	if _, err := store.ExecuteAutomatic(t.Context(), "sp_once"); err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	// A second rule arrives that the remainder can fund exactly once. Both
	// concurrent Run Now calls will see it as retryable.
	seedRule(t, pool, splitRuleSeed{
		name: "Second", destinationType: "wallet", destinationID: "w_second",
		method: "fixed", fixedMinor: ptr64(30000), priority: 2,
	})

	type result struct {
		execution *splitexecutions.Execution
		err       error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			execution, err := store.RunNow(t.Context(), userID)
			results <- result{execution, err}
		}()
	}
	succeeded, failed := 0, 0
	for i := 0; i < 2; i++ {
		r := <-results
		switch {
		case r.err == nil && r.execution != nil:
			succeeded++
		case errors.Is(r.err, splitexecutions.ErrNoAvailableFunds):
			failed++
		default:
			t.Fatalf("RunNow() error = %v", r.err)
		}
	}
	if succeeded != 1 || failed != 1 {
		t.Errorf("succeeded/failed = %d/%d, want 1/1", succeeded, failed)
	}
	var remaining int64
	if err := pool.QueryRow(t.Context(),
		`SELECT remaining_minor FROM salary_payments WHERE id = 'sp_once'`).Scan(&remaining); err != nil {
		t.Fatalf("read payment: %v", err)
	}
	if remaining != 10000 {
		t.Errorf("remaining = %d, want 10000 (funded once)", remaining)
	}
	var allocated int64
	if err := pool.QueryRow(t.Context(),
		`SELECT COALESCE(SUM(allocated_amount_minor), 0) FROM split_allocations
		 WHERE split_rule_id = 'Second_rule' AND status = 'success'`).Scan(&allocated); err != nil {
		t.Fatalf("sum allocations: %v", err)
	}
	if allocated != 30000 {
		t.Errorf("total allocated for the rule = %d, want 30000", allocated)
	}
}
