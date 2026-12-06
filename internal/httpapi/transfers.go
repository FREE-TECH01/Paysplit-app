package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
)

// transferRoutes mounts the Transfer endpoints (spec §9 and §10). Reading a
// Transfer and retrying one after it failed for good are the two things a User
// does with it directly; everything else is driven by the provider.
func (a *api) transferRoutes(router chi.Router) {
	router.Route("/transfers", func(r chi.Router) {
		r.Use(a.authenticate)
		r.Get("/{id}", a.handleTransferGet)
		// A manual retry asks the provider to move money, so a duplicate
		// submission must never become a second attempt (spec §11).
		r.With(a.requireIdempotencyKey).Post("/{id}/retry", a.handleTransferRetry)
	})
}

func (a *api) handleTransferGet(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	transfer, err := a.transfers.GetForUser(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeTransferError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"transfer": transferPayload(transfer)})
}

// handleTransferRetry runs one more attempt for a Transfer that failed for
// good. The User has acted on the reason; PaySplit re-commits the money and
// asks the provider again under the same reference, so this can never become a
// second payment to the beneficiary.
func (a *api) handleTransferRetry(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	transfer, err := a.transfers.ManualRetry(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeTransferError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, map[string]any{"transfer": transferPayload(transfer)})
}

func writeTransferError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	switch {
	case errors.Is(err, transfers.ErrNotFound):
		WriteError(w, r, logger, NotFound("The transfer was not found."))
	case errors.Is(err, transfers.ErrNotRetryable):
		WriteError(w, r, logger, Conflict(
			"This transfer cannot be retried."))
	default:
		WriteError(w, r, logger, Internal(err))
	}
}

// transferPayload is what a Transfer looks like to its owner: the status, the
// normalized failure reason and the message the User acts on, and when the
// money moved.
func transferPayload(transfer *transfers.Transfer) map[string]any {
	payload := map[string]any{
		"id":                 transfer.ID,
		"allocation_id":      transfer.AllocationID,
		"beneficiary_id":     transfer.BeneficiaryID,
		"salary_payment_id":  transfer.SalaryPaymentID,
		"amount_minor":       transfer.AmountMinor,
		"currency":           transfer.Currency,
		"status":             transfer.Status,
		"failure_reason":     transfer.FailureReason,
		"failure_message":    transfer.FailureMessage,
		"attempts":           transfer.Attempts,
		"provider_reference": transfer.ProviderReference,
		"created_at":         transfer.CreatedAt,
		"updated_at":         transfer.UpdatedAt,
	}
	if transfer.NextAttemptAt != nil {
		payload["next_attempt_at"] = *transfer.NextAttemptAt
	}
	if transfer.InitiatedAt != nil {
		payload["initiated_at"] = *transfer.InitiatedAt
	}
	if transfer.SettledAt != nil {
		payload["settled_at"] = *transfer.SettledAt
	}
	return payload
}
