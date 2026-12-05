package ledger

import (
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// TestDatabaseRejectsUnbalancedEntryAtCommit proves the deferred constraint
// trigger, not the Go validation in Post, is what refuses an unbalanced entry.
// The postings are written directly so the guard cannot mask a missing trigger.
func TestDatabaseRejectsUnbalancedEntryAtCommit(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`INSERT INTO journal_entries (id, reference) VALUES ('je_probe', 'salary-receipt:probe')`); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO ledger_postings (id, entry_id, account, direction, amount_minor) VALUES
		 ('lp_probe_1', 'je_probe', 'PROVIDER_SETTLEMENT', 'debit', 100),
		 ('lp_probe_2', 'je_probe', 'SALARY_ACCOUNT:user-1', 'credit', 99)`); err != nil {
		t.Fatalf("insert postings: %v", err)
	}

	if err := tx.Commit(ctx); err == nil {
		t.Fatal("Commit() = nil, want the deferred trigger to reject the unbalanced entry")
	}
}

// TestDatabaseRejectsEmptyEntry proves an entry with no postings cannot commit:
// "balanced" with nothing in it would otherwise be a way to open an entry and
// feed it postings afterwards.
func TestDatabaseRejectsEmptyEntry(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`INSERT INTO journal_entries (id, reference) VALUES ('je_empty', 'salary-receipt:empty')`); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	if err := tx.Commit(ctx); err == nil {
		t.Fatal("Commit() = nil, want an entry with no postings rejected")
	}
}

// TestDatabaseRejectsPostingAddedAfterCommit closes the hole in a check that
// only fires on journal_entries: a third posting added after a balanced entry
// committed would leave a permanently unbalanced entry.
func TestDatabaseRejectsPostingAddedAfterCommit(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`INSERT INTO journal_entries (id, reference) VALUES ('je_late', 'salary-receipt:late')`); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO ledger_postings (id, entry_id, account, direction, amount_minor) VALUES
		 ('lp_late_1', 'je_late', 'PROVIDER_SETTLEMENT', 'debit', 100),
		 ('lp_late_2', 'je_late', 'SALARY_ACCOUNT:user-1', 'credit', 100)`); err != nil {
		t.Fatalf("insert postings: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}

	later, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	defer func() { _ = later.Rollback(ctx) }()
	if _, err := later.Exec(ctx,
		`INSERT INTO ledger_postings (id, entry_id, account, direction, amount_minor)
		 VALUES ('lp_late_3', 'je_late', 'PROVIDER_SETTLEMENT', 'debit', 1)`); err != nil {
		t.Fatalf("insert extra posting: %v", err)
	}
	if err := later.Commit(ctx); err == nil {
		t.Fatal("Commit() = nil, want a posting added after commit rejected")
	}
}

// TestDatabaseIsAppendOnly proves a committed entry cannot be rewritten or
// removed: ADR 0006 requires a correction to be a new reversing entry.
func TestDatabaseIsAppendOnly(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`INSERT INTO journal_entries (id, reference) VALUES ('je_ao', 'salary-receipt:append-only')`); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO ledger_postings (id, entry_id, account, direction, amount_minor) VALUES
		 ('lp_ao_1', 'je_ao', 'PROVIDER_SETTLEMENT', 'debit', 100),
		 ('lp_ao_2', 'je_ao', 'SALARY_ACCOUNT:user-1', 'credit', 100)`); err != nil {
		t.Fatalf("insert postings: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}

	for _, mutation := range []struct{ name, query string }{
		{"update a posting", `UPDATE ledger_postings SET amount_minor = 999 WHERE id = 'lp_ao_1'`},
		{"delete a posting", `DELETE FROM ledger_postings WHERE id = 'lp_ao_1'`},
		{"delete an entry", `DELETE FROM journal_entries WHERE id = 'je_ao'`},
	} {
		mtx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("Begin() error = %v", err)
		}
		_, err = mtx.Exec(ctx, mutation.query)
		commitErr := mtx.Commit(ctx)
		_ = mtx.Rollback(ctx)
		if err == nil && commitErr == nil {
			t.Errorf("%s: succeeded, want the ledger to reject the mutation", mutation.name)
		}
	}

	balance, err := NewStore(pool).Balance(ctx, "SALARY_ACCOUNT:user-1")
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 100 {
		t.Errorf("balance = %d, want 100 unchanged by the rejected mutations", balance)
	}
}
