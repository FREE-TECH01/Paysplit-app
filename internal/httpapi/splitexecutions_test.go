package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
)

// TestWebhookTriggersOneAutomaticExecution covers stories 54 and 56: a
// confirmed Salary Payment triggers exactly one automatic Split Execution
// whose wallet allocation funds the rule, and a redelivered webhook never
// creates a second execution.
func TestWebhookTriggersOneAutomaticExecution(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")
	if status, body := s.post(t, "/api/v1/kyc/start",
		`{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"c2VsZmll"}`, access); status != http.StatusOK {
		t.Fatalf("kyc status = %d; body = %s", status, body)
	}

	walletID := createWallet(t, s, access, "Rent")
	status, body := s.post(t, "/api/v1/split-rules",
		`{"name":"Rent split","wallet_id":"`+walletID+`","fixed_minor":500000,"priority":1}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create split rule status = %d; body = %s", status, body)
	}
	ruleID := splitRuleID(t, body)
	if status, body = s.post(t, "/api/v1/split-rules/"+ruleID+"/activate", "", access); status != http.StatusOK {
		t.Fatalf("activate status = %d; body = %s", status, body)
	}

	event := fmt.Sprintf(
		`{"EventID":"evt-split-1","Type":"charge.success","Reference":"ps-split-1","AmountMinor":25000000,"Currency":"NGN","Destination":%q,"OccurredAt":"2026-03-12T09:00:00Z"}`,
		accountNumber(t, s, "ada@example.com"))
	status, resp := s.postWebhook(t, "/api/v1/webhooks/paystack", event, paymentWebhookSecret)
	if status/100 != 2 {
		t.Fatalf("webhook status = %d; body = %s", status, resp)
	}

	var executions int
	var execStatus string
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*), max(status) FROM split_executions`).Scan(&executions, &execStatus); err != nil {
		t.Fatalf("count executions: %v", err)
	}
	if executions != 1 {
		t.Fatalf("split executions = %d, want 1", executions)
	}
	if execStatus != "successful" {
		t.Errorf("execution status = %q, want successful", execStatus)
	}

	// The allocation funded the wallet rule.
	var walletBalance int64
	if err := s.pool.QueryRow(t.Context(),
		`SELECT COALESCE(sum(CASE WHEN direction = 'credit' THEN amount_minor ELSE 0 END)
		      - sum(CASE WHEN direction = 'debit' THEN amount_minor ELSE 0 END), 0)
		 FROM ledger_postings WHERE account = $1`, "WALLET:"+walletID).Scan(&walletBalance); err != nil {
		t.Fatalf("wallet balance: %v", err)
	}
	if walletBalance != 500000 {
		t.Errorf("wallet balance = %d, want 500000", walletBalance)
	}

	// A redelivered webhook is acknowledged without a second execution.
	if status, resp = s.postWebhook(t, "/api/v1/webhooks/paystack", event, paymentWebhookSecret); status/100 != 2 {
		t.Fatalf("replay status = %d; body = %s", status, resp)
	}
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM split_executions`).Scan(&executions); err != nil {
		t.Fatalf("count executions: %v", err)
	}
	if executions != 1 {
		t.Errorf("split executions after replay = %d, want 1", executions)
	}
}
