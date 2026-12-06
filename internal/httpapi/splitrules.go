package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/splitrules"
)

func (a *api) splitRuleRoutes(router chi.Router) {
	router.Route("/split-rules", func(r chi.Router) {
		// Draft rules are configurable while unverified (story 20); only the
		// lifecycle steps that affect disbursement are gated.
		r.Use(a.authenticate)
		r.Get("/", a.handleSplitRuleList)
		r.Post("/", a.handleSplitRuleCreate)
		r.Get("/{id}", a.handleSplitRuleGet)
		r.Patch("/{id}", a.handleSplitRuleUpdate)
		r.Delete("/{id}", a.handleSplitRuleDelete)
		r.With(a.requireVerified).Post("/{id}/activate", a.handleSplitRuleActivate)
		r.Post("/{id}/pause", a.handleSplitRulePause)
		r.With(a.requireVerified).Post("/{id}/resume", a.handleSplitRuleResume)
	})
}

type splitRuleRequest struct {
	Name          string `json:"name"`
	WalletID      string `json:"wallet_id"`
	BeneficiaryID string `json:"beneficiary_id"`
	FixedMinor    int64  `json:"fixed_minor"`
	BasisPoints   int    `json:"basis_points"`
	Priority      int    `json:"priority"`
}

// splitRulePatchRequest updates only the fields the client sent; unset fields
// keep their stored values.
type splitRulePatchRequest struct {
	Name        *string `json:"name"`
	FixedMinor  *int64  `json:"fixed_minor"`
	BasisPoints *int    `json:"basis_points"`
	Priority    *int    `json:"priority"`
}

func (a *api) handleSplitRuleCreate(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req splitRuleRequest
	if !decodeBody(w, r, &req) {
		return
	}
	rule, err := a.splitrules.Create(r.Context(), authCtx.user.ID, toSplitRuleInput(req))
	if err != nil {
		writeSplitRuleError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"split_rule": splitRulePayload(rule)})
}

func (a *api) handleSplitRuleList(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	rules, err := a.splitrules.List(r.Context(), authCtx.user.ID)
	if err != nil {
		writeSplitRuleError(w, r, a.logger, err)
		return
	}
	payloads := make([]map[string]any, 0, len(rules))
	for _, rule := range rules {
		payloads = append(payloads, splitRulePayload(rule))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"split_rules": payloads})
}

func (a *api) handleSplitRuleGet(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	rule, err := a.splitrules.Get(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeSplitRuleError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"split_rule": splitRulePayload(rule)})
}

func (a *api) handleSplitRuleUpdate(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req splitRulePatchRequest
	if !decodeBody(w, r, &req) {
		return
	}
	ruleID := chi.URLParam(r, "id")
	current, err := a.splitrules.Get(r.Context(), authCtx.user.ID, ruleID)
	if err != nil {
		writeSplitRuleError(w, r, a.logger, err)
		return
	}
	input := splitrules.Input{
		Name:          current.Name,
		WalletID:      destinationID(current, "wallet"),
		BeneficiaryID: destinationID(current, "beneficiary"),
		FixedMinor:    current.FixedMinor,
		BasisPoints:   current.BasisPoints,
		Priority:      current.Priority,
	}
	if req.Name != nil {
		input.Name = *req.Name
	}
	if req.Priority != nil {
		input.Priority = *req.Priority
	}
	switch {
	case req.FixedMinor != nil && req.BasisPoints != nil:
		WriteError(w, r, a.logger, Validation("A split rule uses exactly one method: fixed or percentage."))
		return
	case req.FixedMinor != nil:
		input.FixedMinor = *req.FixedMinor
		input.BasisPoints = 0
	case req.BasisPoints != nil:
		input.FixedMinor = 0
		input.BasisPoints = *req.BasisPoints
	}
	rule, err := a.splitrules.Update(r.Context(), authCtx.user.ID, ruleID, input)
	if err != nil {
		writeSplitRuleError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"split_rule": splitRulePayload(rule)})
}

func (a *api) handleSplitRuleDelete(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	if err := a.splitrules.Delete(r.Context(), authCtx.user.ID, chi.URLParam(r, "id")); err != nil {
		writeSplitRuleError(w, r, a.logger, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) handleSplitRuleActivate(w http.ResponseWriter, r *http.Request) {
	a.activateSplitRule(w, r)
}

func (a *api) handleSplitRulePause(w http.ResponseWriter, r *http.Request) {
	a.pauseSplitRule(w, r)
}

func (a *api) handleSplitRuleResume(w http.ResponseWriter, r *http.Request) {
	a.activateSplitRule(w, r)
}

func (a *api) activateSplitRule(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	rule, err := a.splitrules.Activate(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeSplitRuleError(w, r, a.logger, err)
		return
	}
	body := map[string]any{"split_rule": splitRulePayload(rule)}
	if rule.Warning != "" {
		body["warning"] = rule.Warning
	}
	WriteJSON(w, http.StatusOK, body)
}

func (a *api) pauseSplitRule(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	rule, err := a.splitrules.Pause(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeSplitRuleError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"split_rule": splitRulePayload(rule)})
}

func destinationID(rule *splitrules.Rule, destinationType splitrules.DestinationType) string {
	if rule.DestinationType == destinationType {
		return rule.DestinationID
	}
	return ""
}

func toSplitRuleInput(req splitRuleRequest) splitrules.Input {
	return splitrules.Input{
		Name:          req.Name,
		WalletID:      req.WalletID,
		BeneficiaryID: req.BeneficiaryID,
		FixedMinor:    req.FixedMinor,
		BasisPoints:   req.BasisPoints,
		Priority:      req.Priority,
	}
}

// splitRulePayload is the wire view of a Split Rule.
func splitRulePayload(rule *splitrules.Rule) map[string]any {
	payload := map[string]any{
		"id":               rule.ID,
		"name":             rule.Name,
		"destination_type": string(rule.DestinationType),
		"destination_id":   rule.DestinationID,
		"method":           string(rule.Method),
		"priority":         rule.Priority,
		"status":           string(rule.Status),
	}
	if rule.Method == splitrules.MethodFixed {
		payload["fixed_minor"] = rule.FixedMinor
	} else {
		payload["basis_points"] = rule.BasisPoints
	}
	return payload
}

func writeSplitRuleError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	switch {
	case errors.Is(err, splitrules.ErrValidation):
		WriteError(w, r, logger, Validation("Check the split rule and try again."))
	case errors.Is(err, splitrules.ErrNotFound):
		WriteError(w, r, logger, NotFound("The split rule was not found."))
	case errors.Is(err, splitrules.ErrDestinationTaken):
		WriteError(w, r, logger, RuleExists("A split rule already targets this destination."))
	case errors.Is(err, splitrules.ErrDestinationUnavailable):
		WriteError(w, r, logger, Validation("The destination does not exist or is not available."))
	case errors.Is(err, splitrules.ErrOverAllocated):
		WriteError(w, r, logger, OverAllocated("Active percentage splits would exceed 100% of the salary payment."))
	case errors.Is(err, splitrules.ErrInvalidTransition):
		WriteError(w, r, logger, Conflict("That transition is not allowed for the split rule's current status."))
	default:
		WriteError(w, r, logger, Internal(err))
	}
}
