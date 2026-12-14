// Package fake provides deterministic in-memory adapters for the provider
// ports. Tests select these adapters at process startup so failure, retry, and
// webhook behaviour can be exercised without touching a sandbox.
package fake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"sync"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// WebhookSignatureHeader is the header the fakes check when a webhook secret is
// configured.
const WebhookSignatureHeader = "X-Fake-Signature"

// Verification is a scriptable in-memory VerificationProvider.
type Verification struct {
	mu            sync.Mutex
	results       []provider.VerificationResult
	err           error
	webhookSecret string
	calls         int
}

// NewVerification returns a Verification fake that approves by default.
func NewVerification() *Verification {
	return &Verification{}
}

// QueueResult makes the next VerifyIdentity call return result. Results are
// consumed in order.
func (f *Verification) QueueResult(result provider.VerificationResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results = append(f.results, result)
}

// SetError makes every subsequent VerifyIdentity call fail with err.
func (f *Verification) SetError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// SetWebhookSecret enables signature checking on ParseWebhook. When set, the
// request must carry a matching WebhookSignatureHeader.
func (f *Verification) SetWebhookSecret(secret string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.webhookSecret = secret
}

// Calls reports how many VerifyIdentity calls have been made.
func (f *Verification) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// VerifyIdentity returns queued results in order, then an approval.
func (f *Verification) VerifyIdentity(ctx context.Context, request provider.VerificationRequest) (provider.VerificationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++

	if f.err != nil {
		return provider.VerificationResult{}, f.err
	}
	if len(f.results) > 0 {
		result := f.results[0]
		f.results = f.results[1:]
		return result, nil
	}
	return provider.VerificationResult{
		ProviderReference: "fake-verification-" + request.UserID,
		Status:            provider.VerificationApproved,
		IdentityFound:     true,
		Reason:            "fake approval",
		MatchScore:        100,
	}, nil
}

// ParseWebhook decodes a JSON VerificationEvent. When a webhook secret is
// configured it also verifies the fake signature header.
func (f *Verification) ParseWebhook(ctx context.Context, headers http.Header, body []byte) (provider.VerificationEvent, error) {
	f.mu.Lock()
	secret := f.webhookSecret
	f.mu.Unlock()
	if secret != "" && headers.Get(WebhookSignatureHeader) != secret {
		return provider.VerificationEvent{}, provider.ErrInvalidWebhookSignature
	}

	var event provider.VerificationEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return provider.VerificationEvent{}, fmt.Errorf("fake verification webhook: %w", err)
	}
	if event.ProviderReference == "" {
		return provider.VerificationEvent{}, errors.New("fake verification webhook: provider reference is required")
	}
	return event, nil
}

// Payment is a scriptable in-memory PaymentProvider.
type Payment struct {
	mu sync.Mutex

	salaryAccount   provider.SalaryAccount
	provisionErr    error
	transferResults []provider.TransferResult
	transferErr     error
	lookupResults   []provider.TransferResult
	lookupErr       error
	webhookSecret   string
	// recorded is the provider's own view of what it was asked to pay, keyed
	// by the reference the caller used.
	recorded       map[string]provider.TransferResult
	references     []string
	initiateCalls  int
	resolveCalls   int
	lookupCalls    int
	provisionCalls int
}

// NewPayment returns a Payment fake with deterministic active accounts, a small
// bank list, and successful Transfers.
func NewPayment() *Payment {
	return &Payment{
		recorded: map[string]provider.TransferResult{},
		salaryAccount: provider.SalaryAccount{
			ProviderReference: "fake-salary-account",
			AccountNumber:     "0123456789",
			AccountName:       "PAYSPLIT TEST USER",
			BankName:          "Test Bank",
			Status:            provider.SalaryAccountActive,
		},
	}
}

// SetSalaryAccount changes the account returned by ProvisionSalaryAccount.
func (f *Payment) SetSalaryAccount(account provider.SalaryAccount) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.salaryAccount = account
}

// SetProvisionError makes ProvisionSalaryAccount fail with err.
func (f *Payment) SetProvisionError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.provisionErr = err
}

// QueueTransferResult makes the next InitiateTransfer call return result.
func (f *Payment) QueueTransferResult(result provider.TransferResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transferResults = append(f.transferResults, result)
}

// SetTransferError makes every subsequent InitiateTransfer call fail with err.
func (f *Payment) SetTransferError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transferErr = err
}

// QueueLookupResult makes the next LookupTransfer call return result.
func (f *Payment) QueueLookupResult(result provider.TransferResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookupResults = append(f.lookupResults, result)
}

// SetLookupError makes every subsequent LookupTransfer call fail with err.
func (f *Payment) SetLookupError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookupErr = err
}

// SetWebhookSecret enables signature checking on ParseWebhook. When set, the
// request must carry a matching WebhookSignatureHeader.
func (f *Payment) SetWebhookSecret(secret string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.webhookSecret = secret
}

// InitiateTransferCalls reports how many InitiateTransfer calls have been made.
func (f *Payment) InitiateTransferCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initiateCalls
}

// LookupTransferCalls reports how many LookupTransfer calls have been made.
func (f *Payment) LookupTransferCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lookupCalls
}

// ResolveAccountCalls reports how many ResolveAccount calls have been made.
func (f *Payment) ResolveAccountCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolveCalls
}

// ProvisionCalls reports how many ProvisionSalaryAccount calls have been made.
func (f *Payment) ProvisionCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.provisionCalls
}

// ProvisionSalaryAccount returns the configured account.
func (f *Payment) ProvisionSalaryAccount(ctx context.Context, request provider.ProvisionRequest) (provider.SalaryAccount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.provisionCalls++
	if f.provisionErr != nil {
		return provider.SalaryAccount{}, f.provisionErr
	}
	account := f.salaryAccount
	account.ProviderReference = account.ProviderReference + "-" + request.UserID
	account.AccountNumber = fakeAccountNumber(request.UserID)
	return account, nil
}

// fakeAccountNumber derives a distinct ten-digit number per user. A real
// provider issues one number per Salary Account; sharing one would make a
// credit ambiguous about which user it belongs to.
func fakeAccountNumber(userID string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(userID))
	return fmt.Sprintf("%03d%07d", h.Sum32()%1000, h.Sum32()%10_000_000)
}

// ListBanks returns a stable bank list.
func (f *Payment) ListBanks(ctx context.Context) ([]provider.Bank, error) {
	return []provider.Bank{
		{Code: "001", Name: "Test Bank"},
		{Code: "002", Name: "Second Test Bank"},
	}, nil
}

// ResolveAccount confirms every account as "FAKE RESOLVED NAME".
func (f *Payment) ResolveAccount(ctx context.Context, request provider.ResolveAccountRequest) (provider.ResolvedAccount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolveCalls++
	return provider.ResolvedAccount{AccountName: "FAKE RESOLVED NAME"}, nil
}

// InitiateTransfer returns a queued result, then a deterministic success.
func (f *Payment) InitiateTransfer(ctx context.Context, request provider.TransferRequest) (provider.TransferResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initiateCalls++

	if f.transferErr != nil {
		// A call that errored is recorded nowhere: whether the provider took
		// the payment is exactly what the caller cannot know.
		return provider.TransferResult{}, f.transferErr
	}

	var result provider.TransferResult
	if len(f.transferResults) > 0 {
		result = f.transferResults[0]
		f.transferResults = f.transferResults[1:]
	} else {
		result = provider.TransferResult{Status: provider.TransferSuccess}
	}
	if result.Reference == "" {
		result.Reference = request.Reference
	}
	if result.Status != provider.TransferPending {
		f.recorded[request.Reference] = result
	}
	f.references = append(f.references, request.Reference)
	// A cached recipient code is reused; otherwise a deterministic code is
	// "created" so callers can cache it on the Beneficiary row.
	if result.RecipientCode == "" {
		if request.RecipientCode != "" {
			result.RecipientCode = request.RecipientCode
		} else {
			result.RecipientCode = "rec_" + request.Reference
		}
	}
	return result, nil
}

// LookupTransfer answers from what the provider was told: a queued result
// first, then the last outcome recorded for that reference. A reference the
// provider never saw is ErrTransferNotFound, which is how Reconciliation tells
// an attempt that never landed from one that is still in flight.
func (f *Payment) LookupTransfer(ctx context.Context, reference string) (provider.TransferResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookupCalls++

	if f.lookupErr != nil {
		return provider.TransferResult{}, f.lookupErr
	}
	if len(f.lookupResults) > 0 {
		result := f.lookupResults[0]
		f.lookupResults = f.lookupResults[1:]
		if result.Reference == "" {
			result.Reference = reference
		}
		return result, nil
	}
	if recorded, ok := f.recorded[reference]; ok {
		recorded.Reference = reference
		return recorded, nil
	}
	return provider.TransferResult{}, provider.ErrTransferNotFound
}

// InitiatedReferences reports the provider references the fake has been asked
// to pay, in the order they arrived. A retry that reuses a reference shows up
// once per attempt under the same name, and a second payment would show up as a
// different one.
func (f *Payment) InitiatedReferences() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.references...)
}

// SignWebhook returns the headers ParseWebhook accepts for body. The test-only
// simulate-credit fallback uses it so the event still passes signature checks.
func (f *Payment) SignWebhook(body []byte) http.Header {
	f.mu.Lock()
	secret := f.webhookSecret
	f.mu.Unlock()
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	if secret != "" {
		headers.Set(WebhookSignatureHeader, secret)
	}
	return headers
}

// ParseWebhook decodes a JSON PaymentEvent. When a webhook secret is
// configured it also verifies the fake signature header.
func (f *Payment) ParseWebhook(ctx context.Context, headers http.Header, body []byte) (provider.PaymentEvent, error) {
	f.mu.Lock()
	secret := f.webhookSecret
	f.mu.Unlock()
	if secret != "" && headers.Get(WebhookSignatureHeader) != secret {
		return provider.PaymentEvent{}, provider.ErrInvalidWebhookSignature
	}

	var event provider.PaymentEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return provider.PaymentEvent{}, fmt.Errorf("fake payment webhook: %w", err)
	}
	if event.EventID == "" {
		return provider.PaymentEvent{}, errors.New("fake payment webhook: event id is required")
	}
	return event, nil
}

// Email is the deterministic EmailProvider for tests: it records every
// message and can be told to fail the first N sends.
type Email struct {
	mu       sync.Mutex
	Sent     []provider.EmailMessage
	Failures int
}

// NewEmail builds an Email fake that succeeds.
func NewEmail() *Email { return &Email{} }

// SendEmail records the message, or fails while the failure budget lasts.
func (e *Email) SendEmail(_ context.Context, message provider.EmailMessage) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Failures > 0 {
		e.Failures--
		return errors.New("fake email: provider unavailable")
	}
	e.Sent = append(e.Sent, message)
	return nil
}
