package transfers

import (
	"errors"
	"strings"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// Normalized failure reasons. A terminal reason stops automatic retrying: the
// User has to act on the message before the Transfer can be attempted again
// (spec §10).
const (
	ReasonInvalidAccount         = "invalid_account_number"
	ReasonAccountClosed          = "account_closed"
	ReasonDuplicateReference     = "duplicate_reference"
	ReasonInsufficientBalance    = "insufficient_balance"
	ReasonBeneficiaryUnavailable = "beneficiary_unavailable"
	ReasonAttemptsExhausted      = "attempts_exhausted"
	ReasonReversed               = "reversed_by_provider"
	// ReasonProviderTimeout is a call the provider never answered. The
	// attempt may well have reached the bank, so the Transfer is Reconciled
	// before it is repeated.
	ReasonProviderTimeout = "provider_timeout"
	// ReasonProviderUnavailable is a provider 5xx: the provider is up but
	// unwell, so the answer it gave is an answer and the attempt may be
	// repeated without a lookup.
	ReasonProviderUnavailable = "provider_unavailable"
	// ReasonProviderUnreachable is a transport failure that is neither a
	// deadline nor an answer: DNS, TLS, a reset connection. Nothing got
	// through, but the classifier will not pretend to know that, so the
	// Transfer is Reconciled like a timeout.
	ReasonProviderUnreachable = "provider_unreachable"
	ReasonRejected            = "provider_rejected"
)

// outcome is how the Transfer path reacts to one provider failure.
type outcome struct {
	// retryable marks a transient failure: timeout, provider 5xx, or a
	// provider reason on the retryable list.
	retryable bool
	// uncertain marks an attempt whose outcome the provider never confirmed,
	// so the Transfer must be Reconciled before it is attempted again.
	uncertain bool
	message   string
}

// transient covers the failures spec §10 allows to retry: a timeout, a provider
// 5xx, and the provider reasons known to be transient.
var transient = map[string]outcome{
	ReasonProviderTimeout:     {retryable: true, uncertain: true, message: "The payment provider did not answer in time. The transfer will be retried."},
	ReasonProviderUnreachable: {retryable: true, uncertain: true, message: "The payment provider could not be reached. The transfer will be retried."},
	ReasonProviderUnavailable: {retryable: true, uncertain: false, message: "The payment provider is unavailable. The transfer will be retried."},
	"timeout":                 {retryable: true, uncertain: true, message: "The payment provider did not answer in time. The transfer will be retried."},
	"timed_out":               {retryable: true, uncertain: true, message: "The payment provider did not answer in time. The transfer will be retried."},
	"network_error":           {retryable: true, uncertain: true, message: "The payment provider could not be reached. The transfer will be retried."},
	"internal_error":          {retryable: true, uncertain: true, message: "The payment provider hit an internal error. The transfer will be retried."},
	"rate_limit_exceeded":     {retryable: true, message: "The payment provider is busy. The transfer will be retried."},
	"try_again_later":         {retryable: true, message: "The payment provider asked for a later attempt. The transfer will be retried."},
}

// terminal are the provider answers no retry can fix: the User has to change
// something before the Transfer can run again (spec §10).
var terminal = map[string]outcome{
	ReasonInvalidAccount:         {message: "The bank rejected the account number. Check the beneficiary's account details and retry."},
	"invalid_account":            {message: "The bank rejected the account number. Check the beneficiary's account details and retry."},
	ReasonAccountClosed:          {message: "The beneficiary's account is closed. Add a working beneficiary and retry."},
	ReasonDuplicateReference:     {message: "This transfer was already sent to the bank. It will not be sent again."},
	ReasonInsufficientBalance:    {message: "PaySplit's payout account did not have enough funds. Try again once the account is funded."},
	ReasonBeneficiaryUnavailable: {message: "This beneficiary can no longer be paid. Update their details and retry the transfer."},
	ReasonAttemptsExhausted:      {message: "The payment provider could not be reached after several attempts. Retry manually once it is back."},
	ReasonRejected:               {message: "The bank could not complete this transfer. Check the beneficiary's details and retry."},
}

// classify maps a provider answer onto a normalized reason, the message the
// User is shown, and whether the failure may be retried automatically.
//
// A timeout and an unreachable provider both leave the attempt uncertain, so
// the Transfer is Reconciled before it runs again. A 5xx is an answer, so it is
// simply repeated.
//
// Only the reasons on the transient list retry. An answer PaySplit does not
// recognise is terminal: retrying an unknown refusal is how a bad account
// number gets charged five times over.
func classify(err error) (reason, message string, retryable, uncertain bool) {
	if err == nil {
		return ReasonRejected, terminal[ReasonRejected].message, false, false
	}

	// The sentinel is checked before the string, so a wrapped provider error
	// is classified by what the adapter proved rather than by how it read.
	switch {
	case errors.Is(err, provider.ErrProviderTimeout):
		reason = ReasonProviderTimeout
	case errors.Is(err, provider.ErrProviderUnavailable):
		reason = ReasonProviderUnreachable
	default:
		raw := strings.TrimSpace(err.Error())
		if known, ok := transient[raw]; ok {
			return raw, known.message, true, known.uncertain
		}
		if known, ok := terminal[raw]; ok {
			return raw, known.message, false, false
		}
		// A bare error string is a provider we have not normalised yet.
		// Surface it as the rejection it is rather than retrying it forever.
		return ReasonRejected, terminal[ReasonRejected].message, false, false
	}

	known := transient[reason]
	return reason, known.message, known.retryable, known.uncertain
}
