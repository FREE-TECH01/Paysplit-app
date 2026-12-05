package httpapi

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/salary"
)

func (a *api) salaryRoutes(router chi.Router) {
	router.Route("/salary-account", func(r chi.Router) {
		r.Use(a.authenticate)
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
	account, err := a.salary.Get(r.Context(), authCtx.user.ID)
	if err != nil {
		if errors.Is(err, salary.ErrNotFound) {
			WriteError(w, r, a.logger, NotFound("No Salary Account has been provisioned yet."))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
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
			WriteError(w, r, a.logger, ProviderUnavailable())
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
	balance, err := a.salary.Balance(r.Context(), authCtx.user.ID)
	if err != nil {
		if errors.Is(err, salary.ErrNotFound) {
			WriteError(w, r, a.logger, NotFound("No Salary Account has been provisioned yet."))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"balance": map[string]any{
			"amount_minor": balance.AmountMinor,
			"currency":     balance.Currency,
		},
	})
}
