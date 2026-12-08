package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
	"github.com/FREE-TECH01/Paysplit-app/internal/wallets"
)

// stubDestinations is the Split Rule checker's future shape; issue 10 replaces
// it with the real store.
type stubDestinations struct {
	inUse bool
	err   error
}

func (s stubDestinations) WalletInUse(ctx context.Context, userID, walletID string) (bool, error) {
	return s.inUse, s.err
}

func (s stubDestinations) BeneficiaryInUse(ctx context.Context, userID, beneficiaryID string) (bool, error) {
	return s.inUse, s.err
}

// TestWalletDeleteBlockedByDestination reports destination_in_use while a
// non-deleted Split Rule targets the Wallet, and deletes once it does not.
func TestWalletDeleteBlockedByDestination(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	api := &api{
		logger:       slog.New(slog.NewJSONHandler(&strings.Builder{}, nil)),
		wallets:      wallets.NewStore(pool, ledger.NewStore(pool)),
		destinations: stubDestinations{inUse: true},
	}
	// Mount the guarded handler directly: authenticate is exercised by the
	// public wallet tests; this test isolates the destination guard.
	router := chi.NewRouter()
	router.Delete("/api/v1/wallets/{id}", api.handleWalletDelete)

	wallet, err := api.wallets.Create(t.Context(), "u_ada", wallets.Input{Name: "Rent"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	del := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodDelete, "/api/v1/wallets/"+wallet.ID, nil)
		request = request.WithContext(context.WithValue(request.Context(), authContextKey{}, authContext{
			user:    &auth.User{ID: "u_ada"},
			session: &auth.Session{UserID: "u_ada"},
		}))
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}

	blocked := del()
	if blocked.Code != http.StatusConflict {
		t.Fatalf("blocked delete status = %d, want 409; body = %s", blocked.Code, blocked.Body.String())
	}
	if !strings.Contains(blocked.Body.String(), CodeDestinationInUse) {
		t.Errorf("blocked delete body = %s, want code %q", blocked.Body.String(), CodeDestinationInUse)
	}

	// With no rule targeting the Wallet, deletion succeeds.
	api.destinations = stubDestinations{}
	if allowed := del(); allowed.Code != http.StatusNoContent {
		t.Errorf("unblocked delete status = %d, want 204; body = %s", allowed.Code, allowed.Body.String())
	}

	// A failing checker fails the request, never the guard.
	api.destinations = stubDestinations{err: errors.New("boom")}
	if failed := del(); failed.Code != http.StatusInternalServerError {
		t.Errorf("checker failure status = %d, want 500", failed.Code)
	}
}
