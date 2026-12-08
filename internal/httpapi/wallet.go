package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/wallets"
)

// destinationChecker reports whether a Destination is claimed by a non-deleted
// Split Rule. The splitrules store implements it (issue 10); a nil checker
// means no rule can target a Wallet yet, so deletion is never blocked on it.
type destinationChecker interface {
	WalletInUse(ctx context.Context, userID, walletID string) (bool, error)
	BeneficiaryInUse(ctx context.Context, userID, beneficiaryID string) (bool, error)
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

// parsePostingCursor decodes the opaque cursor a page ends with.
func parsePostingCursor(raw string) (*wallets.PostingCursor, error) {
	if raw == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	var payload struct {
		CreatedAt time.Time `json:"created_at"`
		ID        string    `json:"id"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return nil, err
	}
	if payload.ID == "" || payload.CreatedAt.IsZero() {
		return nil, errors.New("wallets: incomplete cursor")
	}
	return &wallets.PostingCursor{CreatedAt: payload.CreatedAt, ID: payload.ID}, nil
}

// encodePostingCursor encodes the cursor a page ends with. The moment it
// carries is normalised to UTC like every other timestamp on the wire, so a
// cursor a client keeps does not encode the zone the API happened to run in.
func encodePostingCursor(posting wallets.Posting) (string, error) {
	encoded, err := json.Marshal(struct {
		CreatedAt time.Time `json:"created_at"`
		ID        string    `json:"id"`
	}{posting.CreatedAt.UTC(), posting.ID})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(encoded), nil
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
		"currency":      wallets.Currency,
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
		writeWalletError(w, r, a.logger, err)
		return
	}
	balance, err := a.wallets.Balance(r.Context(), wallet.ID)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"wallet": walletPayload(wallet, balance)})
}

// walletPatchRequest updates only the fields the client sent (story 38:
// "rename it or change its target"); unset fields keep their values.
type walletPatchRequest struct {
	Name        *string `json:"name"`
	Category    *string `json:"category"`
	Target      *string `json:"target"`
	Description *string `json:"description"`
}

func (a *api) handleWalletUpdate(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req walletPatchRequest
	if !decodeBody(w, r, &req) {
		return
	}
	walletID := chi.URLParam(r, "id")
	current, err := a.wallets.Get(r.Context(), authCtx.user.ID, walletID)
	if err != nil {
		writeWalletError(w, r, a.logger, err)
		return
	}
	input := wallets.Input{
		Name:        current.Name,
		Category:    current.Category,
		Target:      current.Target,
		Description: current.Description,
	}
	if req.Name != nil {
		input.Name = *req.Name
	}
	if req.Category != nil {
		input.Category = *req.Category
	}
	if req.Target != nil {
		input.Target = *req.Target
	}
	if req.Description != nil {
		input.Description = *req.Description
	}
	wallet, err := a.wallets.Update(r.Context(), authCtx.user.ID, walletID, input)
	if err != nil {
		writeWalletError(w, r, a.logger, err)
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
		writeWalletError(w, r, a.logger, err)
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
	after, err := parsePostingCursor(r.URL.Query().Get("cursor"))
	if err != nil {
		WriteError(w, r, a.logger, Validation("The cursor is invalid."))
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil || parsed < 1 {
			WriteError(w, r, a.logger, Validation("The limit must be a positive number."))
			return
		}
		limit = parsed
	}
	movements, err := a.wallets.Postings(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"), after, limit)
	if err != nil {
		writeWalletError(w, r, a.logger, err)
		return
	}
	postings := make([]map[string]any, 0, len(movements))
	for _, movement := range movements {
		postings = append(postings, map[string]any{
			"id":               movement.ID,
			"journal_entry_id": movement.EntryID,
			"reference":        movement.Reference,
			"description":      movement.Description,
			"direction":        string(movement.Direction),
			"amount_minor":     movement.AmountMinor,
			"account":          movement.Account,
			"currency":         wallets.Currency,
			"created_at":       formatTimestamp(movement.CreatedAt),
		})
	}
	body := map[string]any{"postings": postings}
	if len(movements) == limit {
		if cursor, encErr := encodePostingCursor(movements[len(movements)-1]); encErr == nil {
			body["next_cursor"] = cursor
		}
	}
	WriteJSON(w, http.StatusOK, body)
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
			WriteError(w, r, a.logger, IdempotencyConflict("This idempotency key has already been used."))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"wallet_return": map[string]any{
		"id":           ret.ID,
		"wallet_id":    ret.WalletID,
		"amount_minor": ret.AmountMinor,
		"currency":     wallets.Currency,
		"status":       ret.Status,
		"created_at":   formatTimestamp(ret.CreatedAt),
	}})
}

func writeWalletError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	switch {
	case wallets.IsValidation(err):
		WriteError(w, r, logger, Validation("The wallet fields are invalid."))
	case errors.Is(err, wallets.ErrDuplicateName):
		WriteError(w, r, logger, Conflict("An active wallet already uses this name."))
	case errors.Is(err, wallets.ErrNotFound):
		WriteError(w, r, logger, NotFound("No such wallet."))
	case errors.Is(err, wallets.ErrBalanceNonZero):
		WriteError(w, r, logger, Conflict("The wallet balance is greater than zero. Return the funds first."))
	default:
		WriteError(w, r, logger, Internal(err))
	}
}
