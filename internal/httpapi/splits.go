package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/splitexecutions"
)

// splitRoutes mounts the Split endpoints (spec §9 endpoint surface). Run Now
// is the only one issue 13 owns; history reads (GET /splits) land with issue 14.
func (a *api) splitRoutes(router chi.Router) {
	router.Route("/splits", func(r chi.Router) {
		r.Use(a.authenticate)
		// Run Now moves money, so it is gated like the other manual money
		// endpoints: verified Users only, rate limited, and keyed so a double
		// tap cannot become a double disbursement (spec §11 and §17).
		r.With(a.requireVerified, a.limitAuth, a.requireIdempotencyKey).
			Post("/run-now", a.handleRunNow)
	})
}

// handleRunNow triggers the manual Split Execution against the User's oldest
// Salary Payment with Remaining Salary (spec §8, stories 62-67).
func (a *api) handleRunNow(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	execution, err := a.splitexecutions.RunNow(r.Context(), authCtx.user.ID)
	if err != nil {
		writeSplitError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"execution": executionPayload(execution)})
}

func writeSplitError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	switch {
	case errors.Is(err, splitexecutions.ErrNoAvailableFunds):
		// The empty state covers both no remaining funds and every rule
		// already satisfied for the oldest payment, so the message says
		// neither specifically (story 66).
		WriteError(w, r, logger, NoAvailableFunds("There is nothing left to allocate right now."))
	default:
		WriteError(w, r, logger, Internal(err))
	}
}

func executionPayload(execution *splitexecutions.Execution) map[string]any {
	allocations := make([]map[string]any, 0, len(execution.Allocations))
	for _, alloc := range execution.Allocations {
		entry := map[string]any{
			"id":                     alloc.ID,
			"split_rule_id":          alloc.SplitRuleID,
			"rule_name":              alloc.RuleName,
			"destination_type":       alloc.DestinationType,
			"destination_id":         alloc.DestinationID,
			"method":                 alloc.Method,
			"requested_amount_minor": alloc.RequestedAmountMinor,
			"allocated_amount_minor": alloc.AllocatedAmountMinor,
			"status":                 alloc.Status,
			"skip_reason":            alloc.SkipReason,
		}
		if alloc.TransferID != "" {
			entry["transfer_id"] = alloc.TransferID
		}
		allocations = append(allocations, entry)
	}
	return map[string]any{
		"id":                execution.ID,
		"salary_payment_id": execution.SalaryPaymentID,
		"user_id":           execution.UserID,
		"trigger":           execution.Trigger,
		"base_amount_minor": execution.BaseAmountMinor,
		"currency":          execution.Currency,
		"status":            execution.Status,
		"failure_reason":    execution.FailureReason,
		"allocations":       allocations,
	}
}
