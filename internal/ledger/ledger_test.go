package ledger_test

import (
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// salaryReceipt is the posting rule for a salary receipt: debit
// PROVIDER_SETTLEMENT, credit SALARY_ACCOUNT:{user} (spec §9).
func salaryReceipt(userID, reference string, amount int64) ledger.Entry {
	return ledger.Entry{
		Reference:   reference,
		Description: "salary credit",
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: amount},
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Credit, AmountMinor: amount},
		},
	}
}

func TestSalaryReceiptPostsEntryAndBalanceIsDerived(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()
	store := ledger.NewStore(pool)

	if err := store.Post(ctx, salaryReceipt("user-1", "salary-receipt:ps-ref-1", 25_000_00)); err != nil {
		t.Fatalf("Post() error = %v", err)
	}

	balance, err := store.Balance(ctx, "SALARY_ACCOUNT:user-1")
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	// A liability account grows with credits, so a 250,000 naira receipt is
	// 25,000,000 minor units of credit.
	if balance != 25_000_00 {
		t.Errorf("salary account balance = %d, want 2500000", balance)
	}

	settlement, err := store.Balance(ctx, "PROVIDER_SETTLEMENT")
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if settlement != -25_000_00 {
		t.Errorf("settlement balance = %d, want -2500000", settlement)
	}
}

func TestUnbalancedEntryIsRejected(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()
	store := ledger.NewStore(pool)

	entry := ledger.Entry{
		Reference: "salary-receipt:ps-ref-unbalanced",
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: 25_000_00},
			{Account: "SALARY_ACCOUNT:user-1", Direction: ledger.Credit, AmountMinor: 24_000_00},
		},
	}
	if err := store.Post(ctx, entry); err == nil {
		t.Fatal("Post() = nil error, want an unbalanced entry to be rejected")
	}

	// Nothing was written, so the derived balance stays at zero.
	balance, err := store.Balance(ctx, "SALARY_ACCOUNT:user-1")
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 0 {
		t.Errorf("balance = %d, want 0 after a rejected entry", balance)
	}
}

func TestReplayedReferenceIsRejected(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()
	store := ledger.NewStore(pool)

	if err := store.Post(ctx, salaryReceipt("user-1", "salary-receipt:ps-ref-replay", 25_000_00)); err != nil {
		t.Fatalf("Post() error = %v", err)
	}
	if err := store.Post(ctx, salaryReceipt("user-1", "salary-receipt:ps-ref-replay", 25_000_00)); err == nil {
		t.Fatal("replayed Post() = nil error, want the reference to be rejected")
	}

	balance, err := store.Balance(ctx, "SALARY_ACCOUNT:user-1")
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 25_000_00 {
		t.Errorf("balance = %d, want 2500000 (posted once)", balance)
	}
}
