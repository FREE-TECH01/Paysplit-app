// Package beneficiaries_test verifies Beneficiaries through their public
// interface: the store's Create/Get/List/Update/Delete/Lookup against a real
// Postgres schema and the fake payment provider.
package beneficiaries_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/beneficiaries"
	"github.com/FREE-TECH01/Paysplit-app/internal/cipher"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
	"github.com/jackc/pgx/v5/pgxpool"
)

func newStore(t *testing.T) (*beneficiaries.Store, string, *pgxpool.Pool) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	box, err := cipher.New(make([]byte, 32))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	payment := fake.NewPayment()
	return beneficiaries.NewStore(pool, payment, box), "u_ada", pool
}

func TestBeneficiaryCreateResolvesAndMasksAccountNumber(t *testing.T) {
	store, userID, pool := newStore(t)

	beneficiary, err := store.Create(t.Context(), userID, beneficiaries.Input{
		Name:          "Chukwudi",
		Category:      "family",
		BankCode:      "001",
		AccountNumber: "0123456789",
		Narration:     "monthly support",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if beneficiary.ID == "" {
		t.Fatal("Create() returned no id")
	}
	if beneficiary.AccountName != "FAKE RESOLVED NAME" {
		t.Errorf("AccountName = %q, want the provider-resolved name", beneficiary.AccountName)
	}
	if beneficiary.AccountNumberMasked != "****6789" {
		t.Errorf("AccountNumberMasked = %q, want ****6789", beneficiary.AccountNumberMasked)
	}

	// The raw account number exists nowhere in the stored row.
	var stored string
	err = pool.QueryRow(t.Context(),
		`SELECT encode(account_number_enc, 'escape') FROM beneficiaries WHERE id = $1`, beneficiary.ID).Scan(&stored)
	if err != nil {
		t.Fatalf("read stored row: %v", err)
	}
	if strings.Contains(stored, "0123456789") {
		t.Error("raw account number stored in clear; want ciphertext")
	}

	// Get returns the same masked view, never the raw number.
	fetched, err := store.Get(t.Context(), userID, beneficiary.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if fetched.AccountNumberMasked != "****6789" {
		t.Errorf("Get masked = %q, want ****6789", fetched.AccountNumberMasked)
	}
}

// refusingPayment wraps the fake provider and overrides account resolution.
type refusingPayment struct {
	*fake.Payment
	resolveErr  error
	resolveName string
}

func (r *refusingPayment) ResolveAccount(ctx context.Context, request provider.ResolveAccountRequest) (provider.ResolvedAccount, error) {
	if r.resolveErr != nil {
		return provider.ResolvedAccount{}, r.resolveErr
	}
	return provider.ResolvedAccount{AccountName: r.resolveName}, nil
}

func TestBeneficiaryCreateRejectsUnknownBankCode(t *testing.T) {
	store, userID, _ := newStore(t)

	_, err := store.Create(t.Context(), userID, beneficiaries.Input{
		Name: "Chukwudi", BankCode: "999", AccountNumber: "0123456789",
	})
	if !errors.Is(err, beneficiaries.ErrUnknownBankCode) {
		t.Fatalf("Create() error = %v, want ErrUnknownBankCode", err)
	}
}

func TestBeneficiaryCreateRejectsUnresolvedAccount(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	box, err := cipher.New(make([]byte, 32))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	store := beneficiaries.NewStore(pool, &refusingPayment{Payment: fake.NewPayment()}, box)

	_, err = store.Create(t.Context(), "u_ada", beneficiaries.Input{
		Name: "Chukwudi", BankCode: "001", AccountNumber: "0123456789",
	})
	if !errors.Is(err, beneficiaries.ErrUnresolvedAccount) {
		t.Fatalf("Create() error = %v, want ErrUnresolvedAccount", err)
	}

	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM beneficiaries`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 0 {
		t.Errorf("beneficiaries stored = %d, want 0 after refusal", count)
	}
}

func TestBeneficiaryCreateRejectsMissingFields(t *testing.T) {
	store, userID, _ := newStore(t)

	cases := []beneficiaries.Input{
		{Name: "", BankCode: "001", AccountNumber: "0123456789"},
		{Name: "Chukwudi", BankCode: "", AccountNumber: "0123456789"},
		{Name: "Chukwudi", BankCode: "001", AccountNumber: ""},
	}
	for i, input := range cases {
		if _, err := store.Create(t.Context(), userID, input); !beneficiaries.IsValidation(err) {
			t.Errorf("case %d Create() error = %v, want validation error", i, err)
		}
	}
}

func TestBeneficiaryListReturnsOnlyOwnedActive(t *testing.T) {
	store, userID, pool := newStore(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_george', 'George', 'B', 'george@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	for _, name := range []string{"Chukwudi", "Amina"} {
		if _, err := store.Create(t.Context(), userID, beneficiaries.Input{
			Name: name, BankCode: "001", AccountNumber: "0123456789",
		}); err != nil {
			t.Fatalf("Create(%s) error = %v", name, err)
		}
	}
	if _, err := store.Create(t.Context(), "u_george", beneficiaries.Input{
		Name: "George's Person", BankCode: "001", AccountNumber: "0123456789",
	}); err != nil {
		t.Fatalf("Create(other user) error = %v", err)
	}

	list, err := store.List(t.Context(), userID)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("List() returned %d beneficiaries, want 2", len(list))
	}
	for _, beneficiary := range list {
		if beneficiary.UserID != userID {
			t.Errorf("listed beneficiary owned by %q, want %q", beneficiary.UserID, userID)
		}
	}
}

func TestBeneficiaryUpdateReResolvesAccount(t *testing.T) {
	store, userID, pool := newStore(t)
	created, err := store.Create(t.Context(), userID, beneficiaries.Input{
		Name: "Chukwudi", BankCode: "001", AccountNumber: "0123456789",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	updated, err := store.Update(t.Context(), userID, created.ID, beneficiaries.Input{
		Name: "Chukwudi Obi", BankCode: "002", AccountNumber: "0987654321",
		Narration: "renamed",
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if updated.Name != "Chukwudi Obi" {
		t.Errorf("Name = %q, want Chukwudi Obi", updated.Name)
	}
	if updated.BankCode != "002" || updated.BankName != "Second Test Bank" {
		t.Errorf("bank = %q/%q, want 002/Second Test Bank", updated.BankCode, updated.BankName)
	}
	if updated.AccountNumberMasked != "****4321" {
		t.Errorf("masked = %q, want ****4321", updated.AccountNumberMasked)
	}
	if updated.Narration != "renamed" {
		t.Errorf("Narration = %q, want renamed", updated.Narration)
	}

	// The stored ciphertext no longer opens under the old number.
	var sealed []byte
	if err := pool.QueryRow(t.Context(),
		`SELECT account_number_enc FROM beneficiaries WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatalf("read stored ciphertext: %v", err)
	}
	box, err := cipher.New(make([]byte, 32))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	opened, err := box.Open(sealed)
	if err != nil {
		t.Fatalf("Open() stored ciphertext: %v", err)
	}
	if string(opened) != "0987654321" {
		t.Errorf("stored account number = %q, want 0987654321", opened)
	}
}

func TestBeneficiaryDeleteIsSoft(t *testing.T) {
	store, userID, pool := newStore(t)
	created, err := store.Create(t.Context(), userID, beneficiaries.Input{
		Name: "Chukwudi", BankCode: "001", AccountNumber: "0123456789",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	// Deletion is soft: the row survives, marked deleted. (The Split Rule
	// guard runs on the HTTP surface; see beneficiaries_internal_test.go.)
	if err := store.Delete(t.Context(), userID, created.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	var status string
	if err := pool.QueryRow(t.Context(),
		`SELECT status FROM beneficiaries WHERE id = $1`, created.ID).Scan(&status); err != nil {
		t.Fatalf("read row after delete: %v", err)
	}
	if status != "deleted" {
		t.Errorf("status = %q, want deleted", status)
	}
	if _, err := store.Get(t.Context(), userID, created.ID); !errors.Is(err, beneficiaries.ErrNotFound) {
		t.Errorf("Get() of deleted beneficiary = %v, want ErrNotFound", err)
	}
}

func TestBeneficiaryLookupReturnsResolvedName(t *testing.T) {
	store, _, _ := newStore(t)

	name, err := store.Lookup(t.Context(), "0123456789", "001")
	if err != nil {
		t.Fatalf("Lookup() error = %v", err)
	}
	if name != "FAKE RESOLVED NAME" {
		t.Errorf("Lookup() = %q, want FAKE RESOLVED NAME", name)
	}

	if _, err := store.Lookup(t.Context(), "0123456789", "999"); !errors.Is(err, beneficiaries.ErrUnknownBankCode) {
		t.Errorf("Lookup() with unknown bank = %v, want ErrUnknownBankCode", err)
	}
}

// TestBeneficiaryRecipientCodeIsCached verifies the Paystack recipient code is
// stored on the Beneficiary row and carried by PayoutDetails (issue 06).
func TestBeneficiaryRecipientCodeIsCached(t *testing.T) {
	store, userID, _ := newStore(t)

	// A new beneficiary has no recipient code yet: it is created on the first
	// transfer rather than at creation.
	beneficiary, err := store.Create(t.Context(), userID, beneficiaries.Input{
		Name:          "Chukwudi",
		Category:      "family",
		BankCode:      "001",
		AccountNumber: "0123456789",
		Narration:     "monthly support",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if beneficiary.RecipientCode != "" {
		t.Errorf("RecipientCode = %q, want empty before a transfer", beneficiary.RecipientCode)
	}

	// Caching the provider's recipient code on the row.
	code := "rec_r_0123456789_001"
	if err := store.RecordRecipientCode(t.Context(), userID, beneficiary.ID, code); err != nil {
		t.Fatalf("RecordRecipientCode() error = %v", err)
	}

	// Get returns the cached code.
	fetched, err := store.Get(t.Context(), userID, beneficiary.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if fetched.RecipientCode != code {
		t.Errorf("Get RecipientCode = %q, want %q", fetched.RecipientCode, code)
	}

	// PayoutDetails carries the code for the transfer hand-off.
	details, err := store.PayoutDetails(t.Context(), userID, beneficiary.ID)
	if err != nil {
		t.Fatalf("PayoutDetails() error = %v", err)
	}
	if details.RecipientCode != code {
		t.Errorf("PayoutDetails RecipientCode = %q, want %q", details.RecipientCode, code)
	}

	// Listing keeps the code.
	list, err := store.List(t.Context(), userID)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(list) != 1 || list[0].RecipientCode != code {
		t.Errorf("List RecipientCode = %q, want %q", list[0].RecipientCode, code)
	}

	// An empty code is rejected.
	if err := store.RecordRecipientCode(t.Context(), userID, beneficiary.ID, ""); !errors.Is(err, beneficiaries.ErrValidation) {
		t.Errorf("RecordRecipientCode() empty = %v, want ErrValidation", err)
	}
}
