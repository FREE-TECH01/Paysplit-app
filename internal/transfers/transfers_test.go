// Package transfers_test verifies the Transfer state machine through its
// public interface: a Beneficiary Allocation's Transfer is handed to the
// payment provider once, settles or fails, retries only transient failures,
// and is Reconciled when the provider's answer is uncertain (issue 12).
package transfers_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/beneficiaries"
	"github.com/FREE-TECH01/Paysplit-app/internal/cipher"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
)

const (
	userID  = "u_ada"
	benefID = "ben_chidi"
	bankNum = "0123456789"
)

// fixture is one Transfers store wired to a real schema and a scriptable
// payment provider.
type fixture struct {
	pool    *pgxpool.Pool
	payment *fake.Payment
	store   *transfers.Store
	ledger  *ledger.Store
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()

	if _, err := pool.Exec(ctx,
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ($1, 'Ada', 'L', 'ada@example.com', 'hash')`, userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	box, err := cipher.New(make([]byte, 32))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	sealed, err := box.Seal([]byte(bankNum))
	if err != nil {
		t.Fatalf("seal account number: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO beneficiaries
		 (id, user_id, name, bank_code, bank_name, account_number_enc,
		  account_number_masked, account_name, narration)
		 VALUES ($1, $2, 'Chidi', '001', 'Test Bank', $3, '*****6789', 'CHIDI OKAFOR', 'Rent')`,
		benefID, userID, sealed); err != nil {
		t.Fatalf("seed beneficiary: %v", err)
	}

	payment := fake.NewPayment()
	return &fixture{
		pool:    pool,
		payment: payment,
		store:   transfers.NewStore(pool, payment, beneficiaries.NewStore(pool, payment, box)),
		ledger:  ledger.NewStore(pool),
	}
}

// seedAllocation writes the Split Engine's records up to and including the
// Beneficiary Allocation, so a Transfer can be recorded against it.
func (f *fixture) seedAllocation(t *testing.T, amountMinor int64) {
	t.Helper()
	ctx := t.Context()
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO salary_payments
		   (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, occurred_at)
		 VALUES ('sp_1', $1, 'paystack', 'sp_1', '2026-01', $2, 0, $2, now())`,
			[]any{userID, amountMinor}},
		{`INSERT INTO split_executions
		   (id, salary_payment_id, user_id, trigger_kind, base_amount_minor, currency, status)
		 VALUES ('se_1', 'sp_1', $1, 'automatic', $2, 'NGN', 'pending')`,
			[]any{userID, amountMinor}},
		{`INSERT INTO split_rules
		   (id, user_id, name, destination_type, destination_id, method, amount_minor, priority, status)
		 VALUES ('sr_1', $1, 'Rent', 'beneficiary', $2, 'fixed', $3, 1, 'active')`,
			[]any{userID, benefID, amountMinor}},
		{`INSERT INTO split_allocations
		   (id, split_execution_id, split_rule_id, user_id, ordinal, rule_name,
		    destination_type, destination_id, method, fixed_minor, priority,
		    requested_amount_minor, allocated_amount_minor, status)
		 VALUES ('al_1', 'se_1', 'sr_1', $1, 1, 'Rent', 'beneficiary', $2, 'fixed', $3, 1, $3, $3, 'pending')`,
			[]any{userID, benefID, amountMinor}},
	}
	for _, stmt := range stmts {
		if _, err := f.pool.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed allocation: %v", err)
		}
	}
}

// recordInitiation records the Transfer for the seeded Allocation the way the
// Split Engine does: inside the execution's own transaction.
func (f *fixture) recordInitiation(t *testing.T, amountMinor int64) *transfers.Transfer {
	t.Helper()
	f.seedAllocation(t, amountMinor)

	ctx := t.Context()
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	transfer, err := transfers.RecordInitiation(ctx, tx, transfers.Initiation{
		AllocationID:    "al_1",
		UserID:          userID,
		BeneficiaryID:   benefID,
		SalaryPaymentID: "sp_1",
		AmountMinor:     amountMinor,
		Currency:        "NGN",
	})
	if err != nil {
		t.Fatalf("RecordInitiation() error = %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	return transfer
}

// A pending Transfer handed to a provider that accepts it settles: the money
// leaves TRANSFERS_PAYABLE for PROVIDER_SETTLEMENT and the Transfer is terminal.
func TestInitiateSettlesAPendingTransfer(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)

	if transfer.ProviderReference == "" {
		t.Fatal("provider reference is empty; a Transfer must carry one before the provider call")
	}

	settled, err := f.store.Initiate(t.Context(), transfer.ID)
	if err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}
	if settled.Status != transfers.StatusSuccess {
		t.Errorf("status = %q, want %q", settled.Status, transfers.StatusSuccess)
	}
	if f.payment.InitiateTransferCalls() != 1 {
		t.Errorf("provider calls = %d, want 1", f.payment.InitiateTransferCalls())
	}

	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 250_000)

	// A settlement is a disbursement: the matrix writes one email and one
	// in-app receipt row (spec §13: receipt per disbursement, mandatory).
	if got := countNotifications(t, f, "disbursement_receipt"); got != 2 {
		t.Errorf("disbursement_receipt notifications = %d, want 2 (email + in-app)", got)
	}
	// Handing the settled Transfer off again must not write a second receipt.
	if _, err := f.store.Initiate(t.Context(), transfer.ID); err != nil {
		t.Fatalf("second Initiate() error = %v", err)
	}
	if got := countNotifications(t, f, "disbursement_receipt"); got != 2 {
		t.Errorf("disbursement_receipt notifications after replay = %d, want 2", got)
	}

	// The settlement decides the owning Split Execution: it leaves pending
	// and announces its outcome once (spec §13: split completed is in-app).
	assertExecutionStatus(t, f, "successful")
	if got := countNotifications(t, f, "split_completed"); got != 1 {
		t.Errorf("split_completed notifications = %d, want 1 in-app row", got)
	}
}

// A transfer the provider refuses outright stops, tells the User what to fix,
// and returns the committed money to their Salary Account (story 72).
func TestTerminalFailureReturnsTheMoney(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.QueueTransferResult(provider.TransferResult{
		Status:        provider.TransferFailed,
		FailureReason: "invalid_account_number",
	})

	failed, err := f.store.Initiate(t.Context(), transfer.ID)
	if err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}
	if failed.Status != transfers.StatusFailed {
		t.Errorf("status = %q, want %q", failed.Status, transfers.StatusFailed)
	}
	if failed.FailureReason != "invalid_account_number" {
		t.Errorf("failure reason = %q, want %q", failed.FailureReason, "invalid_account_number")
	}
	if failed.FailureMessage == "" {
		t.Error("a terminal failure must carry an actionable message")
	}

	// The initiation debit and the reversal credit cancel out.
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, 0)
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 0)

	// The failed disbursement decides the Split Execution and tells the
	// User the outcome (spec §13: split failed is in-app).
	assertExecutionStatus(t, f, "failed")
	if got := countNotifications(t, f, "split_failed"); got != 1 {
		t.Errorf("split_failed notifications = %d, want 1 in-app row", got)
	}
}

// A transient provider failure retries on its own: the Transfer waits for the
// backoff, keeps the provider reference it already used, and stays committed
// while it waits.
func TestTransientFailureIsRetriedWithTheSameReference(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.QueueTransferResult(provider.TransferResult{
		Status:        provider.TransferFailed,
		FailureReason: "rate_limit_exceeded",
	})

	retrying, err := f.store.Initiate(t.Context(), transfer.ID)
	if err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}
	if retrying.Status != transfers.StatusRetrying {
		t.Fatalf("status = %q, want %q", retrying.Status, transfers.StatusRetrying)
	}
	if retrying.ProviderReference != transfer.ProviderReference {
		t.Errorf("provider reference changed to %q, want %q", retrying.ProviderReference, transfer.ProviderReference)
	}
	if retrying.NextAttemptAt == nil || retrying.NextAttemptAt.After(time.Now().Add(90*time.Second)) {
		t.Errorf("next attempt = %v, want within the first backoff window", retrying.NextAttemptAt)
	}

	// The money is still committed while the Transfer waits: the provider may
	// settle an attempt it has not reported on.
	assertBalance(t, f, "TRANSFERS_PAYABLE", 250_000)
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, -250_000)

	// Nothing is due yet, so a sweep before the backoff leaves it alone.
	before, err := f.store.RetryDue(t.Context(), time.Now(), 10)
	if err != nil {
		t.Fatalf("RetryDue() error = %v", err)
	}
	if len(before) != 0 {
		t.Errorf("sweep before the backoff ran %d transfers, want 0", len(before))
	}

	// Once due, the attempt is made again under the same reference.
	retried, err := f.store.RetryDue(t.Context(), time.Now().Add(2*time.Minute), 10)
	if err != nil {
		t.Fatalf("RetryDue() error = %v", err)
	}
	if len(retried) != 1 {
		t.Fatalf("sweep ran %d transfers, want 1", len(retried))
	}
	if retried[0].Status != transfers.StatusSuccess {
		t.Errorf("status after retry = %q, want %q", retried[0].Status, transfers.StatusSuccess)
	}
	if retried[0].ProviderReference != transfer.ProviderReference {
		t.Errorf("retried under reference %q, want %q", retried[0].ProviderReference, transfer.ProviderReference)
	}
	if f.payment.InitiateTransferCalls() != 2 {
		t.Errorf("provider calls = %d, want 2", f.payment.InitiateTransferCalls())
	}
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 250_000)
}

// Retries back off 1 minute, 5 minutes, 15 minutes, then 1 hour (spec §10).
func TestRetryBackoffFollowsTheSchedule(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.SetTransferError(provider.ErrProviderUnavailable)

	start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	want := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}

	current, err := f.store.InitiateAt(t.Context(), transfer.ID, start)
	if err != nil {
		t.Fatalf("InitiateAt() error = %v", err)
	}
	for i, delay := range want {
		if current.NextAttemptAt == nil {
			t.Fatalf("attempt %d scheduled no next attempt", i+1)
		}
		if got := current.NextAttemptAt.Sub(previousAttempt(start, i, want)); got != delay {
			t.Errorf("attempt %d backs off %v, want %v", i+1, got, delay)
		}
		if current.Status != transfers.StatusRetrying {
			t.Fatalf("attempt %d status = %q, want %q", i+1, current.Status, transfers.StatusRetrying)
		}
		due := *current.NextAttemptAt
		ran, err := f.store.RetryDue(t.Context(), due, 10)
		if err != nil {
			t.Fatalf("RetryDue() error = %v", err)
		}
		if len(ran) != 1 {
			t.Fatalf("attempt %d: sweep ran %d transfers, want 1", i+1, len(ran))
		}
		current = ran[0]
	}
}

// previousAttempt is the moment attempt number n+1 was made.
func previousAttempt(start time.Time, index int, want []time.Duration) time.Time {
	at := start
	for i := 0; i < index; i++ {
		at = at.Add(want[i])
	}
	return at
}

// After five attempts a Transfer stops retrying on its own and says why, so the
// User can act instead of watching it fail forever.
func TestAutomaticRetriesStopAfterMaxAttempts(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.SetTransferError(provider.ErrProviderUnavailable)

	start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	current, err := f.store.InitiateAt(t.Context(), transfer.ID, start)
	if err != nil {
		t.Fatalf("InitiateAt() error = %v", err)
	}
	for i := 0; i < 10 && current.Status == transfers.StatusRetrying; i++ {
		ran, err := f.store.RetryDue(t.Context(), current.NextAttemptAt.Add(time.Hour), 10)
		if err != nil {
			t.Fatalf("RetryDue() error = %v", err)
		}
		if len(ran) == 0 {
			break
		}
		current = ran[0]
	}

	if current.Status != transfers.StatusFailed {
		t.Errorf("status = %q, want %q", current.Status, transfers.StatusFailed)
	}
	if current.Attempts != transfers.MaxAttempts {
		t.Errorf("attempts = %d, want %d", current.Attempts, transfers.MaxAttempts)
	}
	if current.FailureReason != transfers.ReasonAttemptsExhausted {
		t.Errorf("failure reason = %q, want %q", current.FailureReason, transfers.ReasonAttemptsExhausted)
	}
	if current.FailureMessage == "" {
		t.Error("an exhausted transfer must tell the User what to do")
	}
	if calls := f.payment.InitiateTransferCalls(); calls != transfers.MaxAttempts {
		t.Errorf("provider calls = %d, want %d", calls, transfers.MaxAttempts)
	}
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, 0)
}

// An attempt the provider never answered for is looked up before it is tried
// again, so a payment that already landed is not sent a second time.
func TestUncertainTransferIsReconciledBeforeItIsRetried(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.SetTransferError(provider.ErrProviderUnavailable)

	start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	current, err := f.store.InitiateAt(t.Context(), transfer.ID, start)
	if err != nil {
		t.Fatalf("InitiateAt() error = %v", err)
	}
	if !current.Uncertain {
		t.Fatal("an unanswered attempt must be marked uncertain")
	}

	// The provider did take the money; the lookup is what says so.
	f.payment.SetTransferError(nil)
	f.payment.QueueLookupResult(provider.TransferResult{Status: provider.TransferSuccess})

	ran, err := f.store.RetryDue(t.Context(), *current.NextAttemptAt, 10)
	if err != nil {
		t.Fatalf("RetryDue() error = %v", err)
	}
	if len(ran) != 1 {
		t.Fatalf("sweep ran %d transfers, want 1", len(ran))
	}
	if ran[0].Status != transfers.StatusSuccess {
		t.Errorf("status = %q, want %q", ran[0].Status, transfers.StatusSuccess)
	}
	if calls := f.payment.InitiateTransferCalls(); calls != 1 {
		t.Errorf("provider calls = %d, want 1: a settled transfer must not be sent again", calls)
	}
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 250_000)
}

// A transfer.success callback settles the Transfer and posts the money out of
// TRANSFERS_PAYABLE; redelivering the same event does nothing twice.
func TestTransferSuccessWebhookSettlesOnce(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)

	event := provider.PaymentEvent{
		EventID:     "evt_1",
		Type:        "transfer.success",
		Reference:   transfer.ProviderReference,
		AmountMinor: 250_000,
		Currency:    "NGN",
	}
	outcome, err := f.store.ApplyWebhook(t.Context(), event)
	if err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	if outcome.State != transfers.WebhookApplied {
		t.Fatalf("state = %q, want %q", outcome.State, transfers.WebhookApplied)
	}
	if outcome.Transfer.Status != transfers.StatusSuccess {
		t.Errorf("status = %q, want %q", outcome.Transfer.Status, transfers.StatusSuccess)
	}
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 250_000)
	if got := countNotifications(t, f, "disbursement_receipt"); got != 2 {
		t.Errorf("disbursement_receipt notifications = %d, want 2 (email + in-app)", got)
	}

	// Paystack redelivers. A replay is acknowledged, not applied twice.
	replay, err := f.store.ApplyWebhook(t.Context(), event)
	if err != nil {
		t.Fatalf("ApplyWebhook() replay error = %v", err)
	}
	if replay.State != transfers.WebhookDuplicate {
		t.Errorf("replay state = %q, want %q", replay.State, transfers.WebhookDuplicate)
	}
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 250_000)
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	if got := countNotifications(t, f, "disbursement_receipt"); got != 2 {
		t.Errorf("disbursement_receipt notifications after replay = %d, want 2", got)
	}
	assertExecutionStatus(t, f, "successful")
	if got := countNotifications(t, f, "split_completed"); got != 1 {
		t.Errorf("split_completed notifications = %d, want 1 in-app row", got)
	}
}

// A transfer.failed callback stops the Transfer and gives the committed money
// back to the User's Salary Account.
func TestTransferFailedWebhookReturnsTheMoney(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)

	outcome, err := f.store.ApplyWebhook(t.Context(), provider.PaymentEvent{
		EventID:     "evt_failed",
		Type:        "transfer.failed",
		Reference:   transfer.ProviderReference,
		AmountMinor: 250_000,
		Currency:    "NGN",
	})
	if err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	if outcome.State != transfers.WebhookApplied {
		t.Fatalf("state = %q, want %q", outcome.State, transfers.WebhookApplied)
	}
	if outcome.Transfer.Status != transfers.StatusFailed {
		t.Errorf("status = %q, want %q", outcome.Transfer.Status, transfers.StatusFailed)
	}
	if outcome.Transfer.FailureReason == "" {
		t.Error("a failed transfer must carry a reason")
	}
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, 0)
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 0)
	assertExecutionStatus(t, f, "failed")
	if got := countNotifications(t, f, "split_failed"); got != 1 {
		t.Errorf("split_failed notifications = %d, want 1 in-app row", got)
	}
}

// A transfer.reversed callback after settlement takes the money back: the
// beneficiary's bank sent it back, so the User is owed it again.
func TestTransferReversedWebhookReturnsSettledMoney(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)

	_, err := f.store.ApplyWebhook(t.Context(), provider.PaymentEvent{
		EventID:     "evt_ok",
		Type:        "transfer.success",
		Reference:   transfer.ProviderReference,
		AmountMinor: 250_000,
	})
	if err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 250_000)

	outcome, err := f.store.ApplyWebhook(t.Context(), provider.PaymentEvent{
		EventID:     "evt_reversed",
		Type:        "transfer.reversed",
		Reference:   transfer.ProviderReference,
		AmountMinor: 250_000,
	})
	if err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	if outcome.State != transfers.WebhookApplied {
		t.Fatalf("state = %q, want %q", outcome.State, transfers.WebhookApplied)
	}
	if outcome.Transfer.Status != transfers.StatusFailed {
		t.Errorf("status = %q, want %q", outcome.Transfer.Status, transfers.StatusFailed)
	}
	if outcome.Transfer.FailureReason != transfers.ReasonReversed {
		t.Errorf("failure reason = %q, want %q", outcome.Transfer.FailureReason, transfers.ReasonReversed)
	}
	// The settlement is undone and the money is owed to the User again.
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 0)
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, 0)
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
}

// A settlement the provider reports after PaySplit stopped watching is still
// honoured: the money leaves TRANSFERS_PAYABLE and the Transfer succeeds.
func TestReconciliationSettlesALateSuccess(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.QueueTransferResult(provider.TransferResult{Status: provider.TransferProcessing})
	if _, err := f.store.Initiate(t.Context(), transfer.ID); err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}
	if got, _ := f.store.Get(t.Context(), transfer.ID); got.Status != transfers.StatusProcessing {
		t.Fatalf("status = %q, want %q before the late settlement", got.Status, transfers.StatusProcessing)
	}

	f.payment.QueueLookupResult(provider.TransferResult{Status: provider.TransferSuccess})
	ran, err := f.store.Reconcile(t.Context(), time.Now(), 10)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if len(ran) != 1 || ran[0].Status != transfers.StatusSuccess {
		t.Fatalf("reconciled = %+v, want one settled transfer", ran)
	}
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 250_000)
	assertExecutionStatus(t, f, "successful")
	if got := countNotifications(t, f, "split_completed"); got != 1 {
		t.Errorf("split_completed notifications = %d, want 1 in-app row", got)
	}
}

// Money PaySplit holds in TRANSFERS_PAYABLE for an attempt the provider has no
// record of is a mismatch: it raises an issue an operator can investigate and
// alerts the User, and leaves the money where it is.
func TestReconciliationRecordsAnUnsettledTransfer(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)

	// Simulate a process that asked the provider and died before the answer
	// came back: the Transfer is in flight, the provider never saw it.
	if _, err := f.pool.Exec(t.Context(),
		`UPDATE transfers SET status = 'processing', initiated_at = now(), attempts = 1 WHERE id = $1`,
		transfer.ID); err != nil {
		t.Fatalf("stage in-flight transfer: %v", err)
	}

	if _, err := f.store.Reconcile(t.Context(), time.Now(), 10); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}

	var issues int
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM reconciliation_issues
		 WHERE transfer_id = $1 AND kind = 'transfer_unsettled' AND status = 'open'`,
		transfer.ID).Scan(&issues); err != nil {
		t.Fatalf("count issues: %v", err)
	}
	if issues != 1 {
		t.Errorf("open reconciliation issues = %d, want 1", issues)
	}
	var alerts int
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = 'reconciliation_mismatch'`,
		userID).Scan(&alerts); err != nil {
		t.Fatalf("count alerts: %v", err)
	}
	if alerts != 1 {
		t.Errorf("alerts = %d, want 1", alerts)
	}

	// Polling again must not raise a second issue for the same mismatch.
	if _, err := f.store.Reconcile(t.Context(), time.Now(), 10); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM reconciliation_issues WHERE transfer_id = $1`,
		transfer.ID).Scan(&issues); err != nil {
		t.Fatalf("count issues: %v", err)
	}
	if issues != 1 {
		t.Errorf("reconciliation issues after a second poll = %d, want 1", issues)
	}

	// The money is untouched until someone resolves the mismatch.
	assertBalance(t, f, "TRANSFERS_PAYABLE", 250_000)
}

// A User who has fixed the beneficiary's details can run a failed Transfer
// again. It goes out under the same provider reference, so it can never become
// a second payment to the same beneficiary.
func TestManualRetryRunsAFailedTransferAgain(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.QueueTransferResult(provider.TransferResult{
		Status:        provider.TransferFailed,
		FailureReason: "invalid_account_number",
	})
	if _, err := f.store.Initiate(t.Context(), transfer.ID); err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}
	// The money is back with the User.
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, 0)

	f.payment.QueueTransferResult(provider.TransferResult{Status: provider.TransferSuccess})
	retried, err := f.store.ManualRetry(t.Context(), userID, transfer.ID)
	if err != nil {
		t.Fatalf("ManualRetry() error = %v", err)
	}
	if retried.Status != transfers.StatusSuccess {
		t.Errorf("status = %q, want %q", retried.Status, transfers.StatusSuccess)
	}
	if retried.ProviderReference != transfer.ProviderReference {
		t.Errorf("manual retry used reference %q, want %q", retried.ProviderReference, transfer.ProviderReference)
	}
	if calls := f.payment.InitiateTransferCalls(); calls != 2 {
		t.Errorf("provider calls = %d, want 2", calls)
	}
	// The money was committed again and has now settled.
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, -250_000)
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 250_000)

	// The failed run became successful through the Transfer's own retry, so
	// the User gets the completion alert the final outcome deserves.
	assertExecutionStatus(t, f, "successful")
	if got := countNotifications(t, f, "split_failed"); got != 1 {
		t.Errorf("split_failed notifications = %d, want 1 from the terminal failure", got)
	}
	if got := countNotifications(t, f, "split_completed"); got != 1 {
		t.Errorf("split_completed notifications = %d, want 1 after the retry", got)
	}
	if got := countNotifications(t, f, "disbursement_receipt"); got != 2 {
		t.Errorf("disbursement_receipt notifications = %d, want 2 from the retried settlement", got)
	}
}

// A Transfer that settled is not something a User can pay again.
func TestManualRetryRefusesASettledTransfer(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	if _, err := f.store.Initiate(t.Context(), transfer.ID); err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}

	if _, err := f.store.ManualRetry(t.Context(), userID, transfer.ID); !errors.Is(err, transfers.ErrNotRetryable) {
		t.Errorf("ManualRetry() error = %v, want %v", err, transfers.ErrNotRetryable)
	}
	if calls := f.payment.InitiateTransferCalls(); calls != 1 {
		t.Errorf("provider calls = %d, want 1", calls)
	}
}

// One User's Transfer is not another's to retry.
func TestManualRetryIsScopedToItsOwner(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.QueueTransferResult(provider.TransferResult{
		Status:        provider.TransferFailed,
		FailureReason: "invalid_account_number",
	})
	if _, err := f.store.Initiate(t.Context(), transfer.ID); err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}

	if _, err := f.store.ManualRetry(t.Context(), "u_someone_else", transfer.ID); !errors.Is(err, transfers.ErrNotFound) {
		t.Errorf("ManualRetry() error = %v, want %v", err, transfers.ErrNotFound)
	}
}

func assertBalance(t *testing.T, f *fixture, account string, want int64) {
	t.Helper()
	got, err := f.ledger.Balance(t.Context(), account)
	if err != nil {
		t.Fatalf("balance of %s: %v", account, err)
	}
	if got != want {
		t.Errorf("%s balance = %d, want %d", account, got, want)
	}
}

func countNotifications(t *testing.T, f *fixture, eventKey string) int {
	t.Helper()
	var count int
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = $2`,
		userID, eventKey).Scan(&count); err != nil {
		t.Fatalf("count %s notifications: %v", eventKey, err)
	}
	return count
}

func assertExecutionStatus(t *testing.T, f *fixture, want string) {
	t.Helper()
	var got string
	if err := f.pool.QueryRow(t.Context(),
		`SELECT status FROM split_executions WHERE id = 'se_1'`).Scan(&got); err != nil {
		t.Fatalf("read split execution: %v", err)
	}
	if got != want {
		t.Errorf("split execution status = %q, want %q", got, want)
	}
}

// Two scheduler workers must not both hand the same due Transfer to the
// provider: the claim takes it out of the schedule it was picked from.
func TestRetryDueClaimsEachTransferOnce(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	if _, err := f.pool.Exec(t.Context(),
		`UPDATE transfers SET status = $2, next_attempt_at = $3 WHERE id = $1`,
		transfer.ID, transfers.StatusRetrying, time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("park transfer: %v", err)
	}
	f.payment.QueueTransferResult(provider.TransferResult{Status: provider.TransferSuccess})

	due, err := f.store.RetryDue(t.Context(), time.Now(), 10)
	if err != nil {
		t.Fatalf("RetryDue() error = %v", err)
	}
	if len(due) != 1 {
		t.Fatalf("RetryDue() returned %d transfers, want 1", len(due))
	}

	// A second sweep inside the same window finds nothing left to claim.
	again, err := f.store.RetryDue(t.Context(), time.Now(), 10)
	if err != nil {
		t.Fatalf("second RetryDue() error = %v", err)
	}
	if len(again) != 0 {
		t.Errorf("second sweep claimed %d transfers, want 0", len(again))
	}
	if calls := f.payment.InitiateTransferCalls(); calls != 1 {
		t.Errorf("provider calls = %d, want 1", calls)
	}
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
}

// A reversal arrives for a Transfer the provider had already reported as
// settled: the settlement is undone once, and no money is credited twice.
func TestReversalOfASettledTransferCreditsTheUserOnce(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.QueueTransferResult(provider.TransferResult{Status: provider.TransferSuccess})
	if _, err := f.store.Initiate(t.Context(), transfer.ID); err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, -250_000)

	outcome, err := f.store.ApplyWebhook(t.Context(), provider.PaymentEvent{
		EventID:     "evt-reversed",
		Type:        transfers.EventTransferReversed,
		Reference:   transfer.ProviderReference,
		AmountMinor: transfer.AmountMinor,
	})
	if err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}
	if outcome.State != transfers.WebhookApplied {
		t.Fatalf("webhook state = %q, want %q", outcome.State, transfers.WebhookApplied)
	}
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, 0)
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 0)

	// The split run was already finalized when its Transfer settled. A later
	// bank reversal is the Transfer's own failure, not a second split
	// outcome, so it does not reopen the execution or contradict the alert.
	assertExecutionStatus(t, f, "successful")
	if got := countNotifications(t, f, "split_completed"); got != 1 {
		t.Errorf("split_completed notifications = %d, want 1 from the settlement", got)
	}
	if got := countNotifications(t, f, "split_failed"); got != 0 {
		t.Errorf("split_failed notifications after reversal = %d, want 0", got)
	}

	// The provider sends the failure callback that usually follows.
	if _, err := f.store.ApplyWebhook(t.Context(), provider.PaymentEvent{
		EventID:     "evt-failed-after-reversal",
		Type:        transfers.EventTransferFailed,
		Reference:   transfer.ProviderReference,
		AmountMinor: transfer.AmountMinor,
	}); err != nil {
		t.Fatalf("ApplyWebhook() after reversal error = %v", err)
	}
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, 0)
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
}

// A Transfer that settled, was reversed, and was retried manually settles again:
// the second campaign posts under its own reference instead of colliding with
// the settlement already on the books.
func TestManualRetryAfterAReversalSettlesAgain(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)
	f.payment.QueueTransferResult(provider.TransferResult{Status: provider.TransferSuccess})
	if _, err := f.store.Initiate(t.Context(), transfer.ID); err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}
	if _, err := f.store.ApplyWebhook(t.Context(), provider.PaymentEvent{
		EventID:     "evt-reversed-2",
		Type:        transfers.EventTransferReversed,
		Reference:   transfer.ProviderReference,
		AmountMinor: transfer.AmountMinor,
	}); err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}

	f.payment.QueueTransferResult(provider.TransferResult{Status: provider.TransferSuccess})
	retried, err := f.store.ManualRetry(t.Context(), userID, transfer.ID)
	if err != nil {
		t.Fatalf("ManualRetry() after a reversal error = %v", err)
	}
	if retried.Status != transfers.StatusSuccess {
		t.Errorf("status = %q, want %q", retried.Status, transfers.StatusSuccess)
	}
	assertBalance(t, f, "SALARY_ACCOUNT:"+userID, -250_000)
	assertBalance(t, f, "TRANSFERS_PAYABLE", 0)
	assertBalance(t, f, "PROVIDER_SETTLEMENT", 250_000)

	// The retry settles again, but the run's outcome is still successful, so
	// the User is not sent a duplicate completion alert.
	assertExecutionStatus(t, f, "successful")
	if got := countNotifications(t, f, "split_completed"); got != 1 {
		t.Errorf("split_completed notifications = %d, want 1 for the run", got)
	}
	if got := countNotifications(t, f, "split_failed"); got != 0 {
		t.Errorf("split_failed notifications = %d, want 0", got)
	}
	// Each settlement is a disbursement with its own mandatory receipt.
	if got := countNotifications(t, f, "disbursement_receipt"); got != 4 {
		t.Errorf("disbursement_receipt notifications = %d, want 4 (two campaigns, email + in-app)", got)
	}
}

// TestReconciliationDoesNotFlagAnUncertainRetryTransfer verifies that a
// Transfer in 'retrying' state with uncertain=true does NOT raise a
// transfer_unsettled issue. The provider never saw the attempt because the
// HTTP call failed before reaching it; the next retry will go through
// reconcileBeforeRetry to resolve the uncertainty. Raising an issue here
// would be a false positive (defect 4).
func TestReconciliationDoesNotFlagAnUncertainRetryTransfer(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)

	// Simulate: claimAttempt committed (attempts=1, initiated_at set, status=processing),
	// then the provider call failed with a retryable error, so scheduleRetry ran:
	// status='retrying', uncertain=true, next_attempt_at in the future.
	if _, err := f.pool.Exec(t.Context(),
		`UPDATE transfers
		 SET status = 'retrying', attempts = 1, initiated_at = now(),
		     uncertain = true, next_attempt_at = now() + interval '1 minute',
		     failure_reason = 'timeout', failure_message = 'request timed out'
		 WHERE id = $1`,
		transfer.ID); err != nil {
		t.Fatalf("stage retrying transfer: %v", err)
	}

	// Reconcile polls the provider. The provider has no record because the
	// call never reached it.
	if _, err := f.store.Reconcile(t.Context(), time.Now(), 10); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}

	var issues int
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM reconciliation_issues
		 WHERE transfer_id = $1 AND kind = 'transfer_unsettled'`,
		transfer.ID).Scan(&issues); err != nil {
		t.Fatalf("count issues: %v", err)
	}
	if issues != 0 {
		t.Errorf("transfer_unsettled issues = %d, want 0 (provider never saw the attempt; retry will reconcile it)", issues)
	}
}

// TestTransferFailedWebhookRaisesANotification verifies that a terminal failure
// reported via webhook raises an in-app notification (spec §13: Failed Transfer
// → in-app yes, mandatory).
func TestTransferFailedWebhookRaisesANotification(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)

	if _, err := f.store.ApplyWebhook(t.Context(), provider.PaymentEvent{
		EventID:     "evt_failed_notify",
		Type:        transfers.EventTransferFailed,
		Reference:   transfer.ProviderReference,
		AmountMinor: 250_000,
		Currency:    "NGN",
	}); err != nil {
		t.Fatalf("ApplyWebhook() error = %v", err)
	}

	// The matrix event writes both channels: one email row for the worker
	// and one in-app row (spec §13: Failed Transfer is email yes, in-app yes).
	var count int
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = 'transfer_failed'`,
		userID).Scan(&count); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if count != 2 {
		t.Errorf("transfer_failed notifications = %d, want 2 (email + in-app)", count)
	}
}

// TestTransferTerminalFailureRaisesANotification verifies that a terminal
// failure applied via the provider call (not webhook) also raises the
// mandatory in-app notification.
func TestTransferTerminalFailureRaisesANotification(t *testing.T) {
	f := newFixture(t)
	transfer := f.recordInitiation(t, 250_000)

	// Queue a non-retryable failure so Initiate calls fail().
	f.payment.QueueTransferResult(provider.TransferResult{
		Status:        provider.TransferFailed,
		FailureReason: "invalid_account_number",
	})

	if _, err := f.store.Initiate(t.Context(), transfer.ID); err != nil {
		t.Fatalf("Initiate() error = %v", err)
	}

	// The matrix event writes both channels: one email row for the worker
	// and one in-app row (spec §13: Failed Transfer is email yes, in-app yes).
	var count int
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = 'transfer_failed'`,
		userID).Scan(&count); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if count != 2 {
		t.Errorf("transfer_failed notifications = %d, want 2 (email + in-app)", count)
	}
}
