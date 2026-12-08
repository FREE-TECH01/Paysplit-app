// Destination guards (issue 26): the Split Engine's own refusal to move money
// into a Wallet that is no longer active, and the Destination detail an
// Allocation keeps for its own history.
//
// The delete guard on the HTTP surface is the first line of defence for a
// Wallet, but the engine posts to a Ledger account derived from the Wallet ID,
// so it holds the invariant itself rather than trusting that nothing deleted a
// Wallet out from under an active Split Rule.
package splitexecutions_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/beneficiaries"
	"github.com/FREE-TECH01/Paysplit-app/internal/cipher"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitexecutions"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitrules"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitstate"
)

// softDeleteWallet puts a Wallet into the soft-deleted state the HTTP delete
// guard exists to prevent. It is written directly here on purpose: the point of
// the guard is that the engine holds the invariant even when a Wallet goes while
// its Split Rule is still active.
func softDeleteWallet(t *testing.T, pool *pgxpool.Pool, walletID string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		`UPDATE wallets SET status = 'deleted' WHERE id = $1`, walletID); err != nil {
		t.Fatalf("soft-delete wallet: %v", err)
	}
}

// TestExecuteAutomaticRefusesDeletedWallet covers issue 26: a Wallet deleted
// while its Split Rule is still active receives no Allocation and no Ledger
// posting. The salary stays where it is rather than being earmarked into a
// Wallet no User can see.
func TestExecuteAutomaticRefusesDeletedWallet(t *testing.T) {
	store, pool := newStore(t)
	seedWallet(t, pool, "w_deleted")
	seedRule(t, pool, splitRuleSeed{
		name: "Rent", destinationType: "wallet", destinationID: "w_deleted",
		method: "fixed", fixedMinor: ptr64(50000), priority: 1,
	})
	softDeleteWallet(t, pool, "w_deleted")
	paymentID := seedPayment(t, pool, "sp_deleted_wallet", 100000)

	execution, err := store.ExecuteAutomatic(t.Context(), paymentID)
	if err != nil {
		t.Fatalf("ExecuteAutomatic() error = %v", err)
	}
	if len(execution.Allocations) != 1 {
		t.Fatalf("allocations = %d, want 1", len(execution.Allocations))
	}
	alloc := execution.Allocations[0]
	if alloc.Status != splitexecutions.AllocationSkipped {
		t.Errorf("allocation status = %q, want skipped", alloc.Status)
	}
	if alloc.SkipReason != splitstate.SkipDestinationUnavailable {
		t.Errorf("skip reason = %q, want %q", alloc.SkipReason, splitstate.SkipDestinationUnavailable)
	}
	if alloc.AllocatedAmountMinor != 0 {
		t.Errorf("allocated = %d, want 0 for a deleted wallet", alloc.AllocatedAmountMinor)
	}

	// No money moved: the Wallet Ledger account is untouched and the Salary
	// Payment still has all of its Remaining Salary.
	balance, err := ledger.NewStore(pool).Balance(t.Context(), "WALLET:w_deleted")
	if err != nil {
		t.Fatalf("wallet balance: %v", err)
	}
	if balance != 0 {
		t.Errorf("wallet balance = %d, want 0", balance)
	}
	var allocated, remaining int64
	if err := pool.QueryRow(t.Context(),
		`SELECT allocated_minor, remaining_minor FROM salary_payments WHERE id = $1`,
		paymentID).Scan(&allocated, &remaining); err != nil {
		t.Fatalf("read salary payment: %v", err)
	}
	if allocated != 0 || remaining != 100000 {
		t.Errorf("payment allocated/remaining = %d/%d, want 0/100000", allocated, remaining)
	}
}

// seedBeneficiary creates a real Beneficiary through its store, so it carries
// the masked account number the snapshot is expected to keep. It returns the
// Beneficiary ID.
func seedBeneficiary(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	beneficiary, err := beneficiaryStore(pool).Create(t.Context(), userID, beneficiaries.Input{
		Name: "Chukwudi", Category: "family", BankCode: "001",
		AccountNumber: "0123456789",
	})
	if err != nil {
		t.Fatalf("create beneficiary: %v", err)
	}
	return beneficiary.ID
}

func beneficiaryStore(pool *pgxpool.Pool) *beneficiaries.Store {
	box, err := cipher.New(make([]byte, 32))
	if err != nil {
		panic("cipher: " + err.Error())
	}
	return beneficiaries.NewStore(pool, fake.NewPayment(), box)
}

// TestAllocationSnapshotCarriesBeneficiaryDetail covers issue 26: an Allocation
// records who it was paid to, not only which row it pointed at, so the history
// of a run reads without the Beneficiary.
func TestAllocationSnapshotCarriesBeneficiaryDetail(t *testing.T) {
	store, pool := newStore(t)
	beneficiaryID := seedBeneficiary(t, pool)
	seedRule(t, pool, splitRuleSeed{
		name: "Chukwudi", destinationType: "beneficiary", destinationID: beneficiaryID,
		method: "fixed", fixedMinor: ptr64(20000), priority: 1,
	})
	seedPayment(t, pool, "sp_snapshot", 100000)

	execution, err := store.RunNow(t.Context(), userID)
	if err != nil {
		t.Fatalf("RunNow() error = %v", err)
	}
	if len(execution.Allocations) != 1 {
		t.Fatalf("allocations = %d, want 1", len(execution.Allocations))
	}
	alloc := execution.Allocations[0]
	if alloc.DestinationName != "Chukwudi" {
		t.Errorf("destination name = %q, want the beneficiary's name", alloc.DestinationName)
	}
	if alloc.DestinationAccountMasked != "****6789" {
		t.Errorf("destination account = %q, want the masked account number", alloc.DestinationAccountMasked)
	}
	if strings.Contains(alloc.DestinationAccountMasked, "0123456789") {
		t.Error("the snapshot carries the full account number, want only the masked form")
	}
}

// TestAllocationSnapshotSurvivesDeletion covers issue 26 and spec §7: after the
// Split Rule and the Beneficiary behind a run are soft-deleted, the run's
// history still reads — the rule name, the recipient, the masked account, and
// the amounts it moved.
func TestAllocationSnapshotSurvivesDeletion(t *testing.T) {
	store, pool := newStore(t)
	beneficiaryID := seedBeneficiary(t, pool)
	ruleID := seedRule(t, pool, splitRuleSeed{
		name: "Chukwudi", destinationType: "beneficiary", destinationID: beneficiaryID,
		method: "fixed", fixedMinor: ptr64(20000), priority: 1,
	})
	seedPayment(t, pool, "sp_survives", 100000)

	execution, err := store.RunNow(t.Context(), userID)
	if err != nil {
		t.Fatalf("RunNow() error = %v", err)
	}
	executionID := execution.ID

	// Both the rule and the Beneficiary go away, each through its own store, so
	// the deletion is the real soft delete and not a hand-written UPDATE.
	if err := splitrules.NewStore(pool).Delete(t.Context(), userID, ruleID); err != nil {
		t.Fatalf("delete split rule: %v", err)
	}
	if err := beneficiaryStore(pool).Delete(t.Context(), userID, beneficiaryID); err != nil {
		t.Fatalf("delete beneficiary: %v", err)
	}

	stored, err := store.Execution(t.Context(), userID, executionID)
	if err != nil {
		t.Fatalf("Execution() after deletion error = %v", err)
	}
	if len(stored.Allocations) != 1 {
		t.Fatalf("allocations = %d, want 1", len(stored.Allocations))
	}
	alloc := stored.Allocations[0]
	if alloc.RuleName != "Chukwudi" {
		t.Errorf("rule name = %q, want the snapshotted rule name", alloc.RuleName)
	}
	if alloc.DestinationName != "Chukwudi" {
		t.Errorf("destination name = %q, want it to survive the beneficiary's deletion", alloc.DestinationName)
	}
	if alloc.DestinationAccountMasked != "****6789" {
		t.Errorf("destination account = %q, want it to survive the beneficiary's deletion", alloc.DestinationAccountMasked)
	}
	if alloc.DestinationID != beneficiaryID {
		t.Errorf("destination id = %q, want %q", alloc.DestinationID, beneficiaryID)
	}
	if alloc.RequestedAmountMinor != 20000 {
		t.Errorf("requested = %d, want 20000", alloc.RequestedAmountMinor)
	}
}
