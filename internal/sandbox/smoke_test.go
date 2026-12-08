package sandbox

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/providers"
)

// These tests are the sandbox smoke suite. They are the only tests in this
// repository that talk to a real provider, and they are the only thing that
// would confirm the Dojah and Paystack wire shapes against a live API: every
// other provider test runs against a fake adapter or a recorded fixture.
//
// Each test opens with requireSandbox, which skips unless SANDBOX_SMOKE is set
// and the credentials it names are present. With no secrets configured the
// whole file skips and the package still passes, which is what keeps CI green.

// sandboxCallTimeout bounds one live run. The adapters carry their own client
// timeouts; this is the ceiling on a test that makes several calls.
const sandboxCallTimeout = 90 * time.Second

// smokeTransferAmountMinor is ₦50, the smallest amount worth proving a transfer
// end to end. It is test-mode money: no real naira moves while the suite
// refuses a live secret key.
const smokeTransferAmountMinor int64 = 5000

// requireSandbox skips the test unless the smoke suite is opted in and every
// named environment variable is set. It is the only door into a live call.
func requireSandbox(t *testing.T, required ...string) {
	t.Helper()
	run, reason := gate(os.Getenv, required...)
	if !run {
		t.Skipf("sandbox smoke suite skipped: %s", reason)
	}
}

// dojahAdapter returns the Dojah adapter selected for this environment, built
// through the same selection production uses so the suite also covers adapter
// selection. It gates itself, so no test can reach the sandbox by forgetting
// to check, and it never logs a credential.
func dojahAdapter(t *testing.T) provider.VerificationProvider {
	t.Helper()
	requireSandbox(t, DojahAppIDVar, DojahAppKeyVar)
	set, err := providers.New(providers.Options{
		Verification:              "dojah",
		Payment:                   "fake",
		Email:                     "fake",
		VerificationAppID:         strings.TrimSpace(os.Getenv(DojahAppIDVar)),
		VerificationAppKey:        strings.TrimSpace(os.Getenv(DojahAppKeyVar)),
		VerificationBaseURL:       strings.TrimSpace(os.Getenv(DojahBaseURLVar)),
		VerificationWebhookSecret: strings.TrimSpace(os.Getenv("VERIFICATION_WEBHOOK_SECRET")),
	})
	if err != nil {
		t.Fatalf("providers.New() error = %v", err)
	}
	return set.Verification
}

// paystackAdapter returns the Paystack adapter selected for this environment.
// A live secret key is refused here rather than skipped: spending real money is
// a misconfiguration, not an absence.
func paystackAdapter(t *testing.T) provider.PaymentProvider {
	t.Helper()
	requireSandbox(t, PaystackSecretKeyVariable)
	if safe, reason := sandboxSafe(os.Getenv); !safe {
		t.Fatalf("%s", reason)
	}
	set, err := providers.New(providers.Options{
		Verification:         "fake",
		Payment:              "paystack",
		Email:                "fake",
		PaymentSecretKey:     strings.TrimSpace(os.Getenv(PaystackSecretKeyVariable)),
		PaymentBaseURL:       strings.TrimSpace(os.Getenv(PaystackBaseURLVar)),
		PaymentWebhookSecret: strings.TrimSpace(os.Getenv(PaymentWebhookSecretVariable)),
	})
	if err != nil {
		t.Fatalf("providers.New() error = %v", err)
	}
	return set.Payment
}

// sandboxContext bounds one live run.
func sandboxContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), sandboxCallTimeout)
	t.Cleanup(cancel)
	return ctx
}

// TestDojahVerifiesAnIdentityInTheSandbox is the KYC coverage of the suite: it
// sends one real identity check to the Dojah sandbox and asserts the answer
// comes back on the wire the adapter reads.
//
// What it proves is that the credentials, the request shape, and the response
// decoding agree with the live sandbox. It deliberately does not assert an
// approval: which verdict the sandbox returns belongs to the test identity it
// is given, not to the adapter. The one thing it does hold to is the invariant
// the KYC slice depends on — an approval must carry a resolved identity.
func TestDojahVerifiesAnIdentityInTheSandbox(t *testing.T) {
	// The gate is checked first so the reason a run skipped names the
	// credentials, which are the ones an operator configures, ahead of the test
	// data they would supply.
	verification := dojahAdapter(t)

	identifier := strings.TrimSpace(os.Getenv(IdentityVariable))
	selfie := strings.TrimSpace(os.Getenv(SelfieVariable))
	if identifier == "" || selfie == "" {
		missing := make([]string, 0, 2)
		if identifier == "" {
			missing = append(missing, IdentityVariable)
		}
		if selfie == "" {
			missing = append(missing, SelfieVariable)
		}
		t.Skipf("sandbox smoke suite skipped: the Dojah sandbox needs a test identity and selfie; %s not set",
			strings.Join(missing, ", "))
	}

	result, err := verification.VerifyIdentity(sandboxContext(t), provider.VerificationRequest{
		UserID:         "smoke-user",
		Country:        "NG",
		IdentifierType: provider.IdentifierBVN,
		Identifier:     identifier,
		SelfieBase64:   selfie,
	})
	if err != nil {
		t.Fatalf("VerifyIdentity() against the Dojah sandbox error = %v", err)
	}

	// Dojah names the attempt in a response header, and it is the
	// deduplication unit the KYC slice stores.
	if result.ProviderReference == "" {
		t.Errorf("ProviderReference is empty; Dojah names the attempt in the %q header", providers.DojahRequestIDHeader)
	}
	switch result.Status {
	case provider.VerificationApproved, provider.VerificationActionRequired,
		provider.VerificationRejected, provider.VerificationPendingReview:
	default:
		t.Errorf("Status = %q, want one of the normalized verification statuses", result.Status)
	}
	if result.Status == provider.VerificationApproved && !result.IdentityFound {
		t.Error("Status = approved with IdentityFound = false; the adapter must not approve an identity the provider could not resolve")
	}
	// The identifier and the selfie are sensitive and are never logged.
	t.Logf("dojah sandbox verification: status=%s match_score=%d identity_found=%t",
		result.Status, result.MatchScore, result.IdentityFound)
}

// TestPaystackProvisionsASalaryAccountInTheSandbox is the DVA coverage: it asks
// the sandbox to assign a dedicated virtual account and asserts the answer
// carries the account the Salary Account needs.
func TestPaystackProvisionsASalaryAccountInTheSandbox(t *testing.T) {
	payment := paystackAdapter(t)
	account := provisionSalaryAccount(t, payment)

	if account.AccountNumber == "" {
		t.Error("AccountNumber is empty; a Salary Account cannot be credited without one")
	}
	if account.AccountName == "" {
		t.Error("AccountName is empty; the sandbox did not name the account")
	}
	if account.BankName == "" {
		t.Error("BankName is empty; the sandbox did not say which bank holds the account")
	}
	if account.Status != provider.SalaryAccountActive {
		t.Errorf("Status = %q, want active for an assigned account", account.Status)
	}
	// The account number is sensitive and is never logged.
	t.Logf("paystack sandbox salary account: status=%s bank=%s", account.Status, account.BankName)
}

// TestPaystackListsTheBanksItPublishes covers the bank list the suite reads
// bank codes from: without it, a Beneficiary's bank code cannot be trusted.
func TestPaystackListsTheBanksItPublishes(t *testing.T) {
	payment := paystackAdapter(t)

	banks, err := payment.ListBanks(sandboxContext(t))
	if err != nil {
		t.Fatalf("ListBanks() against the Paystack sandbox error = %v", err)
	}
	if len(banks) == 0 {
		t.Fatal("ListBanks() returned no banks; the sandbox published an empty bank list")
	}
	for _, bank := range banks {
		if bank.Code == "" || bank.Name == "" {
			t.Errorf("bank %+v has an empty code or name", bank)
		}
	}
	t.Logf("paystack sandbox published %d banks", len(banks))
}

// TestPaystackResolvesAnAccountInTheSandbox covers bank resolution against a
// live sandbox, and cross-checks two independent answers: the name the
// provider gave when it assigned the account, and the name it holds for that
// account number. They are the same account, so they must agree.
//
// The account is provisioned here rather than reused from the provisioning
// test: the tests stay independent and no ordering between them is assumed.
func TestPaystackResolvesAnAccountInTheSandbox(t *testing.T) {
	payment := paystackAdapter(t)
	account := provisionSalaryAccount(t, payment)

	banks, err := payment.ListBanks(sandboxContext(t))
	if err != nil {
		t.Fatalf("ListBanks() against the Paystack sandbox error = %v", err)
	}
	code, ok := bankCodeFor(banks, account.BankName)
	if !ok {
		t.Fatalf("the bank list does not carry %q, the bank the Salary Account was assigned in, so the account cannot be resolved",
			account.BankName)
	}

	resolved, err := payment.ResolveAccount(sandboxContext(t), provider.ResolveAccountRequest{
		AccountNumber: account.AccountNumber,
		BankCode:      code,
	})
	if err != nil {
		t.Fatalf("ResolveAccount() against the Paystack sandbox error = %v", err)
	}
	if !sameName(resolved.AccountName, account.AccountName) {
		t.Errorf("ResolveAccount() named the account %q but provisioning named it %q",
			resolved.AccountName, account.AccountName)
	}
	t.Logf("paystack sandbox resolved the provisioned account in bank %s", account.BankName)
}

// TestPaystackPaysAHappyPathTransferInTheSandbox is the money coverage: one
// real transfer, then the provider's own view of the same reference. A
// reference the provider has never heard of would mean the attempt never
// landed, which is exactly what Reconciliation relies on not happening.
//
// The beneficiary is the one the operator named if they named one, and
// otherwise the Salary Account the suite provisioned here — so a run carrying
// only credentials still attempts a real transfer.
func TestPaystackPaysAHappyPathTransferInTheSandbox(t *testing.T) {
	payment := paystackAdapter(t)

	account := provisionSalaryAccount(t, payment)
	banks, err := payment.ListBanks(sandboxContext(t))
	if err != nil {
		t.Fatalf("ListBanks() against the Paystack sandbox error = %v", err)
	}
	target, ok := transferTarget(os.Getenv, account, banks)
	if !ok {
		t.Skipf("sandbox smoke suite skipped: no beneficiary to pay. Set %s, %s and %s, or let the suite provision a Salary Account it can pay",
			TransferAccountVariable, TransferBankCodeVariable, TransferAccountNameVariable)
	}

	// The reference is the idempotency unit: it must survive the round trip
	// unchanged so a retry is deduplicated rather than paid twice.
	reference := fmt.Sprintf("PAYsplit-SMOKE-%d", time.Now().UnixNano())
	result, err := payment.InitiateTransfer(sandboxContext(t), provider.TransferRequest{
		Reference:     reference,
		AmountMinor:   smokeTransferAmountMinor,
		Currency:      "NGN",
		AccountNumber: target.AccountNumber,
		BankCode:      target.BankCode,
		AccountName:   target.AccountName,
		Narration:     "PaySplit sandbox smoke test",
	})
	if err != nil {
		t.Fatalf("InitiateTransfer() against the Paystack sandbox error = %v", err)
	}
	if result.Reference != reference {
		t.Errorf("InitiateTransfer() Reference = %q, want the reference sent, %q", result.Reference, reference)
	}
	if !knownTransferStatus(result.Status) {
		t.Errorf("InitiateTransfer() Status = %q, want one of the normalized transfer statuses", result.Status)
	}

	// The provider must know the reference it was just given. The status may
	// still be in flight, so only the reference is held to.
	looked, err := payment.LookupTransfer(sandboxContext(t), reference)
	if errors.Is(err, provider.ErrTransferNotFound) {
		t.Fatalf("LookupTransfer(%q) reported the provider has no record of the transfer it was just initiated", reference)
	}
	if err != nil {
		t.Fatalf("LookupTransfer() against the Paystack sandbox error = %v", err)
	}
	if looked.Reference != reference {
		t.Errorf("LookupTransfer() Reference = %q, want %q", looked.Reference, reference)
	}
	t.Logf("paystack sandbox transfer: initiated %s, provider reports %s", result.Status, looked.Status)
}

// recordedPaystackCharge is the shape Paystack publishes for a successful
// charge callback, in the shape the sandbox's test-mode credits arrive. It is
// the same shape internal/providers decodes from its recorded fixture; the
// suite re-reads it here so the callback path is covered wherever the suite
// runs.
const recordedPaystackCharge = `{"event":"charge.success","createdAt":1731000000,"data":{"id":3489123,"domain":"test","status":"success","reference":"PS-SMOKE-CHARGE-1","amount":25000000,"currency":"NGN","paidAt":"2024-11-07T21:20:00.000Z","createdAt":"2024-11-07T21:19:58.000Z","details":{"account_number":"0123456789","bank":"test-bank","name":"PAYSPLIT TEST USER"},"customer":{"email":"smoke@example.com"}}}`

// TestPaystackReadsACallbackInTheShapeItPublishes covers the callback shape the
// sandbox delivers.
//
// This is a recorded shape, not a live capture, and it cannot be anything
// else: a callback arrives at a URL the provider can reach, and a CI runner has
// none. What the test does prove is that a callback signed the way Paystack
// signs is accepted and decoded onto the port, and that one which is not is
// refused before its body is trusted. The live half of that path — a real
// delivery — is the part this suite cannot make, and it stays unverified.
func TestPaystackReadsACallbackInTheShapeItPublishes(t *testing.T) {
	requireSandbox(t, PaystackSecretKeyVariable, PaymentWebhookSecretVariable)
	payment := paystackAdapter(t)

	secret := strings.TrimSpace(os.Getenv(PaymentWebhookSecretVariable))
	body := []byte(recordedPaystackCharge)

	t.Run("a callback the provider would have signed", func(t *testing.T) {
		headers := http.Header{}
		headers.Set(providers.PaystackSignatureHeader, signWithSHA512(secret, body))

		event, err := payment.ParseWebhook(sandboxContext(t), headers, body)
		if err != nil {
			t.Fatalf("ParseWebhook() error = %v", err)
		}
		if event.Type != "charge.success" {
			t.Errorf("Type = %q, want charge.success", event.Type)
		}
		if event.Reference != "PS-SMOKE-CHARGE-1" {
			t.Errorf("Reference = %q, want PS-SMOKE-CHARGE-1", event.Reference)
		}
		if event.AmountMinor != 25000000 {
			t.Errorf("AmountMinor = %d, want 25000000", event.AmountMinor)
		}
		if event.Currency != "NGN" {
			t.Errorf("Currency = %q, want NGN", event.Currency)
		}
		// The credit is attributed to the Salary Account it landed in.
		if event.Destination != "0123456789" {
			t.Errorf("Destination = %q, want 0123456789", event.Destination)
		}
		if event.EventID == "" {
			t.Error("EventID is empty; a callback must be deduplicated on something")
		}
		if event.OccurredAt.IsZero() {
			t.Error("OccurredAt is zero; the time the provider recorded the credit is lost")
		} else if event.OccurredAt.Location() != time.UTC {
			t.Errorf("OccurredAt = %s, want UTC", event.OccurredAt)
		}
	})

	t.Run("a callback whose body was altered after signing", func(t *testing.T) {
		tampered := []byte(`{"event":"charge.success","data":{"id":3489123,"reference":"PS-SMOKE-CHARGE-1","amount":1,"currency":"NGN","details":{"account_number":"0123456789"}}}`)
		headers := http.Header{}
		headers.Set(providers.PaystackSignatureHeader, signWithSHA512(secret, body))

		_, err := payment.ParseWebhook(sandboxContext(t), headers, tampered)
		if !errors.Is(err, provider.ErrInvalidWebhookSignature) {
			t.Errorf("ParseWebhook() error = %v, want ErrInvalidWebhookSignature", err)
		}
	})

	t.Run("a callback carrying no signature", func(t *testing.T) {
		_, err := payment.ParseWebhook(sandboxContext(t), http.Header{}, body)
		if !errors.Is(err, provider.ErrInvalidWebhookSignature) {
			t.Errorf("ParseWebhook() error = %v, want ErrInvalidWebhookSignature", err)
		}
	})
}

// signWithSHA512 signs a callback the way Paystack signs one: HMAC-SHA512 over
// the raw body, hex encoded. The suite computes it itself rather than asking
// the adapter to, so the test is not checking the adapter against its own
// arithmetic.
func signWithSHA512(secret string, body []byte) string {
	mac := hmac.New(sha512.New, []byte(secret))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// provisionSalaryAccount assigns one Salary Account in the sandbox. It fails
// the test rather than skipping: with the gate already passed, a provider that
// will not assign an account is the finding the suite exists to report.
func provisionSalaryAccount(t *testing.T, payment provider.PaymentProvider) provider.SalaryAccount {
	t.Helper()
	account, err := payment.ProvisionSalaryAccount(sandboxContext(t), provider.ProvisionRequest{
		UserID:        "smoke-user",
		Email:         fmt.Sprintf("paysplit-smoke-%d@example.com", time.Now().UnixNano()),
		Country:       "NG",
		PreferredBank: "test-bank",
	})
	if err != nil {
		t.Fatalf("ProvisionSalaryAccount() against the Paystack sandbox error = %v", err)
	}
	return account
}

func knownTransferStatus(status provider.TransferStatus) bool {
	switch status {
	case provider.TransferPending, provider.TransferProcessing, provider.TransferSuccess,
		provider.TransferFailed, provider.TransferRetrying:
		return true
	}
	return false
}

// sameName compares two account names the way the provider names them: the
// casing is the provider's, not PaySplit's.
func sameName(got, want string) bool {
	return strings.EqualFold(strings.TrimSpace(got), strings.TrimSpace(want))
}
