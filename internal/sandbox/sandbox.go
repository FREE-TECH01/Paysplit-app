// Package sandbox is PaySplit's opt-in smoke suite: the checks that exercise
// the real Dojah and Paystack sandboxes, which no other test in this repository
// can make. Everything else runs against fakes or recorded fixtures; this is
// the only place that would confirm the wire shapes against a live provider.
//
// The suite is gated on the environment and skips cleanly when it is absent,
// so `go test ./...` stays green on a machine — or a CI job — carrying no
// secrets. It never runs unless SANDBOX_SMOKE is set and every credential the
// provider under test needs is present.
//
// The credentials are read from the environment and nothing else: no secret is
// committed to this package, and the suite refuses a live Paystack secret key
// so it can never move real money.
package sandbox

import (
	"fmt"
	"strings"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// The environment variables the suite reads. Naming them here is the
// documentation: an operator sets these, and every test that needs one says
// which.
const (
	// OptInVariable switches the suite on. It is required even when the
	// credentials are present, so a developer who exports sandbox credentials
	// in their shell does not have unit tests reach out to a provider.
	OptInVariable = "SANDBOX_SMOKE"

	// DojahAppIDVar and DojahAppKeyVar are the Dojah sandbox credentials.
	DojahAppIDVar  = "DOJAH_APP_ID"
	DojahAppKeyVar = "DOJAH_APP_KEY"
	// DojahBaseURLVar points the adapter at an endpoint other than the Dojah
	// sandbox.
	DojahBaseURLVar = "DOJAH_BASE_URL"

	// PaystackSecretKeyVariable is the Paystack secret key. A test-mode key
	// (sk_test_...) is required; a live key is refused.
	PaystackSecretKeyVariable = "PAYSTACK_SECRET_KEY"
	// PaystackBaseURLVar points the adapter at an endpoint other than the
	// Paystack API.
	PaystackBaseURLVar = "PAYSTACK_BASE_URL"
	// PaymentWebhookSecretVariable is the secret Paystack signs its callbacks
	// with. The suite needs it to check a callback signature.
	PaymentWebhookSecretVariable = "PAYMENT_WEBHOOK_SECRET"

	// IdentityVariable is the BVN the Dojah sandbox is asked to verify, and
	// SelfieVariable the selfie that check is paired with. Both carry test
	// data the sandbox publishes; neither is committed here.
	IdentityVariable = "SANDBOX_BVN"
	SelfieVariable   = "SANDBOX_SELFIE_BASE64"

	// TransferAccountVariable, TransferBankCodeVariable and
	// TransferAccountNameVariable name the sandbox beneficiary a happy-path
	// Transfer pays. Left unset, the Transfer pays the Salary Account the
	// suite provisions in the sandbox.
	TransferAccountVariable     = "SANDBOX_TRANSFER_ACCOUNT_NUMBER"
	TransferBankCodeVariable    = "SANDBOX_TRANSFER_BANK_CODE"
	TransferAccountNameVariable = "SANDBOX_TRANSFER_ACCOUNT_NAME"
)

// livePaymentKeyPrefix is how Paystack names a secret key that spends real
// money.
const livePaymentKeyPrefix = "sk_live_"

// optInValues are the values of OptInVariable that switch the suite on.
var optInValues = map[string]struct{}{
	"1":    {},
	"true": {},
}

// gate reports whether the smoke suite may run, and why not when it may not.
// It is the suite's one decision, so it is a pure function of the environment
// rather than a reader of os.Getenv: an operator must set OptInVariable and
// every variable named in required, and a blank value counts as unset.
func gate(getenv func(string) string, required ...string) (bool, string) {
	if getenv == nil {
		return false, "sandbox: no environment reader"
	}
	value := strings.ToLower(strings.TrimSpace(getenv(OptInVariable)))
	if _, ok := optInValues[value]; !ok {
		return false, fmt.Sprintf("%s=%s is not set, and the smoke suite is opt-in", OptInVariable, getenv(OptInVariable))
	}
	for _, name := range required {
		if strings.TrimSpace(getenv(name)) == "" {
			return false, fmt.Sprintf("%s is not set", name)
		}
	}
	return true, ""
}

// sandboxSafe reports whether the configured Paystack secret key is safe for a
// suite that initiates real transfers. An unset key is reported safe: its
// absence is the gate's decision to make, not this one's.
func sandboxSafe(getenv func(string) string) (bool, string) {
	key := strings.TrimSpace(getenv(PaystackSecretKeyVariable))
	if strings.HasPrefix(key, livePaymentKeyPrefix) {
		return false, fmt.Sprintf("%s is a live secret key; the smoke suite refuses to move real money",
			PaystackSecretKeyVariable)
	}
	return true, ""
}

// TransferTarget is the account a happy-path Transfer pays.
type TransferTarget struct {
	AccountNumber string
	BankCode      string
	AccountName   string
}

// transferTarget chooses who the smoke Transfer pays. A beneficiary the
// operator named wins; otherwise the suite pays the Salary Account it
// provisioned in the sandbox, which is what lets a run carrying only
// credentials still attempt a real transfer. With neither, it reports no
// beneficiary rather than paying an empty account number.
func transferTarget(getenv func(string) string, provisioned provider.SalaryAccount, banks []provider.Bank) (TransferTarget, bool) {
	accountNumber := strings.TrimSpace(getenv(TransferAccountVariable))
	bankCode := strings.TrimSpace(getenv(TransferBankCodeVariable))
	accountName := strings.TrimSpace(getenv(TransferAccountNameVariable))
	if accountNumber != "" && bankCode != "" && accountName != "" {
		return TransferTarget{
			AccountNumber: accountNumber,
			BankCode:      bankCode,
			AccountName:   accountName,
		}, true
	}

	accountNumber = strings.TrimSpace(provisioned.AccountNumber)
	if accountNumber == "" {
		return TransferTarget{}, false
	}
	code, ok := bankCodeFor(banks, provisioned.BankName)
	if !ok {
		return TransferTarget{}, false
	}
	return TransferTarget{
		AccountNumber: accountNumber,
		BankCode:      code,
		AccountName:   provisioned.AccountName,
	}, true
}

// bankCodeFor reads the code the provider publishes for a bank name. The code
// is read from the provider's own bank list rather than guessed: a code the
// provider does not publish cannot be trusted to a Transfer.
func bankCodeFor(banks []provider.Bank, name string) (string, bool) {
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" {
		return "", false
	}
	for _, bank := range banks {
		if strings.ToLower(strings.TrimSpace(bank.Name)) == want {
			return bank.Code, true
		}
	}
	return "", false
}
