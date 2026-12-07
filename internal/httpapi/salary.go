package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/salary"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitexecutions"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
)

func (a *api) salaryRoutes(router chi.Router) {
	router.Route("/salary-account", func(r chi.Router) {
		r.Use(a.authenticate)
		r.Use(a.limitAuth)
		// Money-moving surfaces require an approved Verification Status.
		r.Use(a.requireVerified)
		r.Get("/", a.handleSalaryAccount)
		r.Post("/provision", a.handleSalaryAccountProvision)
		r.Patch("/expected-date", a.handleSalaryAccountExpectedDate)
		r.Get("/balance", a.handleSalaryAccountBalance)
	})
}

func salaryAccountPayload(account *salary.Account) map[string]any {
	return map[string]any{
		"account_number":      account.AccountNumber,
		"account_name":        account.AccountName,
		"bank_name":           account.BankName,
		"status":              account.Status,
		"failure_reason":      account.FailureReason,
		"expected_salary_day": account.ExpectedSalaryDay,
	}
}

func (a *api) handleSalaryAccount(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	// A verified user is provisioned automatically: the account exists without
	// the client having to know about the provision endpoint.
	account, err := a.salary.Provision(r.Context(), a.payment, authCtx.user.ID, authCtx.user.Email)
	if err != nil {
		switch {
		case errors.Is(err, provider.ErrProviderUnavailable):
			WriteError(w, r, a.logger, ProviderUnavailable("payment"))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"salary_account": salaryAccountPayload(account)})
}

func (a *api) handleSalaryAccountProvision(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	if !decodeOptionalBody(w, r) {
		return
	}
	account, err := a.salary.Retry(r.Context(), a.payment, authCtx.user.ID, authCtx.user.Email)
	if err != nil {
		switch {
		case errors.Is(err, salary.ErrActive):
			WriteError(w, r, a.logger, Conflict("This Salary Account is already active."))
		case errors.Is(err, provider.ErrProviderUnavailable):
			WriteError(w, r, a.logger, ProviderUnavailable("payment"))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"salary_account": salaryAccountPayload(account)})
}

type expectedDateRequest struct {
	Day int `json:"day"`
}

func (a *api) handleSalaryAccountExpectedDate(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req expectedDateRequest
	if !decodeBody(w, r, &req) {
		return
	}
	account, err := a.salary.SetExpectedSalaryDay(r.Context(), authCtx.user.ID, req.Day)
	if err != nil {
		switch {
		case salary.IsValidation(err):
			WriteError(w, r, a.logger, Validation("The expected salary day must be between 1 and 31."))
		case errors.Is(err, salary.ErrNotFound):
			WriteError(w, r, a.logger, NotFound("No Salary Account has been provisioned yet."))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"salary_account": salaryAccountPayload(account)})
}

func (a *api) handleSalaryAccountBalance(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	account, err := a.salary.Get(r.Context(), authCtx.user.ID)
	if err != nil {
		if errors.Is(err, salary.ErrNotFound) {
			WriteError(w, r, a.logger, NotFound("No Salary Account has been provisioned yet."))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}

	// The balance is derived by summing postings (ADR 0006); there is no mutable
	// balance column to read.
	balance, err := a.ledger.Balance(r.Context(), "SALARY_ACCOUNT:"+authCtx.user.ID)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"balance": map[string]any{
			"account_number": account.AccountNumber,
			"amount_minor":   balance,
			"currency":       salary.Currency,
		},
	})
}

// ensureSalaryAccount provisions the user's Salary Account once KYC has approved
// them. Provisioning failure must not fail the request that unlocked it: the
// account stays failed or pending and the user can retry it.
func (a *api) ensureSalaryAccount(ctx context.Context, user *auth.User) {
	if a.salary == nil || a.payment == nil || user == nil {
		return
	}
	if _, err := a.salary.Provision(ctx, a.payment, user.ID, user.Email); err != nil {
		// Never fail the request that unlocked the account over provisioning;
		// the user can retry it from the provision endpoint.
		a.logger.Warn("salary account provisioning failed after approval",
			"error_type", fmt.Sprintf("%T", err))
	}
}

// paystackWebhookRoutes mounts the payment callback only when a secret is
// configured, so an unsigned event can never drive a Salary Payment.
func (a *api) paystackWebhookRoutes(router chi.Router) {
	if a.payment != nil && a.paymentWebhookSecretSet {
		router.Post("/webhooks/paystack", a.handlePaystackWebhook)
	}
}

// paymentEventChargeSuccess is the provider event that credits a Salary Account.
const paymentEventChargeSuccess = "charge.success"

func (a *api) handlePaystackWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		WriteError(w, r, a.logger, Validation("The webhook body is invalid."))
		return
	}
	a.processPaymentWebhook(w, r, body, false)
}

// processPaymentWebhook parses and applies one signed payment event. The real
// webhook and the documented test-only simulate-credit fallback both enter
// here, so a simulated credit cannot bypass signature verification.
func (a *api) processPaymentWebhook(w http.ResponseWriter, r *http.Request, body []byte, testMode bool) {
	event, err := a.payment.ParseWebhook(r.Context(), r.Header, body)
	if err != nil {
		if errors.Is(err, provider.ErrInvalidWebhookSignature) {
			WriteError(w, r, a.logger, Unauthorized("The webhook signature is invalid."))
			return
		}
		WriteError(w, r, a.logger, Validation("The webhook body is invalid."))
		return
	}
	if transfers.IsTransferEvent(event.Type) {
		// A Transfer callback settles, fails, or reverses one Transfer; the
		// money it committed sits in TRANSFERS_PAYABLE until then (spec §9).
		a.applyTransferWebhook(w, r, event)
		return
	}
	if event.Type != paymentEventChargeSuccess {
		// Every other event is acknowledged without side effects (spec §12).
		a.respondPaymentWebhook(w, http.StatusAccepted, map[string]any{"status": "ignored"}, testMode)
		return
	}
	receipt, err := a.salary.SalaryReceiptForEvent(r.Context(), event)
	if err != nil {
		switch {
		case errors.Is(err, salary.ErrUnknownDestination):
			// An unattributed payment is acknowledged, not retried.
			a.respondPaymentWebhook(w, http.StatusAccepted, map[string]any{"status": "ignored"}, testMode)
			return
		case errors.Is(err, salary.ErrDuplicateReceipt):
			// A replay is acknowledged without recording twice, but a
			// redelivery may arrive after a failed split execution, so the
			// execution is retried against the existing Salary Payment
			// (story 54: the split runs reliably once per salary).
			a.retryAutomaticExecution(r, event.Reference)
			a.respondPaymentWebhook(w, http.StatusAccepted, map[string]any{"status": "ignored"}, testMode)
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	// A salary credit confirming an Admin's Salary Pay-in resolves the
	// intent before the split runs, so the Admin sees the confirmation even
	// when there are no active rules.
	a.confirmPayIn(r, event.Reference, receipt.ID)

	// A confirmed Salary Payment triggers exactly one automatic Split
	// Execution (spec §8, story 54). No active rules is the quiet path:
	// the full amount simply remains Remaining Salary (story 55).
	if err := a.runAutomaticExecution(r, receipt.ID); err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	a.respondPaymentWebhook(w, http.StatusAccepted,
		map[string]any{"status": "recorded", "salary_payment": receipt.ID}, testMode)
}

// respondPaymentWebhook writes the webhook result, labelling a test-only
// simulate-credit response so a caller can never mistake it for a real credit.
func (a *api) respondPaymentWebhook(w http.ResponseWriter, status int, payload map[string]any, testMode bool) {
	if testMode {
		payload["test_mode"] = true
	}
	WriteJSON(w, status, payload)
}

// confirmPayIn resolves the pending Salary Pay-in carrying this provider
// reference. An ordinary salary credit that matches no Pay-in is not an error.
func (a *api) confirmPayIn(r *http.Request, providerReference, salaryPaymentID string) {
	if a.admin == nil {
		return
	}
	if _, err := a.admin.ConfirmPayIn(r.Context(), providerReference, salaryPaymentID); err != nil {
		a.logger.Warn("pay-in confirmation failed", "error_type", fmt.Sprintf("%T", err))
	}
}

// retryAutomaticExecution re-runs the automatic execution for an already
// recorded Salary Payment. A payment that cannot be found is a replay of an
// event that was never attributed, so it stays quiet.
func (a *api) retryAutomaticExecution(r *http.Request, providerReference string) {
	payment, err := a.salary.PaymentByProviderReference(r.Context(), salary.ProviderPayment, providerReference)
	if err != nil {
		return
	}
	// A replayed delivery for a Pay-in the first attempt confirmed is a
	// no-op; an unconfirmed one is resolved now.
	a.confirmPayIn(r, providerReference, payment.ID)
	_ = a.runAutomaticExecution(r, payment.ID)
}

// runAutomaticExecution runs the automatic Split Execution for one Salary
// Payment. Missing rules, an existing execution, or a missing payment are
// quiet outcomes; anything else is surfaced so the webhook is retried.
func (a *api) runAutomaticExecution(r *http.Request, paymentID string) error {
	if a.splitexecutions == nil {
		return nil
	}
	if _, err := a.splitexecutions.ExecuteAutomatic(r.Context(), paymentID); err != nil {
		switch {
		case errors.Is(err, splitexecutions.ErrNoActiveRules),
			errors.Is(err, splitexecutions.ErrAlreadyExecuted),
			errors.Is(err, splitexecutions.ErrPaymentNotFound):
			return nil
		}
		a.logger.Warn("automatic split execution failed", "salary_payment", paymentID, "error", err)
		return err
	}
	return nil
}

// applyTransferWebhook applies one payment callback to the Transfer it names.
// A duplicate, unknown, or mismatched event is acknowledged: the provider
// redelivers, and money that must be looked at by a human is recorded as a
// reconciliation issue rather than guessed at (spec §10 and §14).
func (a *api) applyTransferWebhook(w http.ResponseWriter, r *http.Request, event provider.PaymentEvent) {
	outcome, err := a.transfers.ApplyWebhook(r.Context(), event)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	if outcome.State == transfers.WebhookMismatch {
		// The provider settled an amount PaySplit did not commit. Acknowledged
		// so the provider stops redelivering; a human resolves the issue.
		WriteJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
		return
	}
	WriteJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}
