package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/beneficiaries"
	"github.com/FREE-TECH01/Paysplit-app/internal/cipher"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// TestBeneficiaryDeleteBlockedByDestination reports destination_in_use while
// a non-deleted Split Rule targets the Beneficiary, and deletes once it does
// not. The real checker arrives with Split Rules (issue 10); this test drives
// the guard through the store's injected checker.
func TestBeneficiaryDeleteBlockedByDestination(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	box, err := cipher.New(make([]byte, 32))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	store := beneficiaries.NewStore(pool, fake.NewPayment(), box)

	api := &api{
		logger:        slog.New(slog.NewJSONHandler(&strings.Builder{}, nil)),
		beneficiaries: store,
	}
	router := chi.NewRouter()
	router.Delete("/beneficiaries/{id}", api.handleBeneficiaryDelete)

	beneficiary, err := store.Create(t.Context(), "u_ada", beneficiaries.Input{
		Name: "Chukwudi", BankCode: "001", AccountNumber: "0123456789",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	del := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodDelete, "/beneficiaries/"+beneficiary.ID, nil)
		request = request.WithContext(context.WithValue(request.Context(), authContextKey{}, authContext{
			user:    &auth.User{ID: "u_ada"},
			session: &auth.Session{UserID: "u_ada"},
		}))
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}

	store.SetInUseChecker(func(ctx context.Context, beneficiaryID string) (bool, error) {
		return true, nil
	})
	blocked := del()
	if blocked.Code != http.StatusConflict {
		t.Fatalf("blocked delete status = %d, want 409; body = %s", blocked.Code, blocked.Body.String())
	}
	if !strings.Contains(blocked.Body.String(), CodeDestinationInUse) {
		t.Errorf("blocked delete body = %s, want code %q", blocked.Body.String(), CodeDestinationInUse)
	}

	store.SetInUseChecker(func(ctx context.Context, beneficiaryID string) (bool, error) {
		return false, nil
	})
	if allowed := del(); allowed.Code != http.StatusNoContent {
		t.Errorf("unblocked delete status = %d, want 204; body = %s", allowed.Code, allowed.Body.String())
	}
}
