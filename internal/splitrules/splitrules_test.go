// Package splitrules_test verifies Split Rules through their public
// interface: the store's Create/Get/List/Update/Activate/Pause/Resume/Delete
// against a real Postgres schema (issue 10).
package splitrules_test

import (
	"errors"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/splitrules"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

func newStore(t *testing.T) (*splitrules.Store, string) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	// Split Rules must target a real, owned Destination (spec §7), so the
	// fixtures seed the wallets and beneficiary the tests use.
	for _, id := range []string{"w_1", "w_low", "w_high", "w_high2", "w_half", "w_other", "w_rent", "w_third"} {
		if _, err := pool.Exec(t.Context(),
			`INSERT INTO wallets (id, user_id, name) VALUES ($1, 'u_ada', $2)`, id, "Wallet "+id); err != nil {
			t.Fatalf("seed wallet: %v", err)
		}
	}
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO beneficiaries (id, user_id, name, bank_code, account_number_enc, account_number_masked)
		 VALUES ('ben_1', 'u_ada', 'Ben', '058B', '\x00', '***0000')`); err != nil {
		t.Fatalf("seed beneficiary: %v", err)
	}
	return splitrules.NewStore(pool), "u_ada"
}

func TestSplitRuleDestinationMustBeOwned(t *testing.T) {
	store, userID := newStore(t)

	_, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Rent", WalletID: "w_missing", Priority: 1, FixedMinor: 5000,
	})
	if !errors.Is(err, splitrules.ErrDestinationUnavailable) {
		t.Errorf("Create(nonexistent wallet) error = %v, want ErrDestinationUnavailable", err)
	}

	// A wallet owned by another User is not a valid Destination.
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_eve', 'Eve', 'M', 'eve@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO wallets (id, user_id, name) VALUES ('w_eve', 'u_eve', 'Eve Wallet')`); err != nil {
		t.Fatalf("seed wallet: %v", err)
	}
	_, err = store.Create(t.Context(), userID, splitrules.Input{
		Name: "Rent", WalletID: "w_eve", Priority: 1, FixedMinor: 5000,
	})
	if !errors.Is(err, splitrules.ErrDestinationUnavailable) {
		t.Errorf("Create(other user's wallet) error = %v, want ErrDestinationUnavailable", err)
	}
}

func TestSplitRuleUpdateActiveRechecksCap(t *testing.T) {
	store, userID := newStore(t)

	half, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Half", WalletID: "w_half", Priority: 1, BasisPoints: 5000,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	other, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Other half", WalletID: "w_other", Priority: 2, BasisPoints: 5000,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := store.Activate(t.Context(), userID, half.ID); err != nil {
		t.Fatalf("Activate() error = %v", err)
	}
	if _, err := store.Activate(t.Context(), userID, other.ID); err != nil {
		t.Fatalf("Activate() error = %v", err)
	}

	// Raising an active percentage rule past 100% is rejected (spec §7).
	_, err = store.Update(t.Context(), userID, half.ID, splitrules.Input{
		Name: "Half", WalletID: "w_half", Priority: 1, BasisPoints: 6000,
	})
	if !errors.Is(err, splitrules.ErrOverAllocated) {
		t.Errorf("Update(active over cap) error = %v, want ErrOverAllocated", err)
	}

	// Lowering it stays within the cap.
	updated, err := store.Update(t.Context(), userID, half.ID, splitrules.Input{
		Name: "Half", WalletID: "w_half", Priority: 1, BasisPoints: 4000,
	})
	if err != nil {
		t.Fatalf("Update(active under cap) error = %v", err)
	}
	if updated.BasisPoints != 4000 {
		t.Errorf("Update() basis points = %d, want 4000", updated.BasisPoints)
	}
}

func TestSplitRuleCreateValidatesDestinationAndMethod(t *testing.T) {
	store, userID := newStore(t)

	cases := []struct {
		tag   string
		input splitrules.Input
	}{
		{"no destination", splitrules.Input{Name: "Rent", Priority: 1, FixedMinor: 5000}},
		{"wallet and beneficiary", splitrules.Input{
			Name: "Rent", WalletID: "w_1", BeneficiaryID: "ben_1", Priority: 1, FixedMinor: 5000,
		}},
		{"both methods", splitrules.Input{
			Name: "Rent", WalletID: "w_1", Priority: 1, FixedMinor: 5000, BasisPoints: 1000,
		}},
		{"neither method", splitrules.Input{
			Name: "Rent", WalletID: "w_1", Priority: 1,
		}},
		{"priority below range", splitrules.Input{
			Name: "Rent", WalletID: "w_1", Priority: 0, FixedMinor: 5000,
		}},
		{"priority above range", splitrules.Input{
			Name: "Rent", WalletID: "w_1", Priority: 11, FixedMinor: 5000,
		}},
		{"percentage over cap", splitrules.Input{
			Name: "Rent", WalletID: "w_1", Priority: 1, BasisPoints: 10001,
		}},
	}
	for _, c := range cases {
		if _, err := store.Create(t.Context(), userID, c.input); !splitrules.IsValidation(err) {
			t.Errorf("%s: Create() error = %v, want validation error", c.tag, err)
		}
	}
}

func TestSplitRuleCreateFixedAndPercentage(t *testing.T) {
	store, userID := newStore(t)

	fixed, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Rent", WalletID: "w_1",
		Priority: 1, FixedMinor: 5000,
	})
	if err != nil {
		t.Fatalf("Create(fixed) error = %v", err)
	}
	if fixed.Method != splitrules.MethodFixed || fixed.FixedMinor != 5000 {
		t.Errorf("fixed rule = %+v, want fixed 5000", fixed)
	}
	if fixed.Status != splitrules.StatusDraft {
		t.Errorf("status = %q, want draft", fixed.Status)
	}

	percent, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Savings", BeneficiaryID: "ben_1",
		Priority: 2, BasisPoints: 2000,
	})
	if err != nil {
		t.Fatalf("Create(percentage) error = %v", err)
	}
	if percent.Method != splitrules.MethodPercentage || percent.BasisPoints != 2000 {
		t.Errorf("percentage rule = %+v, want percentage 2000bps", percent)
	}
}

func TestSplitRuleOneNonDeletedPerDestination(t *testing.T) {
	store, userID := newStore(t)

	if _, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Rent", WalletID: "w_1", Priority: 1, FixedMinor: 5000,
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	_, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Rent 2", WalletID: "w_1", Priority: 2, FixedMinor: 3000,
	})
	if !errors.Is(err, splitrules.ErrDestinationTaken) {
		t.Fatalf("duplicate destination Create() error = %v, want ErrDestinationTaken", err)
	}

	// After a soft-delete the Destination is free again.
	list, err := store.List(t.Context(), userID)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if err := store.Delete(t.Context(), userID, list[0].ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Rent 2", WalletID: "w_1", Priority: 2, FixedMinor: 3000,
	}); err != nil {
		t.Fatalf("Create() after delete error = %v", err)
	}
}

func TestSplitRuleListOrdersByPriorityThenCreatedThenID(t *testing.T) {
	store, userID := newStore(t)

	first, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Low", WalletID: "w_low", Priority: 5, FixedMinor: 100,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	second, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "High", WalletID: "w_high", Priority: 1, FixedMinor: 200,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	third, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "High2", WalletID: "w_high2", Priority: 1, FixedMinor: 300,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	list, err := store.List(t.Context(), userID)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("List() returned %d rules, want 3", len(list))
	}
	// Priority first; equal priorities in creation order (IDs differ).
	if list[0].ID != second.ID || list[1].ID != third.ID || list[2].ID != first.ID {
		t.Errorf("order = %s, %s, %s; want %s, %s, %s",
			list[0].ID, list[1].ID, list[2].ID, second.ID, third.ID, first.ID)
	}
}

func TestSplitRuleLifecycleTransitions(t *testing.T) {
	store, userID := newStore(t)
	rule, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Rent", WalletID: "w_1", Priority: 1, FixedMinor: 5000,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	// draft -> active.
	activated, err := store.Activate(t.Context(), userID, rule.ID)
	if err != nil {
		t.Fatalf("Activate() error = %v", err)
	}
	if activated.Status != splitrules.StatusActive {
		t.Errorf("status = %q, want active", activated.Status)
	}

	// active -> paused -> active (resume).
	if _, err := store.Pause(t.Context(), userID, rule.ID); err != nil {
		t.Fatalf("Pause() error = %v", err)
	}
	if _, err := store.Activate(t.Context(), userID, rule.ID); err != nil {
		t.Fatalf("Resume via Activate() error = %v", err)
	}

	// active -> draft is not a legal transition.
	if _, err := store.Update(t.Context(), userID, rule.ID, splitrules.Input{
		Name: "Rent", WalletID: "w_1", Priority: 1, FixedMinor: 6000,
	}); err != nil {
		t.Fatalf("Update(active) error = %v", err)
	}
	if _, err := store.Pause(t.Context(), userID, rule.ID); err != nil {
		t.Fatalf("Pause() error = %v", err)
	}
	// paused -> deleted, then nothing more applies.
	if err := store.Delete(t.Context(), userID, rule.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Activate(t.Context(), userID, rule.ID); !errors.Is(err, splitrules.ErrNotFound) {
		t.Errorf("Activate() of deleted rule = %v, want ErrNotFound", err)
	}
	if err := store.Delete(t.Context(), userID, rule.ID); !errors.Is(err, splitrules.ErrNotFound) {
		t.Errorf("second Delete() = %v, want ErrNotFound", err)
	}
}

func TestSplitRuleActivationEnforcesPercentageCap(t *testing.T) {
	store, userID := newStore(t)

	half, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Half", WalletID: "w_half", Priority: 1, BasisPoints: 5000,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	other, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Other half", WalletID: "w_other", Priority: 2, BasisPoints: 5000,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	fixed, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Rent", WalletID: "w_rent", Priority: 3, FixedMinor: 5000,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if _, err := store.Activate(t.Context(), userID, half.ID); err != nil {
		t.Fatalf("Activate(half) error = %v", err)
	}

	// 5000 + 5000 = 10000 is exactly the cap and allowed.
	res, err := store.Activate(t.Context(), userID, other.ID)
	if err != nil {
		t.Fatalf("Activate(other half) error = %v", err)
	}
	if res.Warning != "" {
		t.Errorf("activation completing the 100%% set = warning %q, want none until a fixed rule joins", res.Warning)
	}

	// A third percentage rule would exceed the cap: over_allocated.
	third, err := store.Create(t.Context(), userID, splitrules.Input{
		Name: "Third", WalletID: "w_third", Priority: 4, BasisPoints: 1000,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := store.Activate(t.Context(), userID, third.ID); !errors.Is(err, splitrules.ErrOverAllocated) {
		t.Fatalf("Activate(over cap) error = %v, want ErrOverAllocated", err)
	}

	// A fixed rule beside the full percentage set activates with a warning.
	fixedRes, err := store.Activate(t.Context(), userID, fixed.ID)
	if err != nil {
		t.Fatalf("Activate(fixed) error = %v, want success with warning", err)
	}
	if fixedRes.Warning == "" {
		t.Error("fixed activation beside a 100% set = no warning, want a warning")
	}
}
