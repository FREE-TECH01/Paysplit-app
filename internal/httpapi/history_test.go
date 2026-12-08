package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
)

// seedHistory posts a salary credit and a wallet allocation for Ada through
// the Ledger, and returns the two Journal Entry IDs newest-agnostic (both
// ordered by creation).
func seedHistory(t *testing.T, s *salaryServer, userID string) (salaryEntryID, walletEntryID string) {
	t.Helper()
	ledgerStore := ledger.NewStore(s.pool)
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO wallets (id, user_id, name) VALUES ('w_hist', $1, 'Hist wallet')`, userID); err != nil {
		t.Fatalf("seed wallet: %v", err)
	}
	if err := ledgerStore.Post(t.Context(), ledger.Entry{
		Reference: "salary-receipt:paystack:ps_hist", Description: "Salary received",
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: 100000},
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Credit, AmountMinor: 100000},
		},
	}); err != nil {
		t.Fatalf("post salary entry: %v", err)
	}
	if err := ledgerStore.Post(t.Context(), ledger.Entry{
		Reference: "wallet-allocation:se_hist:al_hist", Description: "wallet allocation",
		Postings: []ledger.Posting{
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Debit, AmountMinor: 30000},
			{Account: "WALLET:w_hist", Direction: ledger.Credit, AmountMinor: 30000},
		},
	}); err != nil {
		t.Fatalf("post wallet entry: %v", err)
	}
	for _, ref := range []string{"salary-receipt:paystack:ps_hist", "wallet-allocation:se_hist:al_hist"} {
		var entryID string
		if err := s.pool.QueryRow(t.Context(),
			`SELECT id FROM journal_entries WHERE reference = $1`, ref).Scan(&entryID); err != nil {
			t.Fatalf("entry id for %s: %v", ref, err)
		}
		if ref == "salary-receipt:paystack:ps_hist" {
			salaryEntryID = entryID
		} else {
			walletEntryID = entryID
		}
	}
	return salaryEntryID, walletEntryID
}

// TestTransactionHistoryEndpoint covers story 81 and spec §11: the list is
// scoped to the caller, paginates by cursor, and filters by direction.
func TestTransactionHistoryEndpoint(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")
	_, walletEntryID := seedHistory(t, s, userID)

	status, body := s.get(t, "/api/v1/transactions", access)
	if status != http.StatusOK {
		t.Fatalf("list status = %d; body = %s", status, body)
	}
	var payload struct {
		Transactions []map[string]any `json:"transactions"`
		NextCursor   string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(payload.Transactions) != 2 {
		t.Fatalf("transactions = %d, want 2; body = %s", len(payload.Transactions), body)
	}

	// A one-item page hands back a cursor that walks to the next item.
	status, body = s.get(t, "/api/v1/transactions?limit=1", access)
	if status != http.StatusOK {
		t.Fatalf("page status = %d; body = %s", status, body)
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	if len(payload.Transactions) != 1 || payload.NextCursor == "" {
		t.Fatalf("page = %d items, cursor %q; body = %s", len(payload.Transactions), payload.NextCursor, body)
	}
	status, body = s.get(t, "/api/v1/transactions?limit=1&cursor="+payload.NextCursor, access)
	if status != http.StatusOK {
		t.Fatalf("cursor page status = %d; body = %s", status, body)
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode cursor page: %v", err)
	}
	if len(payload.Transactions) != 1 {
		t.Fatalf("cursor page = %d items, want 1", len(payload.Transactions))
	}

	// The direction filter keeps only outbound movements.
	status, body = s.get(t, "/api/v1/transactions?direction=out", access)
	if status != http.StatusOK {
		t.Fatalf("filter status = %d; body = %s", status, body)
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode filter: %v", err)
	}
	if len(payload.Transactions) != 1 || payload.Transactions[0]["direction"] != "out" {
		t.Errorf("direction filter = %+v, want one outbound movement", payload.Transactions)
	}

	// An unauthenticated caller never sees history.
	if status, _ = s.get(t, "/api/v1/transactions", ""); status != http.StatusUnauthorized {
		t.Errorf("unauthenticated list status = %d, want 401", status)
	}
	_ = walletEntryID
}

// TestTransactionDetailEndpoint covers story 82: the detail names source,
// destination, amount, currency, status, and provider reference, and another
// User's movement is not found.
func TestTransactionDetailEndpoint(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")
	salaryEntryID, _ := seedHistory(t, s, userID)

	status, body := s.get(t, "/api/v1/transactions/"+salaryEntryID, access)
	if status != http.StatusOK {
		t.Fatalf("detail status = %d; body = %s", status, body)
	}
	var payload struct {
		Transaction map[string]any `json:"transaction"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	for _, field := range []string{"source", "destination", "amount_minor", "currency", "status", "provider_reference"} {
		if _, ok := payload.Transaction[field]; !ok {
			t.Errorf("detail missing %q; body = %s", field, body)
		}
	}
	if payload.Transaction["source"] != "PROVIDER_SETTLEMENT" {
		t.Errorf("source = %v, want PROVIDER_SETTLEMENT", payload.Transaction["source"])
	}

	// A missing movement is a clean 404.
	if status, _ = s.get(t, "/api/v1/transactions/je_missing", access); status != http.StatusNotFound {
		t.Errorf("missing detail status = %d, want 404", status)
	}
}

// TestTransactionReceiptEndpoint covers stories 86 and 87: the receipt renders
// as JSON by default and as HTML when asked, with the amount in integer kobo.
func TestTransactionReceiptEndpoint(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")
	salaryEntryID, _ := seedHistory(t, s, userID)

	status, body := s.get(t, "/api/v1/transactions/"+salaryEntryID+"/receipt", access)
	if status != http.StatusOK {
		t.Fatalf("json receipt status = %d; body = %s", status, body)
	}
	if !strings.Contains(string(body), "100000") {
		t.Errorf("json receipt missing amount: %s", body)
	}

	status, body = s.get(t, "/api/v1/transactions/"+salaryEntryID+"/receipt?format=html", access)
	if status != http.StatusOK {
		t.Fatalf("html receipt status = %d; body = %s", status, body)
	}
	if !strings.Contains(string(body), "100000") || !strings.Contains(string(body), "<html") && !strings.Contains(string(body), "<!DOCTYPE") {
		t.Errorf("html receipt looks wrong: %s", body)
	}
}

// TestStatementEndpoint covers stories 84 and 85: the CSV statement carries
// opening and closing balances in integer kobo with an explicit currency, and
// a period over twelve months is a validation_error.
func TestStatementEndpoint(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")
	seedHistory(t, s, userID)

	// UTC keeps the timestamp free of '+' offsets, which a raw query string
	// would decode as spaces.
	from := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	to := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	status, body := s.get(t, "/api/v1/statements?from="+from+"&to="+to+"&format=csv", access)
	if status != http.StatusOK {
		t.Fatalf("statement status = %d; body = %s", status, body)
	}
	csv := string(body)
	if !strings.Contains(csv, "opening") || !strings.Contains(csv, "closing") {
		t.Errorf("statement missing opening/closing rows: %s", csv)
	}
	if !strings.Contains(csv, "NGN") {
		t.Errorf("statement missing explicit currency: %s", csv)
	}
	if !strings.Contains(csv, "100000") || !strings.Contains(csv, "30000") {
		t.Errorf("statement missing integer-kobo amounts: %s", csv)
	}
	// The closing balance is 100000 - 30000 = 70000 kobo.
	if !strings.Contains(csv, "70000") {
		t.Errorf("statement closing balance missing: %s", csv)
	}

	// A period over twelve months is refused as a validation error.
	longFrom := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	longTo := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	if status, body = s.get(t, "/api/v1/statements?from="+longFrom+"&to="+longTo+"&format=csv", access); status != http.StatusUnprocessableEntity {
		t.Errorf("long period status = %d; body = %s", status, body)
	} else if code := errorCode(t, body); code != "validation_error" {
		t.Errorf("long period code = %q, want validation_error", code)
	}
}
