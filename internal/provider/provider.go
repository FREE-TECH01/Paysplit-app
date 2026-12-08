// Package provider defines the ports through which PaySplit talks to third-party
// identity and payment providers. The ledger, split engine, and scheduler must
// depend only on these interfaces, never on a concrete provider SDK.
package provider

import (
	"context"
	"errors"
	"net/http"
	"time"
)

var (
	// ErrProviderUnavailable signals a provider call that produced no usable
	// answer: a timeout, a 5xx, or a transport failure. Callers that retry
	// treat it as transient. Everything else an adapter returns -- a refusal,
	// a malformed body, a rejected request -- is deliberately *not* wrapped in
	// it, because retrying those cannot help and would charge the same bad
	// attempt over and over. The two sentinels below narrow this one where the
	// caller has to know whether the answer is unknown or merely broken.
	ErrProviderUnavailable = errors.New("provider unavailable")
	// ErrProviderTimeout narrows ErrProviderUnavailable to a call that did
	// not complete in time. The answer is unknown, so the attempt is
	// uncertain and must be reconciled rather than repeated blindly.
	ErrProviderTimeout = errors.New("provider timeout")
	// ErrProviderServerError narrows ErrProviderUnavailable to a 5xx answer.
	// The provider is up but unwell, so the call may be repeated.
	ErrProviderServerError = errors.New("provider server error")
	// ErrInvalidWebhookSignature rejects a callback whose signature check fails.
	ErrInvalidWebhookSignature = errors.New("invalid webhook signature")
	// ErrTransferNotFound reports a provider that has no record of a Transfer
	// reference. Reconciliation reads it as "this attempt never reached the
	// provider", which is what makes a retry after a timeout safe.
	ErrTransferNotFound = errors.New("provider: transfer not found")
)

// VerificationStatus is the normalized outcome of an identity check. It uses
// the canonical Verification Status vocabulary from GLOSSARY.md. A provider
// result is one of approved, action_required, rejected, or pending_review; the
// remaining states describe the User's persisted lifecycle. A timeout or 5xx is
// returned as ErrProviderUnavailable, not as a status.
type VerificationStatus string

const (
	VerificationNotStarted             VerificationStatus = "not_started"
	VerificationInProgress             VerificationStatus = "in_progress"
	VerificationPendingReview          VerificationStatus = "pending_review"
	VerificationActionRequired         VerificationStatus = "action_required"
	VerificationApproved               VerificationStatus = "approved"
	VerificationRejected               VerificationStatus = "rejected"
	VerificationReVerificationRequired VerificationStatus = "re_verification_required"
)

// IdentifierType is the kind of Nigerian identity number supplied for KYC.
type IdentifierType string

const (
	IdentifierBVN IdentifierType = "bvn"
	IdentifierNIN IdentifierType = "nin"
)

// VerificationRequest is the identity and selfie payload sent for KYC. Values
// in this struct are sensitive and must never be logged.
type VerificationRequest struct {
	UserID         string
	Country        string
	IdentifierType IdentifierType
	Identifier     string
	SelfieBase64   string
}

// VerificationResult is the normalized provider response. Raw identity data is
// not part of the result.
type VerificationResult struct {
	ProviderReference string
	Status            VerificationStatus
	Reason            string
	MatchScore        int
	// IdentityFound reports whether the provider resolved the identifier to
	// a real record. Approval requires it: a score the provider could not
	// attach to an identity proves nothing (spec section 5).
	IdentityFound bool
}

// VerificationEvent is a normalized asynchronous verification callback.
//
// IdentityFound and MatchScore carry the evidence an approval rests on. The KYC
// slice holds a callback to the same approval rule it holds the synchronous
// answer to, so an adapter whose callback carries no evidence reports
// IdentityFound false and MatchScore zero rather than guessing: an unevidenced
// approval must not unlock money movement just because it arrived by callback
// instead of by answer.
type VerificationEvent struct {
	EventID           string
	ProviderReference string
	Status            VerificationStatus
	Reason            string
	IdentityFound     bool
	MatchScore        int
}

// VerificationProvider performs identity verification and parses its webhooks.
type VerificationProvider interface {
	VerifyIdentity(ctx context.Context, request VerificationRequest) (VerificationResult, error)
	ParseWebhook(ctx context.Context, headers http.Header, body []byte) (VerificationEvent, error)
}

// SalaryAccountStatus is the normalized state of a provisioned Salary Account.
type SalaryAccountStatus string

const (
	SalaryAccountPending  SalaryAccountStatus = "pending"
	SalaryAccountActive   SalaryAccountStatus = "active"
	SalaryAccountFailed   SalaryAccountStatus = "failed"
	SalaryAccountDisabled SalaryAccountStatus = "disabled"
)

// TransferStatus is the normalized state of an external Transfer.
type TransferStatus string

const (
	TransferPending    TransferStatus = "pending"
	TransferProcessing TransferStatus = "processing"
	TransferSuccess    TransferStatus = "success"
	TransferFailed     TransferStatus = "failed"
	TransferRetrying   TransferStatus = "retrying"
)

// ProvisionRequest asks the payment provider for a dedicated Salary Account.
type ProvisionRequest struct {
	UserID        string
	Email         string
	Country       string
	PreferredBank string
}

// SalaryAccount is the provider's view of a Salary Account. AccountNumber is
// sensitive and must never be logged.
type SalaryAccount struct {
	ProviderReference string
	AccountNumber     string
	AccountName       string
	BankName          string
	Status            SalaryAccountStatus
}

// Bank is one entry in the payment provider's bank list.
type Bank struct {
	Code string
	Name string
}

// ResolveAccountRequest asks the provider to confirm an external account name.
type ResolveAccountRequest struct {
	AccountNumber string
	BankCode      string
}

// ResolvedAccount is a confirmed external account.
type ResolvedAccount struct {
	AccountName string
}

// TransferRequest is a single idempotent external payment attempt. Reference is
// stable across retries so the provider can deduplicate.
type TransferRequest struct {
	Reference     string
	AmountMinor   int64
	Currency      string
	AccountNumber string
	BankCode      string
	AccountName   string
	Narration     string
}

// TransferResult is the normalized provider view of a Transfer.
type TransferResult struct {
	Reference     string
	Status        TransferStatus
	FailureReason string
}

// PaymentEvent is a normalized payment provider webhook.
type PaymentEvent struct {
	EventID     string
	Type        string
	Reference   string
	AmountMinor int64
	Currency    string
	// Destination is the provider account the credit landed in, which is how
	// a salary credit is attributed to a User.
	Destination string
	// OccurredAt is when the provider recorded the credit.
	OccurredAt time.Time
}

// WebhookSigner is implemented by payment adapters that can sign an outbound
// event. The test-only simulate-credit fallback uses it to emit a signed event
// through the same webhook handler rather than bypassing signature checks.
type WebhookSigner interface {
	SignWebhook(body []byte) http.Header
}

// PaymentProvider provisions Salary Accounts, resolves beneficiaries, moves
// money, and verifies payment webhooks.
type PaymentProvider interface {
	ProvisionSalaryAccount(ctx context.Context, request ProvisionRequest) (SalaryAccount, error)
	ListBanks(ctx context.Context) ([]Bank, error)
	ResolveAccount(ctx context.Context, request ResolveAccountRequest) (ResolvedAccount, error)
	InitiateTransfer(ctx context.Context, request TransferRequest) (TransferResult, error)
	LookupTransfer(ctx context.Context, reference string) (TransferResult, error)
	ParseWebhook(ctx context.Context, headers http.Header, body []byte) (PaymentEvent, error)
}

// EmailMessage is one transactional email the notifications worker sends.
// IdempotencyKey lets the provider deduplicate a redelivered send, so a
// retry can never reach the recipient twice (spec §13).
type EmailMessage struct {
	To             string
	Subject        string
	Body           string
	IdempotencyKey string
}

// EmailProvider sends transactional email. The Resend adapter is the real
// implementation; the fake is the deterministic default for tests.
type EmailProvider interface {
	SendEmail(ctx context.Context, message EmailMessage) error
}
