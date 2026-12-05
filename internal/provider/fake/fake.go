// Package fake provides deterministic in-memory adapters for the provider
// ports. Tests select these adapters at process startup so failure, retry, and
// webhook behaviour can be exercised without touching a sandbox.
package fake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// Verification is a scriptable in-memory VerificationProvider.
type Verification struct {
	mu      sync.Mutex
	results []provider.VerificationResult
	err     error
	calls   int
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
		Reason:            "fake approval",
		MatchScore:        100,
	}, nil
}

// ParseWebhook decodes a JSON VerificationEvent without checking a signature.
func (f *Verification) ParseWebhook(ctx context.Context, headers http.Header, body []byte) (provider.VerificationEvent, error) {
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
	initiateCalls   int
	resolveCalls    int
}

// NewPayment returns a Payment fake with deterministic active accounts, a small
// bank list, and successful Transfers.
func NewPayment() *Payment {
	return &Payment{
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

// InitiateTransferCalls reports how many InitiateTransfer calls have been made.
func (f *Payment) InitiateTransferCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initiateCalls
}

// ResolveAccountCalls reports how many ResolveAccount calls have been made.
func (f *Payment) ResolveAccountCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolveCalls
}

// ProvisionSalaryAccount returns the configured account.
func (f *Payment) ProvisionSalaryAccount(ctx context.Context, request provider.ProvisionRequest) (provider.SalaryAccount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.provisionErr != nil {
		return provider.SalaryAccount{}, f.provisionErr
	}
	account := f.salaryAccount
	account.ProviderReference = account.ProviderReference + "-" + request.UserID
	return account, nil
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
		return provider.TransferResult{}, f.transferErr
	}
	if len(f.transferResults) > 0 {
		result := f.transferResults[0]
		f.transferResults = f.transferResults[1:]
		if result.Reference == "" {
			result.Reference = request.Reference
		}
		return result, nil
	}
	return provider.TransferResult{Reference: request.Reference, Status: provider.TransferSuccess}, nil
}

// LookupTransfer returns a deterministic success for the reference.
func (f *Payment) LookupTransfer(ctx context.Context, reference string) (provider.TransferResult, error) {
	return provider.TransferResult{Reference: reference, Status: provider.TransferSuccess}, nil
}

// ParseWebhook decodes a JSON PaymentEvent without checking a signature.
func (f *Payment) ParseWebhook(ctx context.Context, headers http.Header, body []byte) (provider.PaymentEvent, error) {
	var event provider.PaymentEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return provider.PaymentEvent{}, fmt.Errorf("fake payment webhook: %w", err)
	}
	if event.EventID == "" {
		return provider.PaymentEvent{}, errors.New("fake payment webhook: event id is required")
	}
	return event, nil
}
