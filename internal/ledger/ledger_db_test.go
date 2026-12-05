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
