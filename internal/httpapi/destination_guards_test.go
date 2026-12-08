package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
)

// Destination guards over HTTP (issue 26): the Beneficiary delete guard
// end-to-end, the account numbers that must never reach the logs, and history
// that outlives the Beneficiary and Split Rule behind it.

// deleteTo issues a DELETE and returns its status and body.
func deleteTo(t *testing.T, s *salaryServer, path, access string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, s.url+path, nil)
	if err != nil {
		t.Fatalf("new delete %s: %v", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+access)
	response, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("delete %s: %v", path, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read delete %s: %v", path, err)
	}
	return response.StatusCode, body
}

// TestBeneficiaryDeleteGuardWithRealSplitRule mirrors the wallet guard test in
// splitrules_test.go for Beneficiaries (spec §7: "Deletion is blocked while a
// non-deleted Split Rule targets the Beneficiary"). The rule is the only claim
// on the recipient, so deleting it is what unblocks the delete.
func TestBeneficiaryDeleteGuardWithRealSplitRule(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	status, body := s.post(t, "/api/v1/beneficiaries",
		`{"name":"Chukwudi","category":"family","bank_code":"001","account_number":"0123456789"}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create beneficiary status = %d; body = %s", status, body)
	}
	beneficiaryID := beneficiaryID(t, body)

	status, body = s.post(t, "/api/v1/split-rules",
		`{"name":"Support","beneficiary_id":"`+beneficiaryID+`","fixed_minor":5000,"priority":1}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create split rule status = %d; body = %s", status, body)
	}
	ruleID := splitRuleID(t, body)

	// A draft rule already claims the recipient: the delete is refused with the
	// stable destination_in_use code.
	status, body = deleteTo(t, s, "/api/v1/beneficiaries/"+beneficiaryID, access)
	if status != http.StatusConflict {
		t.Fatalf("delete with a draft rule status = %d, want 409; body = %s", status, body)
	}
	if code := errorCode(t, body); code != "destination_in_use" {
		t.Errorf("delete code = %q, want destination_in_use", code)
	}

	// Activating changes nothing about the guard: a paused or active rule is
	// still a non-deleted rule.
	if status, body = s.post(t, "/api/v1/split-rules/"+ruleID+"/activate", "", access); status != http.StatusOK {
		t.Fatalf("activate status = %d; body = %s", status, body)
	}
	if status, body = deleteTo(t, s, "/api/v1/beneficiaries/"+beneficiaryID, access); status != http.StatusConflict {
		t.Errorf("delete with an active rule status = %d, want 409; body = %s", status, body)
	}

	// With the rule deleted, the recipient deletes.
	if status, body = deleteTo(t, s, "/api/v1/split-rules/"+ruleID, access); status != http.StatusNoContent {
		t.Fatalf("delete rule status = %d, want 204; body = %s", status, body)
	}
	if status, body = deleteTo(t, s, "/api/v1/beneficiaries/"+beneficiaryID, access); status != http.StatusNoContent {
		t.Fatalf("delete beneficiary status = %d, want 204; body = %s", status, body)
	}
	if status, _ = s.get(t, "/api/v1/beneficiaries/"+beneficiaryID, access); status != http.StatusNotFound {
		t.Errorf("inspect deleted beneficiary status = %d, want 404", status)
	}
}

// TestBeneficiaryAccountNumbersNeverReachLogs is the security test for spec
// §17: every Beneficiary endpoint is exercised, and neither the full account
// number the client sent nor the one it sent on update appears anywhere in the
// service log.
//
// The log buffer is only meaningful if it is actually wired to the request
// logger, so the test proves the logger wrote to it before asserting on what
// is missing from it.
func TestBeneficiaryAccountNumbersNeverReachLogs(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	const (
		firstAccount  = "0123456789"
		secondAccount = "0987654321"
	)

	status, body := s.post(t, "/api/v1/beneficiaries",
		`{"name":"Chukwudi","bank_code":"001","account_number":"`+firstAccount+`"}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d; body = %s", status, body)
	}
	id := beneficiaryID(t, body)

	if status, _ = s.get(t, "/api/v1/beneficiaries", access); status != http.StatusOK {
		t.Fatalf("list status = %d, want 200", status)
	}
	if status, _ = s.get(t, "/api/v1/beneficiaries/"+id, access); status != http.StatusOK {
		t.Fatalf("inspect status = %d, want 200", status)
	}
	if status, body = s.patch(t, "/api/v1/beneficiaries/"+id,
		`{"bank_code":"002","account_number":"`+secondAccount+`"}`, access); status != http.StatusOK {
		t.Fatalf("update status = %d; body = %s", status, body)
	}
	if status, _ = s.post(t, "/api/v1/beneficiaries/lookup",
		`{"account_number":"`+firstAccount+`","bank_code":"001"}`, access); status != http.StatusOK {
		t.Fatalf("lookup status = %d, want 200", status)
	}
	// An account number in a query string is just as much a leak as one in a
	// body, so one request carries it there.
	if status, _ = s.get(t, "/api/v1/beneficiaries?account_number="+firstAccount, access); status != http.StatusOK {
		t.Fatalf("list with query status = %d, want 200", status)
	}
	if status, _ = deleteTo(t, s, "/api/v1/beneficiaries/"+id, access); status != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", status)
	}

	logs := s.logs.String()

	// Positive control: the logger is wired to this buffer and wrote a line for
	// every request above. Without this the absence checks below would pass on
	// an empty buffer.
	if count := strings.Count(logs, `"msg":"http request"`); count < 7 {
		t.Fatalf("logged %d http requests, want at least 7; the log buffer is not capturing:\n%s", count, logs)
	}
	if !strings.Contains(logs, `"path":"/api/v1/beneficiaries"`) {
		t.Fatalf("logs do not mention the beneficiary path at all:\n%s", logs)
	}

	for _, account := range []string{firstAccount, secondAccount} {
		if strings.Contains(logs, account) {
			t.Errorf("logs leak the account number %s:\n%s", account, logs)
		}
	}
}

// transactionSummaries reads the caller's history and reduces it to a stable
// description of what moved, so a page can be compared before and after a
// deletion.
func transactionSummaries(t *testing.T, s *salaryServer, access string) []string {
	t.Helper()
	status, body := s.get(t, "/api/v1/transactions", access)
	if status != http.StatusOK {
		t.Fatalf("transactions status = %d; body = %s", status, body)
	}
	var payload struct {
		Transactions []struct {
			Kind        string `json:"kind"`
			Direction   string `json:"direction"`
			AmountMinor int64  `json:"amount_minor"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode transactions from %s: %v", body, err)
	}
	summaries := make([]string, 0, len(payload.Transactions))
	for _, tr := range payload.Transactions {
		summaries = append(summaries, fmt.Sprintf("%s %s %d", tr.Kind, tr.Direction, tr.AmountMinor))
	}
	sort.Strings(summaries)
	return summaries
}

// TestTransactionHistorySurvivesBeneficiaryAndRuleDeletion covers issue 26 and
// spec §7: "Historical transactions and Allocation snapshots remain after
// deletion." The Beneficiary and the Split Rule that paid it are deleted
// through the API; the money that already moved is still in the User's history
// with the same kind, direction, and amount.
//
// The Allocation snapshot half of this criterion is proved at the store seam in
// internal/splitexecutions (TestAllocationSnapshotSurvivesDeletion): an
// Execution has no read endpoint, so history is the only wire view of it.
func TestTransactionHistorySurvivesBeneficiaryAndRuleDeletion(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")

	if err := ledger.NewStore(s.pool).Post(t.Context(), ledger.Entry{
		Reference: "salary-receipt:paystack:ps_guard", Description: "Salary received",
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: 100000},
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Credit, AmountMinor: 100000},
		},
	}); err != nil {
		t.Fatalf("post salary entry: %v", err)
	}
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO salary_payments
		 (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, occurred_at)
		 VALUES ('sp_guard', $1, 'paystack', 'ps_guard', '2026-02', 100000, 0, 100000, now())`, userID); err != nil {
		t.Fatalf("seed salary payment: %v", err)
	}

	status, body := s.post(t, "/api/v1/beneficiaries",
		`{"name":"Chukwudi","bank_code":"001","account_number":"0123456789"}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create beneficiary status = %d; body = %s", status, body)
	}
	beneficiaryID := beneficiaryID(t, body)

	status, body = s.post(t, "/api/v1/split-rules",
		`{"name":"Support","beneficiary_id":"`+beneficiaryID+`","fixed_minor":20000,"priority":1}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create split rule status = %d; body = %s", status, body)
	}
	ruleID := splitRuleID(t, body)
	if status, body = s.post(t, "/api/v1/split-rules/"+ruleID+"/activate", "", access); status != http.StatusOK {
		t.Fatalf("activate status = %d; body = %s", status, body)
	}
	if status, body = s.postKeyed(t, "/api/v1/splits/run-now", access, "guard-1"); status != http.StatusCreated {
		t.Fatalf("run-now status = %d; body = %s", status, body)
	}

	before := transactionSummaries(t, s, access)
	want := []string{"salary_receipt in 100000", "transfer out 20000"}
	if strings.Join(before, "|") != strings.Join(want, "|") {
		t.Fatalf("history before deletion = %v, want %v", before, want)
	}

	if status, body = deleteTo(t, s, "/api/v1/split-rules/"+ruleID, access); status != http.StatusNoContent {
		t.Fatalf("delete rule status = %d, want 204; body = %s", status, body)
	}
	if status, body = deleteTo(t, s, "/api/v1/beneficiaries/"+beneficiaryID, access); status != http.StatusNoContent {
		t.Fatalf("delete beneficiary status = %d, want 204; body = %s", status, body)
	}

	after := transactionSummaries(t, s, access)
	if strings.Join(after, "|") != strings.Join(before, "|") {
		t.Errorf("history after deletion = %v, want it unchanged at %v", after, before)
	}
}
