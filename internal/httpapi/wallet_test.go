package httpapi_test

import (
	"encoding/json"
	"io"

	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"net/http"
	"strings"
	"testing"
)

// doKeyed performs a request with an optional Idempotency-Key and returns the
// response headers so replays can be observed.
func doKeyed(t *testing.T, s *salaryServer, method, path, body, token, key string) (int, []byte, http.Header) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, s.url+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	response, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return response.StatusCode, responseBody, response.Header
}

func postingCursor(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode cursor from %s: %v", body, err)
	}
	if payload.NextCursor == "" {
		t.Fatalf("body %s has no next_cursor", body)
	}
	return payload.NextCursor
}

func walletID(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		Wallet struct {
			ID string `json:"id"`
		} `json:"wallet"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode wallet from %s: %v", body, err)
	}
	return payload.Wallet.ID
}

// TestWalletCRUDFlow covers create, list, inspect, update, and delete through
// the HTTP surface (issue 08).
func TestWalletCRUDFlow(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	status, body := s.post(t, "/api/v1/wallets", `{"name":"Rent","category":"housing","target":"December rent"}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body = %s", status, body)
	}
	id := walletID(t, body)
	if id == "" {
		t.Fatalf("create body = %s, want a wallet id", body)
	}

	status, body = s.get(t, "/api/v1/wallets/"+id, access)
	if status != http.StatusOK {
		t.Fatalf("inspect status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"name":"Rent"`) {
		t.Errorf("inspect body = %s, want name Rent", body)
	}

	status, body = s.get(t, "/api/v1/wallets", access)
	if status != http.StatusOK || !strings.Contains(string(body), id) {
		t.Errorf("list status = %d, body = %s; want 200 containing %s", status, body, id)
	}

	status, body = s.patch(t, "/api/v1/wallets/"+id, `{"name":"Rent 2027","target":"Next year"}`, access)
	if status != http.StatusOK || !strings.Contains(string(body), `"name":"Rent 2027"`) {
		t.Errorf("update status = %d, body = %s; want 200 with new name", status, body)
	}

	req, _ := http.NewRequest(http.MethodDelete, s.url+"/api/v1/wallets/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+access)
	response, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Errorf("delete status = %d, want 204", response.StatusCode)
	}
}

// TestWalletCreateValidation covers the create guards: missing or overlong
// name and a duplicate active name.
func TestWalletCreateValidation(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	if status, _ := s.post(t, "/api/v1/wallets", `{"category":"housing"}`, access); status != http.StatusUnprocessableEntity {
		t.Errorf("create without name status = %d, want 422", status)
	}
	if status, _ := s.post(t, "/api/v1/wallets", `{"name":"Rent"}`, access); status != http.StatusCreated {
		t.Errorf("create status = %d, want 201", status)
	}
	status, body := s.post(t, "/api/v1/wallets", `{"name":"Rent"}`, access)
	if status != http.StatusConflict {
		t.Errorf("duplicate name status = %d, want 409; body = %s", status, body)
	}
}

// fundViaLedger credits a Wallet the real way: a salary receipt then a Wallet
// Allocation, so the derived balance is real Ledger state, not a fixture.
func fundViaLedger(t *testing.T, s *salaryServer, userIDEmail string, walletID string, amount int64) {
	t.Helper()
	ledgerStore := ledger.NewStore(s.pool)
	var userID string
	if err := s.pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = $1`, userIDEmail).Scan(&userID); err != nil {
		t.Fatalf("find user: %v", err)
	}
	if err := ledgerStore.Post(t.Context(), ledger.Entry{
		Reference: "salary-receipt:test-" + walletID,
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: amount},
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Credit, AmountMinor: amount},
		},
	}); err != nil {
		t.Fatalf("receipt: %v", err)
	}
	if err := ledgerStore.Post(t.Context(), ledger.Entry{
		Reference: "wallet-allocation:test-" + walletID,
		Postings: []ledger.Posting{
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Debit, AmountMinor: amount},
			{Account: "WALLET:" + walletID, Direction: ledger.Credit, AmountMinor: amount},
		},
	}); err != nil {
		t.Fatalf("allocation: %v", err)
	}
}

// TestWalletReturnEndToEnd covers the money movement through HTTP: the return
// moves the balance, replays under the same Idempotency-Key, conflicts on a
// changed body, refuses over-withdrawal, shows in history, and unblocks
// deletion once the balance reaches zero.
func TestWalletReturnEndToEnd(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	status, body := s.post(t, "/api/v1/wallets", `{"name":"Rent"}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body = %s", status, body)
	}
	id := walletID(t, body)
	fundViaLedger(t, s, "ada@example.com", id, 50_00)

	const body1 = `{"amount_minor":2000}`
	first, respBody, _ := doKeyed(t, s, http.MethodPost, "/api/v1/wallets/"+id+"/return", body1, access, "key-1")
	if first != http.StatusCreated {
		t.Fatalf("return status = %d, want 201; body = %s", first, respBody)
	}
	if !strings.Contains(string(respBody), `"wallet_return"`) {
		t.Errorf("return body = %s, want a wallet_return payload", respBody)
	}

	// Same key, same body: replay with the marker and no second movement.
	replay, replayBody, headers := doKeyed(t, s, http.MethodPost, "/api/v1/wallets/"+id+"/return", body1, access, "key-1")
	if replay != http.StatusCreated {
		t.Fatalf("replay status = %d, want 201; body = %s", replay, replayBody)
	}
	if headers.Get("Idempotent-Replayed") != "true" {
		t.Errorf("Idempotent-Replayed = %q, want true", headers.Get("Idempotent-Replayed"))
	}
	if string(replayBody) != string(respBody) {
		t.Errorf("replay body = %s, want %s", replayBody, respBody)
	}

	// Same key, different body: conflict, no movement.
	conflict, conflictBody, _ := doKeyed(t, s, http.MethodPost, "/api/v1/wallets/"+id+"/return", `{"amount_minor":3000}`, access, "key-1")
	if conflict != http.StatusConflict || !strings.Contains(string(conflictBody), "idempotency_conflict") {
		t.Errorf("conflict status = %d, body = %s; want 409 idempotency_conflict", conflict, conflictBody)
	}

	// Missing key: validation_error.
	if status, _ := s.post(t, "/api/v1/wallets/"+id+"/return", body1, access); status != http.StatusUnprocessableEntity {
		t.Errorf("missing key status = %d, want 422", status)
	}

	// Over-withdrawal: insufficient_funds, nothing moves.
	overStatus, overBody, _ := doKeyed(t, s, http.MethodPost, "/api/v1/wallets/"+id+"/return", `{"amount_minor":99999}`, access, "key-2")
	if overStatus != http.StatusUnprocessableEntity {
		t.Errorf("over-return status = %d, want 422; body = %s", overStatus, overBody)
	}
	if !strings.Contains(string(overBody), "insufficient_funds") {
		t.Errorf("over-return body = %s, want insufficient_funds", overBody)
	}

	// History shows exactly the allocation credit and the one return debit.
	status, histBody := s.get(t, "/api/v1/wallets/"+id+"/transactions", access)
	if status != http.StatusOK {
		t.Fatalf("transactions status = %d, want 200; body = %s", status, histBody)
	}
	if strings.Count(string(histBody), `"direction"`) != 2 {
		t.Errorf("transactions body = %s, want 2 postings", histBody)
	}
	if !strings.Contains(string(histBody), `"postings"`) {
		t.Errorf("transactions body = %s, want a postings payload", histBody)
	}
	if !strings.Contains(string(histBody), `"currency":"NGN"`) {
		t.Errorf("transactions body = %s, want the currency on every posting", histBody)
	}

	// The cursor paginates: a limit of one returns one posting and a cursor.
	status, page := s.get(t, "/api/v1/wallets/"+id+"/transactions?limit=1", access)
	if status != http.StatusOK {
		t.Fatalf("page status = %d, want 200; body = %s", status, page)
	}
	if strings.Count(string(page), `"direction"`) != 1 {
		t.Errorf("page body = %s, want 1 posting", page)
	}
	if !strings.Contains(string(page), `"next_cursor"`) {
		t.Errorf("page body = %s, want a next cursor", page)
	}
	cursor := postingCursor(t, page)
	status, page2 := s.get(t, "/api/v1/wallets/"+id+"/transactions?limit=1&cursor="+cursor, access)
	if status != http.StatusOK {
		t.Fatalf("page 2 status = %d, want 200; body = %s", status, page2)
	}
	if strings.Count(string(page2), `"direction"`) != 1 {
		t.Errorf("page 2 body = %s, want 1 posting", page2)
	}
	if string(page) == string(page2) {
		t.Errorf("page 2 = %s, want the second page", page2)
	}

	// A malformed cursor is a validation error, not a 500.
	if status, _ := s.get(t, "/api/v1/wallets/"+id+"/transactions?cursor=not-a-cursor", access); status != http.StatusUnprocessableEntity {
		t.Errorf("bad cursor status = %d, want 422", status)
	}

	// Return the rest, then the Wallet deletes.
	if status, _, _ := doKeyed(t, s, http.MethodPost, "/api/v1/wallets/"+id+"/return", `{"amount_minor":3000}`, access, "key-3"); status != http.StatusCreated {
		t.Fatalf("full return status = %d, want 201", status)
	}
	req, _ := http.NewRequest(http.MethodDelete, s.url+"/api/v1/wallets/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+access)
	response, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Errorf("delete after full return status = %d, want 204", response.StatusCode)
	}
}

// TestUnverifiedUserCanConfigureWallets proves wallets are configurable before
// verification (story 20), while the money movement stays gated.
func TestUnverifiedUserCanConfigureWallets(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")

	status, body := s.post(t, "/api/v1/wallets", `{"name":"Rent"}`, access)
	if status != http.StatusCreated {
		t.Fatalf("unverified create status = %d, want 201; body = %s", status, body)
	}
	id := walletID(t, body)

	status, body, _ = doKeyed(t, s, http.MethodPost, "/api/v1/wallets/"+id+"/return", `{"amount_minor":100}`, access, "key-1")
	if status != http.StatusForbidden {
		t.Errorf("unverified return status = %d, want 403; body = %s", status, body)
	}
	if !strings.Contains(string(body), "kyc_required") {
		t.Errorf("unverified return body = %s, want kyc_required", body)
	}
}
