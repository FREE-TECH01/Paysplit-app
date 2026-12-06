// Package history_test verifies the transaction history projection through
// its public interface: a User sees only their own movements, paginated by
// cursor and filterable, with detail and statements that reconcile to the
// Ledger (issue 14).
package history_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/history"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

const (
	adaID = "u_ada"
	benID = "u_ben"
)

func newFixture(t *testing.T) (*history.Store, *pgxpool.Pool, *ledger.Store) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	for _, u := range []struct{ id, email string }{
		{adaID, "ada@example.com"}, {benID, "ben@example.com"},
	} {
		if _, err := pool.Exec(t.Context(),
			`INSERT INTO users (id, first_name, last_name, email, password_hash)
			 VALUES ($1, 'F', 'L', $2, 'hash')`, u.id, u.email); err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}
	return history.NewStore(pool), pool, ledger.NewStore(pool)
}

func post(t *testing.T, ledgerStore *ledger.Store, entry ledger.Entry) {
	t.Helper()
	if err := ledgerStore.Post(t.Context(), entry); err != nil {
		t.Fatalf("post journal entry %q: %v", entry.Reference, err)
	}
}

func salaryCredit(t *testing.T, ledgerStore *ledger.Store, ref string, amount int64) {
	t.Helper()
	post(t, ledgerStore, ledger.Entry{
		Reference: ref, Description: "Salary received",
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: amount},
			{Account: "SALARY_ACCOUNT:" + adaID, Direction: ledger.Credit, AmountMinor: amount},
		},
	})
}

// TestTransactionsListsOnlyTheUsersMovements covers story 81: a User's history
// shows their own movements — salary credits, wallet allocations, and transfer
// events that touch their accounts — and never another User's.
func TestTransactionsListsOnlyTheUsersMovements(t *testing.T) {
	store, pool, ledgerStore := newFixture(t)
	salaryCredit(t, ledgerStore, "salary-receipt:paystack:ps_1", 100000)

	if _, err := pool.Exec(t.Context(),
		`INSERT INTO wallets (id, user_id, name) VALUES ('w_ada', $1, 'Ada wallet')`, adaID); err != nil {
		t.Fatalf("seed wallet: %v", err)
	}
	post(t, ledgerStore, ledger.Entry{
		Reference: "wallet-allocation:se_1:al_1", Description: "wallet allocation",
		Postings: []ledger.Posting{
			{Account: "SALARY_ACCOUNT:" + adaID, Direction: ledger.Debit, AmountMinor: 30000},
			{Account: "WALLET:w_ada", Direction: ledger.Credit, AmountMinor: 30000},
		},
	})
	// Ben's movement must not appear for Ada.
	post(t, ledgerStore, ledger.Entry{
		Reference: "salary-receipt:paystack:ps_ben", Description: "Salary received",
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: 50000},
			{Account: "SALARY_ACCOUNT:" + benID, Direction: ledger.Credit, AmountMinor: 50000},
		},
	})

	transactions, err := store.Transactions(t.Context(), adaID, history.Filter{}, nil, 50)
	if err != nil {
		t.Fatalf("Transactions() error = %v", err)
	}
	if len(transactions) != 2 {
		t.Fatalf("transactions = %d, want 2; got %+v", len(transactions), transactions)
	}
	for _, tr := range transactions {
		if tr.Direction == "in" && tr.AmountMinor == 100000 {
			// the salary credit
		} else if tr.Direction == "out" && tr.AmountMinor == 30000 {
			// the wallet allocation
		} else {
			t.Errorf("unexpected transaction %+v", tr)
		}
		if tr.Currency != "NGN" {
			t.Errorf("currency = %q, want NGN", tr.Currency)
		}
	}
}

// TestTransactionsPaginateByCursor covers story 81: pages walk the history by
// keyset cursor without skipping or repeating a movement.
func TestTransactionsPaginateByCursor(t *testing.T) {
	store, _, ledgerStore := newFixture(t)
	for i := 0; i < 5; i++ {
		salaryCredit(t, ledgerStore, "salary-receipt:paystack:ps_"+string(rune('a'+i)), int64(10000+i))
	}

	first, err := store.Transactions(t.Context(), adaID, history.Filter{}, nil, 2)
	if err != nil {
		t.Fatalf("Transactions() error = %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("first page = %d, want 2", len(first))
	}
	second, err := store.Transactions(t.Context(), adaID, history.Filter{}, &history.Cursor{
		CreatedAt: first[1].CreatedAt, ID: first[1].ID,
	}, 2)
	if err != nil {
		t.Fatalf("Transactions() error = %v", err)
	}
	if len(second) != 2 {
		t.Fatalf("second page = %d, want 2", len(second))
	}
	for _, tr := range second {
		for _, seen := range first {
			if tr.ID == seen.ID {
				t.Errorf("transaction %s repeated across pages", tr.ID)
			}
		}
	}
}

// TestTransactionsFilterByDirectionAndPeriod covers story 81: history filters
// by direction and by a created-at period.
func TestTransactionsFilterByDirectionAndPeriod(t *testing.T) {
	store, _, ledgerStore := newFixture(t)
	salaryCredit(t, ledgerStore, "salary-receipt:paystack:ps_in", 100000)
	post(t, ledgerStore, ledger.Entry{
		Reference: "transfer-initiated:tr_x:1", Description: "transfer initiation",
		Postings: []ledger.Posting{
			{Account: "SALARY_ACCOUNT:" + adaID, Direction: ledger.Debit, AmountMinor: 40000},
			{Account: "TRANSFERS_PAYABLE", Direction: ledger.Credit, AmountMinor: 40000},
		},
	})

	out, err := store.Transactions(t.Context(), adaID, history.Filter{Direction: "out"}, nil, 50)
	if err != nil {
		t.Fatalf("Transactions() error = %v", err)
	}
	if len(out) != 1 || out[0].Direction != "out" {
		t.Fatalf("out filter = %+v, want one outbound movement", out)
	}

	cutoff := time.Now().Add(time.Hour)
	future, err := store.Transactions(t.Context(), adaID, history.Filter{From: &cutoff}, nil, 50)
	if err != nil {
		t.Fatalf("Transactions() error = %v", err)
	}
	if len(future) != 0 {
		t.Errorf("future period returned %d transactions, want 0", len(future))
	}
	// A To bound just after the entries were recorded includes them all;
	// To is exclusive, so a bound at or before their creation excludes them.
	until := time.Now().Add(time.Second)
	all, err := store.Transactions(t.Context(), adaID, history.Filter{To: &until}, nil, 50)
	if err != nil {
		t.Fatalf("Transactions() error = %v", err)
	}
	if len(all) != 2 {
		t.Errorf("period through now returned %d transactions, want 2", len(all))
	}
	before := time.Now().Add(-time.Hour)
	none, err := store.Transactions(t.Context(), adaID, history.Filter{To: &before}, nil, 50)
	if err != nil {
		t.Fatalf("Transactions() error = %v", err)
	}
	if len(none) != 0 {
		t.Errorf("period before the entries returned %d transactions, want 0", len(none))
	}
}

// TestTransactionDetailCarriesSourceDestinationAndStatus covers story 82: the
// detail of a movement names its source and destination accounts, amount,
// currency, status, and provider reference.
func TestTransactionDetailCarriesSourceDestinationAndStatus(t *testing.T) {
	store, pool, ledgerStore := newFixture(t)

	// A salary credit carries the provider reference of the salary payment.
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO salary_payments
		 (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, occurred_at)
		 VALUES ('sp_1', $1, 'paystack', 'ps_detail', '2026-01', 100000, 0, 100000, now())`, adaID); err != nil {
		t.Fatalf("seed salary payment: %v", err)
	}
	salaryCredit(t, ledgerStore, "salary-receipt:paystack:ps_detail", 100000)

	var entryID string
	if err := pool.QueryRow(t.Context(),
		`SELECT id FROM journal_entries WHERE reference = 'salary-receipt:paystack:ps_detail'`).Scan(&entryID); err != nil {
		t.Fatalf("entry id: %v", err)
	}
	tr, err := store.Transaction(t.Context(), adaID, entryID)
	if err != nil {
		t.Fatalf("Transaction() error = %v", err)
	}
	if tr.Source != "PROVIDER_SETTLEMENT" || tr.Destination != "SALARY_ACCOUNT:"+adaID {
		t.Errorf("source/destination = %s -> %s", tr.Source, tr.Destination)
	}
	if tr.AmountMinor != 100000 || tr.Currency != "NGN" || tr.Direction != "in" {
		t.Errorf("movement = %d %s %s", tr.AmountMinor, tr.Currency, tr.Direction)
	}
	if tr.ProviderReference != "ps_detail" {
		t.Errorf("provider reference = %q, want ps_detail", tr.ProviderReference)
	}
	if tr.Kind != "salary_receipt" {
		t.Errorf("kind = %q, want salary_receipt", tr.Kind)
	}

	// A transfer movement carries the Transfer's live status. The Transfer
	// hangs off a full Allocation chain, so seed the chain first.
	seedTransferChain(t, pool)
	post(t, ledgerStore, ledger.Entry{
		Reference: "transfer-initiated:tr_detail:1", Description: "transfer initiation",
		Postings: []ledger.Posting{
			{Account: "SALARY_ACCOUNT:" + adaID, Direction: ledger.Debit, AmountMinor: 40000},
			{Account: "TRANSFERS_PAYABLE", Direction: ledger.Credit, AmountMinor: 40000},
		},
	})
	var transferEntryID string
	if err := pool.QueryRow(t.Context(),
		`SELECT id FROM journal_entries WHERE reference = 'transfer-initiated:tr_detail:1'`).Scan(&transferEntryID); err != nil {
		t.Fatalf("transfer entry id: %v", err)
	}
	transferTr, err := store.Transaction(t.Context(), adaID, transferEntryID)
	if err != nil {
		t.Fatalf("Transaction() error = %v", err)
	}
	if transferTr.Status != "success" {
		t.Errorf("transfer status = %q, want success", transferTr.Status)
	}
	if transferTr.ProviderReference != "payplit-tr_detail" {
		t.Errorf("transfer provider reference = %q", transferTr.ProviderReference)
	}
}

// TestTransactionDetailIsScopedToItsOwner covers story 81: another User's
// movement does not exist for the requester.
func TestTransactionDetailIsScopedToItsOwner(t *testing.T) {
	store, pool, ledgerStore := newFixture(t)
	post(t, ledgerStore, ledger.Entry{
		Reference: "salary-receipt:paystack:ps_ben2", Description: "Salary received",
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: 50000},
			{Account: "SALARY_ACCOUNT:" + benID, Direction: ledger.Credit, AmountMinor: 50000},
		},
	})
	var entryID string
	if err := pool.QueryRow(t.Context(),
		`SELECT id FROM journal_entries WHERE reference = 'salary-receipt:paystack:ps_ben2'`).Scan(&entryID); err != nil {
		t.Fatalf("entry id: %v", err)
	}
	if _, err := store.Transaction(t.Context(), adaID, entryID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("Transaction() error = %v, want ErrNotFound", err)
	}
}

// TestStatementOpeningAndClosingReconcileWithTheLedger covers story 84: the
// statement's opening and closing balances are derived from the Ledger and
// every movement's running balance lands on the closing balance.
func TestStatementOpeningAndClosingReconcileWithTheLedger(t *testing.T) {
	store, pool, ledgerStore := newFixture(t)
	salaryCredit(t, ledgerStore, "salary-receipt:paystack:ps_st", 100000)
	post(t, ledgerStore, ledger.Entry{
		Reference: "transfer-initiated:tr_st:1", Description: "transfer initiation",
		Postings: []ledger.Posting{
			{Account: "SALARY_ACCOUNT:" + adaID, Direction: ledger.Debit, AmountMinor: 40000},
			{Account: "TRANSFERS_PAYABLE", Direction: ledger.Credit, AmountMinor: 40000},
		},
	})

	from := time.Now().Add(-48 * time.Hour)
	to := time.Now().Add(time.Hour)
	statement, err := store.Statement(t.Context(), adaID, from, to)
	if err != nil {
		t.Fatalf("Statement() error = %v", err)
	}
	if statement.OpeningBalance != 0 {
		t.Errorf("opening balance = %d, want 0", statement.OpeningBalance)
	}
	if statement.ClosingBalance != 60000 {
		t.Errorf("closing balance = %d, want 60000", statement.ClosingBalance)
	}
	if len(statement.Movements) != 2 {
		t.Fatalf("movements = %d, want 2", len(statement.Movements))
	}
	// Movements are ordered by time and the running balance ends on closing.
	last := statement.Movements[len(statement.Movements)-1]
	if last.BalanceAfter != statement.ClosingBalance {
		t.Errorf("final running balance = %d, want %d", last.BalanceAfter, statement.ClosingBalance)
	}
	// The closing balance is the Ledger's derived balance at the same moment.
	ledgerBalance, err := ledger.NewStore(pool).Balance(t.Context(), "SALARY_ACCOUNT:"+adaID)
	if err != nil {
		t.Fatalf("ledger balance: %v", err)
	}
	if ledgerBalance != statement.ClosingBalance {
		t.Errorf("ledger balance = %d, want %d", ledgerBalance, statement.ClosingBalance)
	}
}

// seedTransferChain inserts the Beneficiary → Split Rule → Split Execution →
// Allocation → Transfer chain a settled Transfer in the fixture hangs off.
func seedTransferChain(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	stmts := []struct{ sql string }{
		{`INSERT INTO beneficiaries
		     (id, user_id, name, bank_code, account_number_enc, account_number_masked)
		     VALUES ('ben_1', $1, 'Chidi', '001', decode('00', 'hex'), '****6789')`,
		},
		{`INSERT INTO split_rules
		     (id, user_id, name, destination_type, destination_id, method, amount_minor, priority, status)
		     VALUES ('r_1', $1, 'Support', 'beneficiary', 'ben_1', 'fixed', 40000, 1, 'active')`,
		},
		{`INSERT INTO split_executions
		     (id, salary_payment_id, user_id, trigger_kind, base_amount_minor, currency, status)
		     VALUES ('se_1', 'sp_1', $1, 'automatic', 100000, 'NGN', 'pending')`,
		},
		{`INSERT INTO split_allocations
		     (id, split_execution_id, split_rule_id, user_id, ordinal, rule_name,
		      destination_type, destination_id, method, fixed_minor, priority,
		      requested_amount_minor, allocated_amount_minor, status)
		     VALUES ('al_1', 'se_1', 'r_1', $1, 1, 'Support', 'beneficiary', 'ben_1', 'fixed', 40000, 1, 40000, 40000, 'pending')`,
		},
		{`INSERT INTO transfers
		     (id, allocation_id, user_id, beneficiary_id, salary_payment_id, amount_minor, currency, status, provider_reference)
		     VALUES ('tr_detail', 'al_1', $1, 'ben_1', 'sp_1', 40000, 'NGN', 'success', 'payplit-tr_detail')`,
		},
	}
	for _, s := range stmts {
		if _, err := pool.Exec(t.Context(), s.sql, adaID); err != nil {
			t.Fatalf("seed transfer chain: %v", err)
		}
	}
}

// TestStatementRejectsPeriodsOverAYear covers story 85: a range longer than
// twelve months is refused before any query runs.
func TestStatementRejectsPeriodsOverAYear(t *testing.T) {
	store, _, _ := newFixture(t)
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	if _, err := store.Statement(t.Context(), adaID, from, to); !errors.Is(err, history.ErrPeriodTooLong) {
		t.Fatalf("Statement() error = %v, want ErrPeriodTooLong", err)
	}
	// An inverted range is invalid too.
	if _, err := store.Statement(t.Context(), adaID, to, from); !errors.Is(err, history.ErrInvalidRange) {
		t.Fatalf("Statement() error = %v, want ErrInvalidRange", err)
	}
	// Exactly twelve months is allowed.
	if _, err := store.Statement(t.Context(), adaID, from, from.AddDate(1, 0, 0)); err != nil {
		t.Fatalf("Statement() at the cap error = %v", err)
	}
}
