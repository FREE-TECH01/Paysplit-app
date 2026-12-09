// Package httpapi implements the HTTP surface: routing, middleware, the
// standard error envelope, and operations endpoints.
package httpapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/kyc"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// KYCRequired is the stable code for the eligibility gate: the caller's
// Verification Status is not verified, so a restricted action is refused.
const KYCRequired = "kyc_required"

// kycRequired rejects with 403 kyc_required when the caller is not verified.
func KYCRequiredError() *APIError {
	return newAPIError(http.StatusForbidden, KYCRequired,
		"Identity verification is required for this action.", nil)
}

func (a *api) kycRoutes(router chi.Router) {
	router.Route("/kyc", func(r chi.Router) {
		r.Use(a.authenticate)
		r.Use(a.limitAuth)
		r.Post("/start", a.handleKYCStart)
		r.Post("/verify", a.handleKYCStart)
		r.Post("/retry", a.handleKYCStart)
		r.Get("/status", a.handleKYCStatus)
	})
	// A callback that cannot be verified against a configured secret must never
	// be mounted: an unsigned event could otherwise drive a Verification Status.
	if a.verification != nil && a.webhookSecretSet {
		router.Post("/webhooks/dojah", a.handleDojahWebhook)
	}
}

type kycStartRequest struct {
	IdentifierType string `json:"identifier_type"`
	Identifier     string `json:"identifier"`
	SelfieBase64   string `json:"selfie_base64"`
}

func kycStatePayload(state *kyc.State) map[string]any {
	return map[string]any{
		"status":         state.Status,
		"failure_reason": state.FailureReason,
		"attempts":       state.Attempts,
	}
}

func (a *api) handleKYCStart(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req kycStartRequest
	if !decodeBody(w, r, &req) {
		return
	}
	state, err := a.kyc.Start(r.Context(), a.verification, authCtx.user.ID, kyc.StartInput{
		IdentifierType: req.IdentifierType,
		Identifier:     req.Identifier,
		SelfieBase64:   req.SelfieBase64,
	})
	if err != nil {
		switch {
		case kyc.IsValidation(err):
			WriteError(w, r, a.logger, Validation("The identity details are invalid."))
		case kyc.IsTerminal(err):
			WriteError(w, r, a.logger, Conflict("This verification has reached a final decision."))
		case kyc.IsPending(err):
			WriteError(w, r, a.logger, Conflict("This verification is awaiting a decision."))
		case errors.Is(err, provider.ErrProviderUnavailable):
			WriteError(w, r, a.logger, ProviderUnavailable("verification"))
		default:
			a.logger.Error("kyc start unexpected error",
				"request_id", RequestIDFromContext(r.Context()),
				"error_type", fmt.Sprintf("%T", err),
				"error", err,
			)
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"kyc": kycStatePayload(state)})

	// Approval unlocks the Salary Account, so provision it as soon as the user is
	// eligible rather than waiting for a request that needs it.
	a.ensureSalaryAccount(r.Context(), authCtx.user)
}

func (a *api) handleKYCStatus(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	state, err := a.kyc.GetState(r.Context(), authCtx.user.ID)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"kyc": kycStatePayload(state)})
}

func (a *api) handleDojahWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		WriteError(w, r, a.logger, Validation("The webhook body is invalid."))
		return
	}
	event, err := a.verification.ParseWebhook(r.Context(), r.Header, body)
	if err != nil {
		if errors.Is(err, provider.ErrInvalidWebhookSignature) {
			// A refused callback is a 401 with no body detail, and this is the
			// only place an operator sees why. The verification provider owns
			// the scheme and says which header it expected, so the reason is
			// logged rather than dropped: Dojah publishes no signature of its
			// own, and an unconfigured webhook otherwise looks like a broken
			// endpoint rather than one nobody told to sign.
			a.logger.Warn("verification webhook rejected",
				"request_id", RequestIDFromContext(r.Context()),
				"error_type", fmt.Sprintf("%T", err),
				"reason", err.Error(),
			)
			WriteError(w, r, a.logger, Unauthorized("The webhook signature is invalid."))
			return
		}
		WriteError(w, r, a.logger, Validation("The webhook body is invalid."))
		return
	}
	state, err := a.kyc.ApplyWebhook(r.Context(), event.ProviderReference, event.Status, event.Reason)
	if err != nil {
		if errors.Is(err, kyc.ErrUnknownReference) {
			WriteError(w, r, a.logger, NotFound("The provider reference is unknown."))
			return
		}
		if kyc.IsStale(err) || kyc.IsTerminal(err) {
			WriteError(w, r, a.logger, Conflict("This verification has already been decided."))
			return
		}
		if kyc.IsValidation(err) {
			WriteError(w, r, a.logger, Validation("The webhook event is invalid."))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"kyc": kycStatePayload(state)})
}

// requireVerified refuses restricted actions for unverified callers with
// 403 kyc_required. Unverified users may still configure Wallets,
// Beneficiaries, and draft Split Rules; those routes simply do not call this.
func (a *api) requireVerified(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authCtx, ok := authFromContext(r.Context())
		if !ok {
			WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
			return
		}
		verified, err := a.kyc.IsVerified(r.Context(), authCtx.user.ID)
		if err != nil {
			WriteError(w, r, a.logger, Internal(err))
			return
		}
		if !verified {
			WriteError(w, r, a.logger, KYCRequiredError())
			return
		}
		next.ServeHTTP(w, r)
	})
}
