package sandbox

import (
	"strings"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// environment is a stand-in process environment: the suite reads every decision
// through a getenv function, so its branching logic can be tested here without
// credentials and without a network.
type environment map[string]string

func (e environment) get(name string) string { return e[name] }

// testBankList is the bank list the fallback path is tested against. The code
// is the sandbox's own test-bank code; the selection logic under test only
// decides which of these entries a Transfer pays.
var testBankList = []provider.Bank{
	{Code: "044", Name: "Access Bank"},
	{Code: "99999", Name: "Test Bank"},
}

// TestTheSuiteRefusesToRunUntilItIsOptedIn pins the central acceptance
// criterion of the smoke suite: without an explicit opt-in and every
// credential a provider needs, the suite declines to run and says which
// variable is missing. CI carries no sandbox secrets, so this is the behaviour
// CI depends on.
func TestTheSuiteRefusesToRunUntilItIsOptedIn(t *testing.T) {
	tests := []struct {
		name       string
		env        environment
		required   []string
		wantRun    bool
		wantReason string
	}{
		{
			name:       "the switch is unset",
			env:        environment{},
			required:   []string{PaystackSecretKeyVariable},
			wantRun:    false,
			wantReason: OptInVariable,
		},
		{
			name:       "the switch is set but empty",
			env:        environment{OptInVariable: ""},
			required:   []string{PaystackSecretKeyVariable},
			wantRun:    false,
			wantReason: OptInVariable,
		},
		{
			name:       "the switch is blank",
			env:        environment{OptInVariable: "   "},
			required:   []string{PaystackSecretKeyVariable},
			wantRun:    false,
			wantReason: OptInVariable,
		},
		{
			name:       "the switch is set to something that is not an opt-in",
			env:        environment{OptInVariable: "maybe"},
			required:   []string{PaystackSecretKeyVariable},
			wantRun:    false,
			wantReason: OptInVariable,
		},
		{
			name: "opted in but the credential is unset",
			env: environment{
				OptInVariable:             "1",
				PaystackSecretKeyVariable: "",
			},
			required:   []string{PaystackSecretKeyVariable},
			wantRun:    false,
			wantReason: PaystackSecretKeyVariable,
		},
		{
			name: "opted in but the credential is blank",
			env: environment{
				OptInVariable:             "1",
				PaystackSecretKeyVariable: " \t ",
			},
			required:   []string{PaystackSecretKeyVariable},
			wantRun:    false,
			wantReason: PaystackSecretKeyVariable,
		},
		{
			name: "opted in with one credential of the two Dojah needs",
			env: environment{
				OptInVariable:  "1",
				DojahAppIDVar:  "app-id",
				DojahAppKeyVar: "",
			},
			required:   []string{DojahAppIDVar, DojahAppKeyVar},
			wantRun:    false,
			wantReason: DojahAppKeyVar,
		},
		{
			name: "opted in with every credential",
			env: environment{
				OptInVariable:             "1",
				DojahAppIDVar:             "app-id",
				DojahAppKeyVar:            "app-key",
				PaystackSecretKeyVariable: "sk_test_recorded",
			},
			required: []string{DojahAppIDVar, DojahAppKeyVar, PaystackSecretKeyVariable},
			wantRun:  true,
		},
		{
			name: "opted in with the switch spelled true",
			env: environment{
				OptInVariable:             "TRUE",
				PaystackSecretKeyVariable: "sk_test_recorded",
			},
			required: []string{PaystackSecretKeyVariable},
			wantRun:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run, reason := gate(tt.env.get, tt.required...)
			if run != tt.wantRun {
				t.Errorf("gate() run = %v, want %v (reason %q)", run, tt.wantRun, reason)
			}
			if tt.wantRun {
				if reason != "" {
					t.Errorf("gate() reason = %q, want empty when the suite runs", reason)
				}
				return
			}
			if !strings.Contains(reason, tt.wantReason) {
				t.Errorf("gate() reason = %q, want it to name %q", reason, tt.wantReason)
			}
		})
	}
}

// TestTheSuiteRefusesALivePaymentKey is the money safety of the suite: it moves
// money in a sandbox, so a live secret key is a misconfiguration it must refuse
// rather than quietly spend real naira on.
func TestTheSuiteRefusesALivePaymentKey(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		wantSafe bool
	}{
		{name: "a test-mode key", key: "sk_test_recorded", wantSafe: true},
		{name: "an unset key", key: "", wantSafe: true},
		{name: "a blank key", key: "   ", wantSafe: true},
		{name: "a live key", key: "sk_live_recorded", wantSafe: false},
		{name: "a live key with surrounding space", key: "  sk_live_recorded ", wantSafe: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := environment{PaystackSecretKeyVariable: tt.key}
			safe, reason := sandboxSafe(env.get)
			if safe != tt.wantSafe {
				t.Errorf("sandboxSafe() = %v, want %v (reason %q)", safe, tt.wantSafe, reason)
			}
			if !tt.wantSafe && !strings.Contains(reason, PaystackSecretKeyVariable) {
				t.Errorf("sandboxSafe() reason = %q, want it to name %q", reason, PaystackSecretKeyVariable)
			}
		})
	}
}

// TestTheTransferPaysTheConfiguredBeneficiary covers the happy-path Transfer
// finding its recipient: an operator names the sandbox beneficiary, and that is
// who gets paid.
func TestTheTransferPaysTheConfiguredBeneficiary(t *testing.T) {
	env := environment{
		TransferAccountVariable:     "2084307943",
		TransferBankCodeVariable:    "058",
		TransferAccountNameVariable: "CHUKWUMBA ACHOLLA",
	}

	target, ok := transferTarget(env.get, provider.SalaryAccount{}, testBankList)
	if !ok {
		t.Fatal("transferTarget() reported no beneficiary, want the configured one")
	}
	if target.AccountNumber != "2084307943" {
		t.Errorf("AccountNumber = %q, want 2084307943", target.AccountNumber)
	}
	if target.BankCode != "058" {
		t.Errorf("BankCode = %q, want 058", target.BankCode)
	}
	if target.AccountName != "CHUKWUMBA ACHOLLA" {
		t.Errorf("AccountName = %q, want CHUKWUMBA ACHOLLA", target.AccountName)
	}
}

// TestTheTransferFallsBackToTheProvisionedSalaryAccount is why the Transfer
// smoke test can run on credentials alone: with no beneficiary configured it
// pays the dedicated account the sandbox just assigned, so a run carrying only
// secrets still attempts a real transfer instead of skipping.
func TestTheTransferFallsBackToTheProvisionedSalaryAccount(t *testing.T) {
	tests := []struct {
		name        string
		env         environment
		provisioned provider.SalaryAccount
	}{
		{
			name:        "nothing configured",
			env:         environment{},
			provisioned: provider.SalaryAccount{AccountNumber: "0123456789", AccountName: "PAYSPLIT TEST USER", BankName: "Test Bank"},
		},
		{
			name: "a partially configured beneficiary is ignored",
			env: environment{
				TransferAccountVariable:  "2084307943",
				TransferBankCodeVariable: "",
			},
			provisioned: provider.SalaryAccount{AccountNumber: "0123456789", AccountName: "PAYSPLIT TEST USER", BankName: "Test Bank"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, ok := transferTarget(tt.env.get, tt.provisioned, testBankList)
			if !ok {
				t.Fatal("transferTarget() reported no beneficiary, want the provisioned account")
			}
			if target.AccountNumber != "0123456789" {
				t.Errorf("AccountNumber = %q, want 0123456789", target.AccountNumber)
			}
			if target.AccountName != "PAYSPLIT TEST USER" {
				t.Errorf("AccountName = %q, want the provisioned account name", target.AccountName)
			}
			if target.BankCode != "99999" {
				t.Errorf("BankCode = %q, want the code of the bank the account was assigned in", target.BankCode)
			}
		})
	}
}

// TestTheTransferRefusesToPayWithoutAnAccount covers the case where the suite
// has neither a configured beneficiary nor an assignable account: it must
// decline rather than send a Transfer with an empty account number.
func TestTheTransferRefusesToPayWithoutAnAccount(t *testing.T) {
	tests := []struct {
		name        string
		provisioned provider.SalaryAccount
		banks       []provider.Bank
	}{
		{
			name:        "nothing provisioned",
			provisioned: provider.SalaryAccount{},
			banks:       testBankList,
		},
		{
			name:        "provisioned in a bank the bank list does not carry",
			provisioned: provider.SalaryAccount{AccountNumber: "0123456789", AccountName: "PAYSPLIT TEST USER", BankName: "Unknown Bank"},
			banks:       testBankList,
		},
		{
			name:        "no bank list to read a code from",
			provisioned: provider.SalaryAccount{AccountNumber: "0123456789", AccountName: "PAYSPLIT TEST USER", BankName: "Test Bank"},
			banks:       nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := environment{}
			if _, ok := transferTarget(env.get, tt.provisioned, tt.banks); ok {
				t.Error("transferTarget() reported a beneficiary, want none")
			}
		})
	}
}

// TestTheBankCodeComesFromTheBanksTheProviderPublished keeps the fallback from
// guessing a code: the code is read from the provider's own bank list.
func TestTheBankCodeComesFromTheBanksTheProviderPublished(t *testing.T) {
	tests := []struct {
		name     string
		want     string
		wantCode bool
	}{
		{name: "an exact name", want: "99999", wantCode: true},
		{name: "a differently cased name", want: "99999", wantCode: true},
		{name: "a name with surrounding space", want: "99999", wantCode: true},
		{name: "a name the provider does not carry", want: "", wantCode: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			names := map[string]string{
				"an exact name":                      "Test Bank",
				"a differently cased name":           "test bank",
				"a name with surrounding space":      "  Test Bank  ",
				"a name the provider does not carry": "Unknown Bank",
			}
			code, ok := bankCodeFor(testBankList, names[tt.name])
			if ok != tt.wantCode {
				t.Fatalf("bankCodeFor() ok = %v, want %v", ok, tt.wantCode)
			}
			if code != tt.want {
				t.Errorf("bankCodeFor() = %q, want %q", code, tt.want)
			}
		})
	}
}
