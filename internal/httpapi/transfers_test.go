package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
)

// TestTransferIsReadByItsOwnerOnly covers spec §9: a User reads the Transfer
// that carries their own Beneficiary Allocation, and another User's Transfer
// does not exist for them.
func TestTransferIsReadByItsOwnerOnly(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	other := s.verifiedKYCAccess(t, "ben@example.com")

	beneficiaryID := createBeneficiary(t, s, access)
	transferID := seedTransfer(t, s, userIDForEmail(t, s, "ada@example.com"), beneficiaryID, "tr_owner", 250000, transfers.StatusFailed)

	status, body := s.get(t, "/api/v1/transfers/"+transferID, access)
	if status != http.StatusOK {
		t.Fatalf("get transfer status = %d; body = %s", status, body)
	}
	if got := transferStatusField(t, body); got != transfers.StatusFailed {
		t.Errorf("transfer status = %q, want %q", got, transfers.StatusFailed)
	}

	if status, body = s.get(t, "/api/v1/transfers/"+transferID, other); status != http.StatusNotFound {
		t.Errorf("another user's transfer status = %d; body = %s", status, body)
	}
}

// TestManualRetryEndpoint covers spec §10 and §11: a User whose Transfer failed
// for good asks for one more attempt, and the same action sent without an
// idempotency key never reaches the provider.
func TestManualRetryEndpoint(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	beneficiaryID := createBeneficiary(t, s, access)
	transferID := seedTransfer(t, s, userIDForEmail(t, s, "ada@example.com"), beneficiaryID, "tr_owner", 250000, transfers.StatusFailed)

	path := "/api/v1/transfers/" + transferID + "/retry"
	status, body := s.postKeyed(t, path, access, "retry-1")
	if status != http.StatusAccepted {
		t.Fatalf("retry status = %d; body = %s", status, body)
	}
	if got := transferStatusField(t, body); got != transfers.StatusSuccess {
		t.Errorf("transfer status after retry = %q, want %q", got, transfers.StatusSuccess)
	}
	if attempts := transferAttempts(t, s, transferID); attempts != 1 {
		t.Errorf("attempts after a manual retry = %v, want 1", attempts)
	}

	// A retry without the header is refused: a manual money action must never
	// be sent twice by accident (spec §11).
	if status, body = s.post(t, path, "", access); status != http.StatusUnprocessableEntity {
		t.Fatalf("retry without a key status = %d; body = %s", status, body)
	}
	if attempts := transferAttempts(t, s, transferID); attempts != 1 {
		t.Errorf("attempts after the unkeyed retry = %v, want 1", attempts)
	}

	// A Transfer that is not failed has nothing to retry (spec §10).
	if status, body = s.postKeyed(t, path, access, "retry-2"); status != http.StatusConflict {
		t.Errorf("retry of a settled transfer status = %d; body = %s", status, body)
	}
}

// TestTransferWebhookSettlesTheTransfer covers spec §9 and §12: a signed
// callback settles the Transfer and moves its committed money out of
// TRANSFERS_PAYABLE, and a redelivery does not settle it twice.
func TestTransferWebhookSettlesTheTransfer(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	beneficiaryID := createBeneficiary(t, s, access)
	transferID := seedTransfer(t, s, userIDForEmail(t, s, "ada@example.com"), beneficiaryID, "tr_settle", 250000, transfers.StatusPending)

	event := fmt.Sprintf(
		`{"EventID":"evt-transfer-1","Type":"transfer.success","Reference":%q,"AmountMinor":250000,"Currency":"NGN","OccurredAt":"2026-03-12T09:00:00Z"}`,
		transferProviderReference(t, s, transferID))
	if status, resp := s.postWebhook(t, "/api/v1/webhooks/paystack", event, paymentWebhookSecret); status/100 != 2 {
		t.Fatalf("webhook status = %d; body = %s", status, resp)
	}
	if got := transferColumn(t, s, transferID, "status"); got != transfers.StatusSuccess {
		t.Fatalf("transfer status = %v, want %s", got, transfers.StatusSuccess)
	}
	if payable := transfersPayableBalance(t, s); payable != 0 {
		t.Errorf("TRANSFERS_PAYABLE balance = %v, want 0 after settlement", payable)
	}
	var settled bool
	if err := s.pool.QueryRow(t.Context(),
		`SELECT settled_at IS NOT NULL FROM transfers WHERE id = $1`, transferID).Scan(&settled); err != nil {
		t.Fatalf("settled_at: %v", err)
	}
	if !settled {
		t.Error("a settled Transfer records when it settled")
	}

	// The provider redelivers: the settlement is acknowledged, not posted twice.
	if status, resp := s.postWebhook(t, "/api/v1/webhooks/paystack", event, paymentWebhookSecret); status/100 != 2 {
		t.Fatalf("replay status = %d; body = %s", status, resp)
	}
	if payable := transfersPayableBalance(t, s); payable != 0 {
		t.Errorf("TRANSFERS_PAYABLE balance after replay = %v, want 0", payable)
	}
	// The owner sees the settled Transfer.
	if status, body := s.get(t, "/api/v1/transfers/"+transferID, access); status != http.StatusOK {
		t.Fatalf("get transfer status = %d; body = %s", status, body)
	} else if got := transferStatusField(t, body); got != transfers.StatusSuccess {
		t.Errorf("transfer status = %q, want %q", got, transfers.StatusSuccess)
	}
}

// TestTransferWebhookRecordsAMismatch covers spec §10 and §14: a callback that
// disagrees with the amount PaySplit committed is acknowledged, does not settle,
// and is recorded for a human to resolve.
func TestTransferWebhookRecordsAMismatch(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	beneficiaryID := createBeneficiary(t, s, access)
	transferID := seedTransfer(t, s, userIDForEmail(t, s, "ada@example.com"), beneficiaryID, "tr_mismatch", 250000, transfers.StatusProcessing)

	event := fmt.Sprintf(
		`{"EventID":"evt-transfer-2","Type":"transfer.success","Reference":%q,"AmountMinor":999,"Currency":"NGN","OccurredAt":"2026-03-12T09:00:00Z"}`,
		transferProviderReference(t, s, transferID))
	if status, resp := s.postWebhook(t, "/api/v1/webhooks/paystack", event, paymentWebhookSecret); status/100 != 2 {
		t.Fatalf("webhook status = %d; body = %s", status, resp)
	}
	if got := transferColumn(t, s, transferID, "status"); got != transfers.StatusProcessing {
		t.Fatalf("transfer status = %v, want %s", got, transfers.StatusProcessing)
	}

	var issues int
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM reconciliation_issues WHERE transfer_id = $1`,
		transferID).Scan(&issues); err != nil {
		t.Fatalf("count issues: %v", err)
	}
	if issues != 1 {
		t.Errorf("recorded issues = %d, want 1", issues)
	}
}

// seedTransfer writes a Transfer as the Split Engine would have recorded it, in
// the state the test starts from, together with the money it committed. The
// chain a Transfer sits on — Salary Payment, Split Execution, Allocation — is
// written too, because every one of those rows is a real record of money.
func seedTransfer(t *testing.T, s *salaryServer, userID, beneficiaryID, suffix string, amountMinor int64, status string) string {
	t.Helper()

	paymentID := "pay_" + suffix
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO salary_payments
		 (id, user_id, provider, provider_reference, pay_cycle, amount_minor,
		  allocated_minor, remaining_minor, currency, occurred_at)
		 VALUES ($1, $2, 'paystack', $3, '2026-03', $4, $5, $6, 'NGN', '2026-03-12T09:00:00Z')`,
		paymentID, userID, "ps-"+suffix, amountMinor, 0, amountMinor); err != nil {
		t.Fatalf("seed salary payment: %v", err)
	}

	executionID := "se_" + suffix
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO split_executions
		 (id, salary_payment_id, user_id, trigger_kind, base_amount_minor, currency, status)
		 VALUES ($1, $2, $3, 'automatic', $4, 'NGN', 'successful')`,
		executionID, paymentID, userID, amountMinor); err != nil {
		t.Fatalf("seed split execution: %v", err)
	}

	ruleID := "sr_" + suffix
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO split_rules
		 (id, user_id, name, destination_type, destination_id, method, amount_minor, priority, status)
		 VALUES ($1, $2, 'Rent split', 'beneficiary', $3, 'fixed', $4, 1, 'active')`,
		ruleID, userID, beneficiaryID, amountMinor); err != nil {
		t.Fatalf("seed split rule: %v", err)
	}

	allocID := "alloc_" + suffix
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO split_allocations
		 (id, split_execution_id, split_rule_id, user_id, ordinal, rule_name,
		  destination_type, destination_id, method, fixed_minor, priority,
		  requested_amount_minor, allocated_amount_minor, status)
		 VALUES ($1, $2, $3, $4, 1, 'Rent split', 'beneficiary', $5, 'fixed', $6, 1, $7, $8, 'success')`,
		allocID, executionID, ruleID, userID, beneficiaryID, amountMinor, amountMinor, amountMinor); err != nil {
		t.Fatalf("seed allocation: %v", err)
	}

	transferID := "tr_" + suffix
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO transfers
		 (id, allocation_id, user_id, beneficiary_id, salary_payment_id,
		  amount_minor, currency, status, provider_reference)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		transferID, allocID, userID, beneficiaryID, paymentID,
		amountMinor, "NGN", status, "payplit-"+transferID); err != nil {
		t.Fatalf("seed transfer: %v", err)
	}

	// The committed money is one balanced Journal Entry: the Salary Account is
	// debited and TRANSFERS_PAYABLE credited (spec §9). The balance check fires
	// at commit, so both postings are written in one transaction.
	tx, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin seed ledger: %v", err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()

	entryID := "je_" + transferID
	if _, err := tx.Exec(t.Context(),
		`INSERT INTO journal_entries (id, reference, description) VALUES ($1, $2, $3)`,
		entryID, "transfer-initiated:"+transferID+":0", "transfer initiated"); err != nil {
		t.Fatalf("seed journal entry: %v", err)
	}
	for _, posting := range []struct{ account, direction string }{
		{"SALARY_ACCOUNT:" + userID, "debit"},
		{transfers.TransfersPayableAccount, "credit"},
	} {
		if _, err := tx.Exec(t.Context(),
			`INSERT INTO ledger_postings (id, entry_id, account, direction, amount_minor)
			 VALUES ($1, $2, $3, $4, $5)`,
			"lp_"+entryID+posting.direction, entryID, posting.account, posting.direction, amountMinor); err != nil {
			t.Fatalf("seed posting: %v", err)
		}
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatalf("commit seed ledger: %v", err)
	}
	return transferID
}

// userIDForEmail reads the User id behind a registered account.
func userIDForEmail(t *testing.T, s *salaryServer, email string) string {
	t.Helper()
	var userID string
	if err := s.pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = $1`, email).Scan(&userID); err != nil {
		t.Fatalf("user id for %s: %v", email, err)
	}
	return userID
}

// transferAttempts reads how many attempts the current campaign has made.
func transferAttempts(t *testing.T, s *salaryServer, transferID string) int {
	t.Helper()
	var attempts int
	if err := s.pool.QueryRow(t.Context(),
		`SELECT attempts FROM transfers WHERE id = $1`, transferID).Scan(&attempts); err != nil {
		t.Fatalf("attempts: %v", err)
	}
	return attempts
}

func transferProviderReference(t *testing.T, s *salaryServer, transferID string) string {
	t.Helper()
	var reference string
	if err := s.pool.QueryRow(t.Context(),
		`SELECT provider_reference FROM transfers WHERE id = $1`, transferID).Scan(&reference); err != nil {
		t.Fatalf("provider reference: %v", err)
	}
	return reference
}

func transferColumn(t *testing.T, s *salaryServer, transferID, column string) any {
	t.Helper()
	var value any
	query := "SELECT " + column + " FROM transfers WHERE id = $1"
	if err := s.pool.QueryRow(t.Context(), query, transferID).Scan(&value); err != nil {
		t.Fatalf("read %s: %v", column, err)
	}
	return value
}

func transfersPayableBalance(t *testing.T, s *salaryServer) int64 {
	t.Helper()
	var balance int64
	if err := s.pool.QueryRow(t.Context(),
		`SELECT COALESCE(sum(CASE WHEN direction = 'credit' THEN amount_minor ELSE -amount_minor END), 0)
		 FROM ledger_postings WHERE account = $1`, transfers.TransfersPayableAccount).
		Scan(&balance); err != nil {
		t.Fatalf("payable balance: %v", err)
	}
	return balance
}

// createBeneficiary adds a Beneficiary the Transfer can be paid to.
func createBeneficiary(t *testing.T, s *salaryServer, access string) string {
	t.Helper()
	status, body := s.post(t, "/api/v1/beneficiaries",
		`{"name":"Chukwudi","category":"family","bank_code":"001","account_number":"0123456789","narration":"monthly support"}`,
		access)
	if status != http.StatusCreated {
		t.Fatalf("create beneficiary status = %d; body = %s", status, body)
	}
	return beneficiaryID(t, body)
}

func transferStatusField(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		Transfer struct {
			Status string `json:"status"`
		} `json:"transfer"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode transfer from %s: %v", body, err)
	}
	if payload.Transfer.Status == "" {
		t.Fatalf("body %s has no transfer status", body)
	}
	return payload.Transfer.Status
}

// postKeyed sends a manual money request carrying an Idempotency-Key
// (spec §11).
func (s *salaryServer) postKeyed(t *testing.T, path, access, key string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.url+path, strings.NewReader(""))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set(httpapi.IdempotencyKeyHeader, key)
	response, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("post %s: %v", path, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return response.StatusCode, body
}
