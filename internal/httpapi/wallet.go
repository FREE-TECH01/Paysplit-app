package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/wallets"
)

// destinationChecker reports whether a Destination is claimed by a non-deleted
// Split Rule. It stays nil until Split Rules land (issue 10); a nil checker
// means no rule can target a Wallet yet, so deletion is never blocked on it.
type destinationChecker interface {
	WalletInUse(ctx context.Context, userID, walletID string) (bool, error)
}

func (a *api) walletRoutes(router chi.Router) {
	router.Route("/wallets", func(r chi.Router) {
		// Wallets are configurable while unverified (story 20); only the money
		// movement is gated.
		r.Use(a.authenticate)
		r.Get("/", a.handleWalletList)
		r.Post("/", a.handleWalletCreate)
		r.Get("/{id}", a.handleWalletGet)
		r.Patch("/{id}", a.handleWalletUpdate)
		r.Delete("/{id}", a.handleWalletDelete)
		r.Get("/{id}/transactions", a.handleWalletTransactions)
		r.With(a.requireVerified, a.requireIdempotencyKey).Post("/{id}/return", a.handleWalletReturn)
	})
}

func walletPayload(wallet *wallets.Wallet, balance int64) map[string]any {
	return map[string]any{
		"id":            wallet.ID,
		"name":          wallet.Name,
		"category":      wallet.Category,
		"target":        wallet.Target,
		"description":   wallet.Description,
		"status":        string(wallet.Status),
		"balance_minor": balance,
	}
}

func (a *api) handleWalletCreate(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req wallets.Input
	if !decodeBody(w, r, &req) {
		return
	}
	wallet, err := a.wallets.Create(r.Context(), authCtx.user.ID, req)
	if err != nil {
		switch {
		case wallets.IsValidation(err):
			WriteError(w, r, a.logger, Validation("The wallet fields are invalid: name is required (1-100 characters)."))
		case errors.Is(err, wallets.ErrDuplicateName):
			WriteError(w, r, a.logger, Conflict("An active wallet already uses this name."))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"wallet": walletPayload(wallet, 0)})
}

func (a *api) handleWalletList(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	list, err := a.wallets.List(r.Context(), authCtx.user.ID)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	walletsOut := make([]map[string]any, 0, len(list))
	for _, wallet := range list {
		balance, err := a.wallets.Balance(r.Context(), wallet.ID)
		if err != nil {
			WriteError(w, r, a.logger, Internal(err))
			return
		}
		walletsOut = append(walletsOut, walletPayload(wallet, balance))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"wallets": walletsOut})
}

func (a *api) handleWalletGet(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	wallet, err := a.wallets.Get(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeWalletError(w, r, err)
		return
	}
	balance, err := a.wallets.Balance(r.Context(), wallet.ID)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"wallet": walletPayload(wallet, balance)})
}

func (a *api) handleWalletUpdate(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req wallets.Input
	if !decodeBody(w, r, &req) {
		return
	}
	wallet, err := a.wallets.Update(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"), req)
	if err != nil {
		writeWalletError(w, r, err)
		return
	}
	balance, err := a.wallets.Balance(r.Context(), wallet.ID)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"wallet": walletPayload(wallet, balance)})
}

func (a *api) handleWalletDelete(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	walletID := chi.URLParam(r, "id")

	// A non-deleted Split Rule targeting the Wallet blocks deletion with
	// destination_in_use. The checker arrives with Split Rules (issue 10).
	if a.destinations != nil {
		inUse, err := a.destinations.WalletInUse(r.Context(), authCtx.user.ID, walletID)
		if err != nil {
			WriteError(w, r, a.logger, Internal(err))
			return
		}
		if inUse {
			WriteError(w, r, a.logger, DestinationInUse("A Split Rule still targets this wallet."))
			return
		}
	}

	if err := a.wallets.Delete(r.Context(), authCtx.user.ID, walletID); err != nil {
		writeWalletError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) handleWalletTransactions(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	movements, err := a.wallets.Transactions(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeWalletError(w, r, err)
		return
	}
	transactions := make([]map[string]any, 0, len(movements))
	for _, movement := range movements {
		transactions = append(transactions, map[string]any{
			"id":           movement.EntryID,
			"reference":    movement.Reference,
			"description":  movement.Description,
			"direction":    string(movement.Direction),
			"amount_minor": movement.AmountMinor,
			"account":      movement.Account,
			"created_at":   movement.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"transactions": transactions})
}

type walletReturnRequest struct {
	AmountMinor int64 `json:"amount_minor"`
}

func (a *api) handleWalletReturn(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req walletReturnRequest
	if !decodeBody(w, r, &req) {
		return
	}
	walletID := chi.URLParam(r, "id")

	ret, err := a.wallets.Return(r.Context(), authCtx.user.ID, walletID,
		r.Header.Get(IdempotencyKeyHeader), req.AmountMinor)
	if err != nil {
		switch {
		case wallets.IsValidation(err):
			WriteError(w, r, a.logger, Validation("The return amount must be a positive number of kobo."))
		case errors.Is(err, wallets.ErrNotFound):
			WriteError(w, r, a.logger, NotFound("No such wallet."))
		case errors.Is(err, wallets.ErrInsufficientFunds):
			WriteError(w, r, a.logger, InsufficientFunds("The wallet balance does not cover this return."))
		case errors.Is(err, wallets.ErrDuplicateReturn):
			// The middleware already replays or conflicts on key reuse; this
			// is the database backstop and should not surface.
			WriteError(w, r, a.logger, Conflict("This idempotency key has already been used."))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"wallet_return": map[string]any{
		"id":           ret.ID,
		"wallet_id":    ret.WalletID,
		"amount_minor": ret.AmountMinor,
		"status":       ret.Status,
		"created_at":   ret.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}})
}

func writeWalletError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case wallets.IsValidation(err):
		WriteError(w, r, nil, Validation("The wallet fields are invalid."))
	case errors.Is(err, wallets.ErrDuplicateName):
		WriteError(w, r, nil, Conflict("An active wallet already uses this name."))
	case errors.Is(err, wallets.ErrNotFound):
		WriteError(w, r, nil, NotFound("No such wallet."))
	case errors.Is(err, wallets.ErrBalanceNonZero):
		WriteError(w, r, nil, Conflict("The wallet balance is greater than zero. Return the funds first."))
	default:
		WriteError(w, r, nil, Internal(err))
	}
}
