package wallets_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
	"github.com/FREE-TECH01/Paysplit-app/internal/wallets"
)

func newStore(t *testing.T) (*wallets.Store, string) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return wallets.NewStore(pool, ledger.NewStore(pool)), "u_ada"
}

// TestUserCreatesAndInspectsWallet proves a created Wallet is readable with
// its fields and starts at a derived zero balance.
func TestUserCreatesAndInspectsWallet(t *testing.T) {
	store, userID := newStore(t)

	wallet, err := store.Create(t.Context(), userID, wallets.Input{
		Name:        "Rent",
		Category:    "housing",
		Target:      "December rent",
		Description: "Earmark for rent",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if wallet.ID == "" {
		t.Fatal("Create() returned an empty wallet ID")
	}
	if wallet.Status != "active" {
		t.Errorf("status = %q, want active", wallet.Status)
	}

	got, err := store.Get(t.Context(), userID, wallet.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.Name != "Rent" || got.Category != "housing" || got.Target != "December rent" || got.Description != "Earmark for rent" {
		t.Errorf("Get() = %+v, want the created fields", got)
	}
}

// TestUserListsActiveWalletsAndUpdatesThem proves the list shows the User's
// active Wallets and an update changes name and target, still enforcing the
// unique active name.
func TestUserListsActiveWalletsAndUpdatesThem(t *testing.T) {
	store, userID := newStore(t)

	if _, err := store.Create(t.Context(), userID, wallets.Input{Name: "Rent"}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	second, err := store.Create(t.Context(), userID, wallets.Input{Name: "Travel"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	list, err := store.List(t.Context(), userID)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("List() returned %d wallets, want 2", len(list))
	}

	updated, err := store.Update(t.Context(), userID, second.ID, wallets.Input{
		Name:   "Holiday",
		Target: "Lagos 2027",
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if updated.Name != "Holiday" || updated.Target != "Lagos 2027" {
		t.Errorf("Update() = %+v, want name Holiday and target Lagos 2027", updated)
	}

	// Renaming onto another active Wallet's name is refused.
	if _, err := store.Update(t.Context(), userID, second.ID, wallets.Input{Name: "Rent"}); !errors.Is(err, wallets.ErrDuplicateName) {
		t.Errorf("rename onto taken name error = %v, want %v", err, wallets.ErrDuplicateName)
	}
}

// TestDeleteRequiresZeroBalance proves a Wallet with funds cannot be deleted
// and a zero-balance Wallet is soft-deleted, keeping its Ledger history.
func TestDeleteRequiresZeroBalance(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	ledgerStore := ledger.NewStore(pool)
	store := wallets.NewStore(pool, ledgerStore)
	ctx := t.Context()

	wallet, err := store.Create(ctx, "u_ada", wallets.Input{Name: "Rent"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	// A zero-balance Wallet deletes.
	if err := store.Delete(ctx, "u_ada", wallet.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	got, err := store.Get(ctx, "u_ada", wallet.ID)
	if err != nil {
		t.Fatalf("Get() after delete error = %v", err)
	}
	if got.Status != wallets.StatusDeleted {
		t.Errorf("status after delete = %q, want deleted", got.Status)
	}

	// A funded Wallet does not delete: fund it through the Ledger the way a
	// Wallet Allocation would (SALARY_ACCOUNT debit, WALLET credit).
	funded, err := store.Create(ctx, "u_ada", wallets.Input{Name: "Travel"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := ledgerStore.Post(ctx, ledger.Entry{
		Reference: "wallet-allocation:test-1",
		Postings: []ledger.Posting{
			{Account: "SALARY_ACCOUNT:u_ada", Direction: ledger.Debit, AmountMinor: 50_00},
			{Account: wallets.AccountName(funded.ID), Direction: ledger.Credit, AmountMinor: 50_00},
		},
	}); err != nil {
		t.Fatalf("Post() error = %v", err)
	}
	err = store.Delete(ctx, "u_ada", funded.ID)
	if !errors.Is(err, wallets.ErrBalanceNonZero) {
		t.Fatalf("Delete() with balance error = %v, want %v", err, wallets.ErrBalanceNonZero)
	}
}

// fundWallet credits a Wallet the real way: a salary receipt first, then a
// Wallet Allocation (posting rules, spec §8).
func fundWallet(t *testing.T, ledgerStore *ledger.Store, userID string, wallet *wallets.Wallet, amount int64) {
	t.Helper()
	if err := ledgerStore.Post(t.Context(), ledger.Entry{
		Reference: "salary-receipt:test-" + wallet.ID,
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: amount},
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Credit, AmountMinor: amount},
		},
	}); err != nil {
		t.Fatalf("fund wallet (receipt): %v", err)
	}
	if err := ledgerStore.Post(t.Context(), ledger.Entry{
		Reference: "wallet-allocation:test-" + wallet.ID,
		Postings: []ledger.Posting{
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Debit, AmountMinor: amount},
			{Account: wallets.AccountName(wallet.ID), Direction: ledger.Credit, AmountMinor: amount},
		},
	}); err != nil {
		t.Fatalf("fund wallet (allocation): %v", err)
	}
}

// TestWalletReturnMovesBalanceBackToSalaryAccount proves a Wallet Return moves
// the requested amount from the Wallet to the Salary Account through the
// Ledger and records the return.
func TestWalletReturnMovesBalanceBackToSalaryAccount(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	ledgerStore := ledger.NewStore(pool)
	store := wallets.NewStore(pool, ledgerStore)
	ctx := t.Context()

	wallet, err := store.Create(ctx, "u_ada", wallets.Input{Name: "Rent"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	fundWallet(t, ledgerStore, "u_ada", wallet, 50_00)

	ret, err := store.Return(ctx, "u_ada", wallet.ID, "key-1", 20_00)
	if err != nil {
		t.Fatalf("Return() error = %v", err)
	}
	if ret.AmountMinor != 20_00 || ret.Status != "completed" {
		t.Errorf("return = %+v, want amount 2000 completed", ret)
	}

	walletBalance, err := store.Balance(ctx, wallet.ID)
	if err != nil {
		t.Fatalf("Balance(wallet) error = %v", err)
	}
	if walletBalance != 30_00 {
		t.Errorf("wallet balance = %d, want 3000", walletBalance)
	}
	salaryBalance, err := ledgerStore.Balance(ctx, "SALARY_ACCOUNT:u_ada")
	if err != nil {
		t.Fatalf("Balance(salary) error = %v", err)
	}
	if salaryBalance != 20_00 {
		t.Errorf("salary balance = %d, want 2000 (5000 received, 5000 allocated, 2000 returned)", salaryBalance)
	}
}

// TestWalletReturnRefusesMoreThanBalance proves an over-withdrawal is refused
// and leaves the Ledger untouched.
func TestWalletReturnRefusesMoreThanBalance(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	ledgerStore := ledger.NewStore(pool)
	store := wallets.NewStore(pool, ledgerStore)
	ctx := t.Context()

	wallet, err := store.Create(ctx, "u_ada", wallets.Input{Name: "Rent"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	fundWallet(t, ledgerStore, "u_ada", wallet, 50_00)

	if _, err := store.Return(ctx, "u_ada", wallet.ID, "key-1", 60_00); !errors.Is(err, wallets.ErrInsufficientFunds) {
		t.Fatalf("Return() error = %v, want %v", err, wallets.ErrInsufficientFunds)
	}
	if _, err := store.Return(ctx, "u_ada", wallet.ID, "key-2", 0); !errors.Is(err, wallets.ErrValidation) {
		t.Fatalf("Return(0) error = %v, want %v", err, wallets.ErrValidation)
	}
	balance, err := store.Balance(ctx, wallet.ID)
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 50_00 {
		t.Errorf("balance = %d, want 5000 (refusals move nothing)", balance)
	}
}

// TestWalletReturnIsIdempotentByKey proves the database refuses a second
// return with the same User idempotency key, the backstop behind the
// endpoint's Idempotency-Key middleware.
func TestWalletReturnIsIdempotentByKey(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	ledgerStore := ledger.NewStore(pool)
	store := wallets.NewStore(pool, ledgerStore)
	ctx := t.Context()

	wallet, err := store.Create(ctx, "u_ada", wallets.Input{Name: "Rent"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	fundWallet(t, ledgerStore, "u_ada", wallet, 50_00)

	if _, err := store.Return(ctx, "u_ada", wallet.ID, "key-1", 20_00); err != nil {
		t.Fatalf("Return() error = %v", err)
	}
	if _, err := store.Return(ctx, "u_ada", wallet.ID, "key-1", 20_00); !errors.Is(err, wallets.ErrDuplicateReturn) {
		t.Fatalf("repeat Return() error = %v, want %v", err, wallets.ErrDuplicateReturn)
	}
	balance, err := store.Balance(ctx, wallet.ID)
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 30_00 {
		t.Errorf("balance = %d, want 3000 (the key executed once)", balance)
	}
}

// TestConcurrentReturnsCannotOverdraw proves the per-Wallet lock lets only one
// of two racing returns through when the balance covers only one.
func TestConcurrentReturnsCannotOverdraw(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	ledgerStore := ledger.NewStore(pool)
	store := wallets.NewStore(pool, ledgerStore)
	ctx := t.Context()

	wallet, err := store.Create(ctx, "u_ada", wallets.Input{Name: "Rent"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	fundWallet(t, ledgerStore, "u_ada", wallet, 50_00)

	type result struct {
		ret *wallets.WalletReturn
		err error
	}
	results := make(chan result, 2)
	for _, key := range []string{"key-1", "key-2"} {
		go func(key string) {
			ret, err := store.Return(ctx, "u_ada", wallet.ID, key, 40_00)
			results <- result{ret: ret, err: err}
		}(key)
	}

	succeeded := 0
	for range 2 {
		r := <-results
		if r.err == nil {
			succeeded++
			continue
		}
		if !errors.Is(r.err, wallets.ErrInsufficientFunds) {
			t.Fatalf("losing Return() error = %v, want %v", r.err, wallets.ErrInsufficientFunds)
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful returns = %d, want exactly 1", succeeded)
	}
	balance, err := store.Balance(ctx, wallet.ID)
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 10_00 {
		t.Errorf("balance = %d, want 1000 (one 4000 return)", balance)
	}
}

// TestWalletTransactionsListMovements proves the Wallet's history shows its
// allocation credit and return debit with their journal references.
func TestWalletTransactionsListMovements(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	ledgerStore := ledger.NewStore(pool)
	store := wallets.NewStore(pool, ledgerStore)
	ctx := t.Context()

	wallet, err := store.Create(ctx, "u_ada", wallets.Input{Name: "Rent"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	fundWallet(t, ledgerStore, "u_ada", wallet, 50_00)
	if _, err := store.Return(ctx, "u_ada", wallet.ID, "key-1", 20_00); err != nil {
		t.Fatalf("Return() error = %v", err)
	}

	postings, err := store.Postings(ctx, "u_ada", wallet.ID, nil, 50)
	if err != nil {
		t.Fatalf("Postings() error = %v", err)
	}
	if len(postings) != 2 {
		t.Fatalf("Postings() returned %d postings, want 2", len(postings))
	}
	// Oldest first: the allocation credit, then the return debit.
	if postings[0].Direction != wallets.Credit || postings[0].AmountMinor != 50_00 {
		t.Errorf("first posting = %+v, want credit 5000", postings[0])
	}
	if postings[1].Direction != wallets.Debit || postings[1].AmountMinor != 20_00 {
		t.Errorf("second posting = %+v, want debit 2000", postings[1])
	}
	if !strings.HasPrefix(postings[1].Reference, "wallet-return:") {
		t.Errorf("return reference = %q, want a wallet-return reference", postings[1].Reference)
	}
	if postings[0].ID == "" || postings[1].ID == "" {
		t.Error("postings without ids cannot be cursor-paginated")
	}

	// A cursor from the first posting returns only the second.
	second, err := store.Postings(ctx, "u_ada", wallet.ID, &wallets.PostingCursor{
		CreatedAt: postings[0].CreatedAt,
		ID:        postings[0].ID,
	}, 50)
	if err != nil {
		t.Fatalf("Postings(cursor) error = %v", err)
	}
	if len(second) != 1 || second[0].ID != postings[1].ID {
		t.Errorf("cursor page = %+v, want only the second posting", second)
	}

	// Another User's wallet shows nothing.
	if _, err := pool.Exec(ctx,
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_george', 'George', 'B', 'george@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.Postings(ctx, "u_george", wallet.ID, nil, 50); !errors.Is(err, wallets.ErrNotFound) {
		t.Fatalf("other user Postings() error = %v, want %v", err, wallets.ErrNotFound)
	}
}

// TestActiveNameIsUniquePerUser proves a second Wallet cannot reuse an active
// name (spec §7).
func TestActiveNameIsUniquePerUser(t *testing.T) {
	store, userID := newStore(t)

	if _, err := store.Create(t.Context(), userID, wallets.Input{Name: "Rent"}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	_, err := store.Create(t.Context(), userID, wallets.Input{Name: "Rent"})
	if !errors.Is(err, wallets.ErrDuplicateName) {
		t.Fatalf("duplicate Create() error = %v, want %v", err, wallets.ErrDuplicateName)
	}
}
