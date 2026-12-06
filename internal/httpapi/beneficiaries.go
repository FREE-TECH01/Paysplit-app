package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/beneficiaries"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

func (a *api) beneficiaryRoutes(router chi.Router) {
	router.Route("/beneficiaries", func(r chi.Router) {
		// Beneficiaries are configurable while unverified (story 20); the
		// provider resolution and masked display apply on every path.
		r.Use(a.authenticate)
		r.Get("/", a.handleBeneficiaryList)
		r.Post("/", a.handleBeneficiaryCreate)
		r.Post("/lookup", a.handleBeneficiaryLookup)
		r.Get("/{id}", a.handleBeneficiaryGet)
		r.Patch("/{id}", a.handleBeneficiaryUpdate)
		r.Delete("/{id}", a.handleBeneficiaryDelete)
	})
}

type beneficiaryRequest struct {
	Name          string `json:"name"`
	Category      string `json:"category"`
	BankCode      string `json:"bank_code"`
	AccountNumber string `json:"account_number"`
	Narration     string `json:"narration"`
}

// beneficiaryPatchRequest updates only the fields the client sent (story 44:
// maintain the recipient list); unset fields keep their stored values.
type beneficiaryPatchRequest struct {
	Name          *string `json:"name"`
	Category      *string `json:"category"`
	BankCode      *string `json:"bank_code"`
	AccountNumber *string `json:"account_number"`
	Narration     *string `json:"narration"`
}

type beneficiaryLookupRequest struct {
	AccountNumber string `json:"account_number"`
	BankCode      string `json:"bank_code"`
}

func (a *api) handleBeneficiaryCreate(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req beneficiaryRequest
	if !decodeBody(w, r, &req) {
		return
	}
	beneficiary, err := a.beneficiaries.Create(r.Context(), authCtx.user.ID, toBeneficiaryInput(req))
	if err != nil {
		writeBeneficiaryError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"beneficiary": beneficiaryPayload(beneficiary)})
}

func (a *api) handleBeneficiaryList(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	list, err := a.beneficiaries.List(r.Context(), authCtx.user.ID)
	if err != nil {
		writeBeneficiaryError(w, r, a.logger, err)
		return
	}
	payloads := make([]map[string]any, 0, len(list))
	for _, beneficiary := range list {
		payloads = append(payloads, beneficiaryPayload(beneficiary))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"beneficiaries": payloads})
}

func (a *api) handleBeneficiaryGet(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	beneficiary, err := a.beneficiaries.Get(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeBeneficiaryError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"beneficiary": beneficiaryPayload(beneficiary)})
}

func (a *api) handleBeneficiaryUpdate(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req beneficiaryPatchRequest
	if !decodeBody(w, r, &req) {
		return
	}
	beneficiaryID := chi.URLParam(r, "id")
	current, err := a.beneficiaries.Get(r.Context(), authCtx.user.ID, beneficiaryID)
	if err != nil {
		writeBeneficiaryError(w, r, a.logger, err)
		return
	}
	// An omitted account_number keeps the stored one: Update unseals it for
	// the required re-resolution (spec §7).
	input := beneficiaries.Input{
		Name:      current.Name,
		Category:  current.Category,
		BankCode:  current.BankCode,
		Narration: current.Narration,
	}
	if req.Name != nil {
		input.Name = *req.Name
	}
	if req.Category != nil {
		input.Category = *req.Category
	}
	if req.BankCode != nil {
		input.BankCode = *req.BankCode
	}
	if req.AccountNumber != nil {
		input.AccountNumber = *req.AccountNumber
	}
	if req.Narration != nil {
		input.Narration = *req.Narration
	}
	beneficiary, err := a.beneficiaries.Update(r.Context(), authCtx.user.ID, beneficiaryID, input)
	if err != nil {
		writeBeneficiaryError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"beneficiary": beneficiaryPayload(beneficiary)})
}

func (a *api) handleBeneficiaryDelete(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	beneficiaryID := chi.URLParam(r, "id")

	// A non-deleted Split Rule targeting the Beneficiary blocks deletion with
	// destination_in_use. The checker arrives with Split Rules (issue 10).
	if a.destinations != nil {
		inUse, err := a.destinations.BeneficiaryInUse(r.Context(), authCtx.user.ID, beneficiaryID)
		if err != nil {
			WriteError(w, r, a.logger, Internal(err))
			return
		}
		if inUse {
			WriteError(w, r, a.logger, DestinationInUse("A Split Rule still targets this beneficiary."))
			return
		}
	}

	if err := a.beneficiaries.Delete(r.Context(), authCtx.user.ID, beneficiaryID); err != nil {
		writeBeneficiaryError(w, r, a.logger, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleBeneficiaryLookup resolves an account through the provider without
// storing anything (spec §16: POST /beneficiaries/lookup).
func (a *api) handleBeneficiaryLookup(w http.ResponseWriter, r *http.Request) {
	if _, ok := authFromContext(r.Context()); !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req beneficiaryLookupRequest
	if !decodeBody(w, r, &req) {
		return
	}
	accountName, err := a.beneficiaries.Lookup(r.Context(), req.AccountNumber, req.BankCode)
	if err != nil {
		writeBeneficiaryError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"account_name": accountName})
}

func toBeneficiaryInput(req beneficiaryRequest) beneficiaries.Input {
	return beneficiaries.Input{
		Name:          req.Name,
		Category:      req.Category,
		BankCode:      req.BankCode,
		AccountNumber: req.AccountNumber,
		Narration:     req.Narration,
	}
}

// beneficiaryPayload is the only view of a Beneficiary that crosses the wire:
// the account number never appears, only its masked form.
func beneficiaryPayload(beneficiary *beneficiaries.Beneficiary) map[string]any {
	return map[string]any{
		"id":                    beneficiary.ID,
		"name":                  beneficiary.Name,
		"category":              beneficiary.Category,
		"bank_code":             beneficiary.BankCode,
		"bank_name":             beneficiary.BankName,
		"account_number_masked": beneficiary.AccountNumberMasked,
		"account_name":          beneficiary.AccountName,
		"narration":             beneficiary.Narration,
		"status":                string(beneficiary.Status),
	}
}

func writeBeneficiaryError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	switch {
	case errors.Is(err, beneficiaries.ErrValidation):
		WriteError(w, r, logger, Validation("Check the beneficiary details and try again."))
	case errors.Is(err, beneficiaries.ErrNotFound):
		WriteError(w, r, logger, NotFound("The beneficiary was not found."))
	case errors.Is(err, beneficiaries.ErrUnknownBankCode):
		WriteError(w, r, logger, Validation("The bank code is not recognised."))
	case errors.Is(err, beneficiaries.ErrUnresolvedAccount):
		WriteError(w, r, logger, Validation("The account number could not be resolved. Check it and try again."))
	case errors.Is(err, provider.ErrProviderUnavailable):
		WriteError(w, r, logger, ProviderUnavailable("Paystack"))
	default:
		WriteError(w, r, logger, Internal(err))
	}
}
