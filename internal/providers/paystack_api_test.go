package providers_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

func TestPaystackProvisionASalaryAccount(t *testing.T) {
	payment := paystackFixture(t, map[string]fixtureAnswer{
		"/dedicated_account": fixture(t, "paystack-dedicated-assign.json", http.StatusOK),
	})

	account, err := payment.ProvisionSalaryAccount(context.Background(), provider.ProvisionRequest{
		UserID:        "user-1",
		Email:         "ada@example.com",
		Country:       "NG",
		PreferredBank: "test-bank",
	})
	if err != nil {
		t.Fatalf("ProvisionSalaryAccount() error = %v", err)
	}
	if account.Status != provider.SalaryAccountActive {
		t.Errorf("Status = %q, want active", account.Status)
	}
	if account.AccountNumber != "0123456789" {
		t.Errorf("AccountNumber = %q, want 0123456789", account.AccountNumber)
	}
	if account.AccountName != "PAYSPLIT TEST USER" {
		t.Errorf("AccountName = %q, want the provider's account name", account.AccountName)
	}
	if account.BankName != "test-bank" {
		t.Errorf("BankName = %q, want test-bank", account.BankName)
	}
}

func TestPaystackListsTheProviderBanks(t *testing.T) {
	payment := paystackFixture(t, map[string]fixtureAnswer{
		"/bank": fixture(t, "paystack-banks.json", http.StatusOK),
	})

	banks, err := payment.ListBanks(context.Background())
	if err != nil {
		t.Fatalf("ListBanks() error = %v", err)
	}
	if len(banks) != 3 {
		t.Fatalf("ListBanks() returned %d banks, want 3", len(banks))
	}
	if banks[0].Code != "044" || banks[0].Name != "Access Bank" {
		t.Errorf("banks[0] = %+v, want {044 Access Bank}", banks[0])
	}
}

func TestPaystackResolvesAnAccountName(t *testing.T) {
	payment := paystackFixture(t, map[string]fixtureAnswer{
		"/bank/resolve": fixture(t, "paystack-resolve.json", http.StatusOK),
	})

	resolved, err := payment.ResolveAccount(context.Background(), provider.ResolveAccountRequest{
		AccountNumber: "2084307943",
		BankCode:      "058",
	})
	if err != nil {
		t.Fatalf("ResolveAccount() error = %v", err)
	}
	if resolved.AccountName != "CHUKWUMBA ACHOLLA" {
		t.Errorf("AccountName = %q, want CHUKWUMBA ACHOLLA", resolved.AccountName)
	}
}

func TestPaystackPaysATransfer(t *testing.T) {
	payment := paystackFixture(t, map[string]fixtureAnswer{
		"/beneficiary": fixture(t, "paystack-recipient.json", http.StatusOK),
		"/transfer":    fixture(t, "paystack-transfer-success.json", http.StatusOK),
	})

	result, err := payment.InitiateTransfer(context.Background(), provider.TransferRequest{
		Reference:     "SPLIT-TRANSFER-1",
		AmountMinor:   5000000,
		Currency:      "NGN",
		AccountNumber: "2084307943",
		BankCode:      "058",
		AccountName:   "CHUKWUMBA ACHOLLA",
		Narration:     "Rent",
	})
	if err != nil {
		t.Fatalf("InitiateTransfer() error = %v", err)
	}
	if result.Status != provider.TransferSuccess {
		t.Errorf("Status = %q, want success", result.Status)
	}
	if result.Reference != "SPLIT-TRANSFER-1" {
		t.Errorf("Reference = %q, want SPLIT-TRANSFER-1", result.Reference)
	}
}

func TestPaystackLooksUpATransferItNeverSaw(t *testing.T) {
	payment := paystackFixture(t, map[string]fixtureAnswer{
		"/transfer/verify/never-sent": fixture(t, "paystack-not-found.json", http.StatusNotFound),
	})

	_, err := payment.LookupTransfer(context.Background(), "never-sent")
	if !errors.Is(err, provider.ErrTransferNotFound) {
		t.Errorf("LookupTransfer() error = %v, want ErrTransferNotFound", err)
	}
}
