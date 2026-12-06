package idempotency

import (
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// seedUser inserts the minimal User a key must belong to, so the foreign key
// is exercised without going through registration.
func seedUser(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash) VALUES ($1, 'Ada', 'L', $1||'@example.com', 'hash')`,
		id); err != nil {
		t.Fatalf("seed user: %v", err)
	}
}

func TestSameKeySameBodyReplaysStoredResponse(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()
	seedUser(t, pool, "u_ada")
	store := NewStore(pool)

	first, err := store.Claim(ctx, "u_ada", "POST /wallets/{id}/return", "key-1", []byte(`{"amount_minor":500}`))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if first.State != StateExecute {
		t.Fatalf("first claim state = %v, want %v", first.State, StateExecute)
	}

	body := []byte(`{"wallet_return":{"id":"wr_1","amount_minor":500}}`)
	if err := store.Complete(ctx, first.ID, 200, body); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	second, err := store.Claim(ctx, "u_ada", "POST /wallets/{id}/return", "key-1", []byte(`{"amount_minor":500}`))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if second.State != StateReplay {
		t.Fatalf("second claim state = %v, want %v", second.State, StateReplay)
	}
	if second.Response.Status != 200 {
		t.Errorf("replayed status = %d, want 200", second.Response.Status)
	}
	if string(second.Response.Body) != string(body) {
		t.Errorf("replayed body = %s, want %s", second.Response.Body, body)
	}
}

// TestSameKeyDifferentBodyConflicts proves a reused key with a new request
// body is refused without executing or overwriting anything (spec §11).
func TestSameKeyDifferentBodyConflicts(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()
	seedUser(t, pool, "u_ada")
	store := NewStore(pool)

	first, err := store.Claim(ctx, "u_ada", "POST /wallets/{id}/return", "key-1", []byte(`{"amount_minor":500}`))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	response := []byte(`{"wallet_return":{"id":"wr_1","amount_minor":500}}`)
	if err := store.Complete(ctx, first.ID, 200, response); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	conflict, err := store.Claim(ctx, "u_ada", "POST /wallets/{id}/return", "key-1", []byte(`{"amount_minor":900}`))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if conflict.State != StateConflict {
		t.Fatalf("state = %v, want %v", conflict.State, StateConflict)
	}

	// The conflict changed nothing: the original response still replays and
	// the stored request hash is untouched.
	replay, err := store.Claim(ctx, "u_ada", "POST /wallets/{id}/return", "key-1", []byte(`{"amount_minor":500}`))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if replay.State != StateReplay {
		t.Fatalf("state after conflict = %v, want %v", replay.State, StateReplay)
	}
	if string(replay.Response.Body) != string(response) {
		t.Errorf("body after conflict = %s, want %s", replay.Response.Body, response)
	}
}

// TestExpiredKeyMayBeReclaimed proves a key past its 24-hour life stops
// replaying and may be claimed again, and that the daily cleanup removes it.
func TestExpiredKeyMayBeReclaimed(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()
	seedUser(t, pool, "u_ada")
	store := NewStore(pool)

	const route = "POST /wallets/{id}/return"
	const key = "key-1"
	const body = `{"amount_minor":500}`

	first, err := store.Claim(ctx, "u_ada", route, key, []byte(body))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if err := store.Complete(ctx, first.ID, 200, []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	// Age the key beyond its 24-hour life.
	if _, err := pool.Exec(ctx,
		`UPDATE idempotency_keys SET expires_at = $2 WHERE id = $1`,
		first.ID, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("age key: %v", err)
	}

	again, err := store.Claim(ctx, "u_ada", route, key, []byte(body))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if again.State != StateExecute {
		t.Fatalf("expired claim state = %v, want %v", again.State, StateExecute)
	}

	// The daily cleanup job removes expired keys.
	if _, err := pool.Exec(ctx,
		`UPDATE idempotency_keys SET expires_at = $2 WHERE id = $1`,
		again.ID, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("age key: %v", err)
	}
	removed, err := store.Cleanup(ctx)
	if err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	if removed != 1 {
		t.Errorf("Cleanup() removed %d keys, want 1", removed)
	}
	var remaining int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM idempotency_keys`).Scan(&remaining); err != nil {
		t.Fatalf("count keys: %v", err)
	}
	if remaining != 0 {
		t.Errorf("remaining keys = %d, want 0", remaining)
	}
}

// TestConcurrentClaimsExecuteOnce proves two requests racing for the same key
// never both execute: the loser waits and replays the winner's response.
func TestConcurrentClaimsExecuteOnce(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()
	seedUser(t, pool, "u_ada")
	store := NewStore(pool)

	const route = "POST /wallets/{id}/return"
	const key = "key-1"
	const body = `{"amount_minor":500}`
	response := []byte(`{"wallet_return":{"id":"wr_1"}}`)

	type result struct {
		claim *Claim
		err   error
	}
	claims := make(chan result, 2)
	claimOnce := func() {
		claim, err := store.Claim(ctx, "u_ada", route, key, []byte(body))
		if err == nil && claim.State == StateExecute {
			// Simulate the action the winner runs before completing it.
			time.Sleep(50 * time.Millisecond)
			err = store.Complete(ctx, claim.ID, 200, response)
		}
		claims <- result{claim: claim, err: err}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); claimOnce() }()
	go func() { defer wg.Done(); claimOnce() }()
	wg.Wait()
	close(claims)

	var collected []result
	for r := range claims {
		if r.err != nil {
			t.Fatalf("Claim() error = %v", r.err)
		}
		collected = append(collected, r)
	}

	executed := 0
	for _, r := range collected {
		if r.claim.State == StateExecute {
			executed++
		}
	}
	if executed != 1 {
		t.Fatalf("executed claims = %d, want exactly 1", executed)
	}
	for _, r := range collected {
		if r.claim.State == StateReplay {
			if r.claim.Response.Status != 200 || string(r.claim.Response.Body) != string(response) {
				t.Errorf("replayed = %d %s, want 200 %s", r.claim.Response.Status, r.claim.Response.Body, response)
			}
		}
	}
}

// TestKeysAreScopedByUserAndRoute proves one User's key cannot reach another
// User's or the same User's stored response on a different route.
func TestKeysAreScopedByUserAndRoute(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()
	seedUser(t, pool, "u_ada")
	seedUser(t, pool, "u_george")
	store := NewStore(pool)

	const key = "shared-key"
	first, err := store.Claim(ctx, "u_ada", "POST /wallets/{id}/return", key, []byte(`{"amount_minor":500}`))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if err := store.Complete(ctx, first.ID, 200, []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	otherUser, err := store.Claim(ctx, "u_george", "POST /wallets/{id}/return", key, []byte(`{"amount_minor":500}`))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if otherUser.State != StateExecute {
		t.Errorf("other user state = %v, want %v", otherUser.State, StateExecute)
	}

	otherRoute, err := store.Claim(ctx, "u_ada", "POST /splits/run-now", key, []byte(`{"amount_minor":500}`))
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if otherRoute.State != StateExecute {
		t.Errorf("other route state = %v, want %v", otherRoute.State, StateExecute)
	}
}
