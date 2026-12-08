package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/idempotency"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// countingHandler is the stub money endpoint the middleware guards: it counts
// how many times the action actually ran.
type countingHandler struct {
	mu    sync.Mutex
	calls int
}

func (h *countingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"wallet_return": map[string]any{"id": "wr_1", "status": "pending"}})
}

// idempotencyHarness mounts the idempotency middleware around a stub money
// handler for an authenticated caller, mirroring how money routes mount it.
func idempotencyHarness(t *testing.T) (*countingHandler, func(key, body string) *httptest.ResponseRecorder) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_ada', 'Ada', 'L', 'ada@example.com', 'hash')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	api := &api{
		logger:      slog.New(slog.NewJSONHandler(&strings.Builder{}, nil)),
		idempotency: idempotency.NewStore(pool),
	}
	handler := &countingHandler{}
	guarded := api.requireIdempotencyKey(handler)

	do := func(key, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/wallets/wr_1/return", strings.NewReader(body))
		if key != "" {
			request.Header.Set("Idempotency-Key", key)
		}
		ctx := context.WithValue(request.Context(), authContextKey{}, authContext{
			user:    &auth.User{ID: "u_ada"},
			session: &auth.Session{UserID: "u_ada"},
		})
		recorder := httptest.NewRecorder()
		guarded.ServeHTTP(recorder, request.WithContext(ctx))
		return recorder
	}
	return handler, do
}

// TestMoneyEndpointRequiresIdempotencyKey proves a protected money endpoint
// refuses a request without an Idempotency-Key without executing the action.
func TestMoneyEndpointRequiresIdempotencyKey(t *testing.T) {
	handler, do := idempotencyHarness(t)

	recorder := do("", `{"amount_minor":500}`)
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), CodeValidation) {
		t.Errorf("body = %s, want code %q", recorder.Body.String(), CodeValidation)
	}
	if handler.calls != 0 {
		t.Errorf("handler calls = %d, want 0", handler.calls)
	}
}

// TestMoneyEndpointReplaysStoredResponse proves a retry with the same key and
// body replays the original status and body and is marked as replayed.
func TestMoneyEndpointReplaysStoredResponse(t *testing.T) {
	handler, do := idempotencyHarness(t)

	const body = `{"amount_minor":500,"wallet_id":"w_1"}`
	first := do("key-1", body)
	if first.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201; body = %s", first.Code, first.Body.String())
	}
	if first.Header().Get("Idempotent-Replayed") != "" {
		t.Errorf("first response must not be marked replayed")
	}

	retry := do("key-1", body)
	if retry.Code != http.StatusCreated {
		t.Fatalf("retry status = %d, want 201; body = %s", retry.Code, retry.Body.String())
	}
	if retry.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("Idempotent-Replayed = %q, want true", retry.Header().Get("Idempotent-Replayed"))
	}
	if retry.Body.String() != first.Body.String() {
		t.Errorf("retry body = %s, want %s", retry.Body.String(), first.Body.String())
	}
	if handler.calls != 1 {
		t.Errorf("handler calls = %d, want 1", handler.calls)
	}
}

// TestMoneyEndpointConflictsOnDifferentBody proves reusing a key with a new
// body is refused with idempotency_conflict and never executes again.
func TestMoneyEndpointConflictsOnDifferentBody(t *testing.T) {
	handler, do := idempotencyHarness(t)

	first := do("key-1", `{"amount_minor":500}`)
	if first.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201; body = %s", first.Code, first.Body.String())
	}

	conflict := do("key-1", `{"amount_minor":900}`)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d, want 409; body = %s", conflict.Code, conflict.Body.String())
	}
	if !strings.Contains(conflict.Body.String(), CodeIdempotencyConflict) {
		t.Errorf("body = %s, want code %q", conflict.Body.String(), CodeIdempotencyConflict)
	}
	if handler.calls != 1 {
		t.Errorf("handler calls = %d, want 1", handler.calls)
	}

	// The conflict changed nothing: the original request still replays.
	replay := do("key-1", `{"amount_minor":500}`)
	if replay.Code != http.StatusCreated || replay.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("replay after conflict = %d replayed=%q", replay.Code, replay.Header().Get("Idempotent-Replayed"))
	}
}

// TestMoneyEndpointConcurrentSingleExecution proves two concurrent requests
// sharing a key execute the action exactly once.
func TestMoneyEndpointConcurrentSingleExecution(t *testing.T) {
	handler, do := idempotencyHarness(t)

	const body = `{"amount_minor":500}`
	type outcome struct {
		status  int
		replays string
	}
	outcomes := make(chan outcome, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			recorder := do("key-1", body)
			outcomes <- outcome{status: recorder.Code, replays: recorder.Header().Get("Idempotent-Replayed")}
		}()
	}
	wg.Wait()
	close(outcomes)

	replayed := 0
	for o := range outcomes {
		if o.status != http.StatusCreated {
			t.Errorf("concurrent status = %d, want 201", o.status)
		}
		if o.replays == "true" {
			replayed++
		}
	}
	if replayed != 1 {
		t.Errorf("replayed responses = %d, want exactly 1", replayed)
	}
	if handler.calls != 1 {
		t.Errorf("handler calls = %d, want 1", handler.calls)
	}
}
