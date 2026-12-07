package providers_test

import (
	"context"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/providers"
)

func TestNewSelectsDeterministicFakeAdapters(t *testing.T) {
	set, err := providers.New(providers.Options{Verification: "fake", Payment: "fake", Email: "fake"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if set.Verification == nil || set.Payment == nil {
		t.Fatal("New() returned a nil adapter")
	}

	verification, err := set.Verification.VerifyIdentity(context.Background(), provider.VerificationRequest{
		UserID:         "user-1",
		IdentifierType: provider.IdentifierBVN,
	})
	if err != nil {
		t.Fatalf("VerifyIdentity() error = %v", err)
	}
	if verification.Status != provider.VerificationApproved {
		t.Errorf("VerifyIdentity() status = %q, want approved", verification.Status)
	}

	salaryAccount, err := set.Payment.ProvisionSalaryAccount(context.Background(), provider.ProvisionRequest{UserID: "user-1"})
	if err != nil {
		t.Fatalf("ProvisionSalaryAccount() error = %v", err)
	}
	if salaryAccount.Status != provider.SalaryAccountActive {
		t.Errorf("ProvisionSalaryAccount() status = %q, want active", salaryAccount.Status)
	}
	if salaryAccount.AccountNumber == "" {
		t.Error("ProvisionSalaryAccount() account number is empty")
	}
}

func TestNewRejectsUnavailableAdapters(t *testing.T) {
	tests := []struct {
		name    string
		options providers.Options
	}{
		{name: "unknown verification adapter", options: providers.Options{Verification: "unknown", Payment: "fake", Email: "fake"}},
		{name: "unknown payment adapter", options: providers.Options{Verification: "fake", Payment: "unknown", Email: "fake"}},
		{name: "real adapters not implemented", options: providers.Options{Verification: "dojah", Payment: "paystack"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := providers.New(tt.options); err == nil {
				t.Fatal("New() error = nil, want an error")
			}
		})
	}
}
