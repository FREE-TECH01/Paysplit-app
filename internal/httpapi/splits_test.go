package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
)

// seedRunNowFixture adds the wallet, active Split Rule, and Salary Payment a
// Run Now test runs against, and returns the user's ID.
func seedRunNowFixture(t *testing.T, s *salaryServer, access, email string) string {
	t.Helper()
	userID := userIDForEmail(t, s, email)
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO wallets (id, user_id, name) VALUES ('w_run', $1, 'Savings')`, userID); err != nil {
		t.Fatalf("seed wallet: %v", err)
	}
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO split_rules
		 (id, user_id, name, destination_type, destination_id, method, amount_minor, priority, status)
		 VALUES ('r_run', $1, 'Savings', 'wallet', 'w_run', 'fixed', 30000, 1, 'active')`, userID); err != nil {
		t.Fatalf("seed split rule: %v", err)
	}
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO salary_payments
		 (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, occurred_at)
		 VALUES ('sp_run', $1, 'paystack', 'sp_run', '2026-01', 100000, 0, 100000, now())`, userID); err != nil {
		t.Fatalf("seed salary payment: %v", err)
	}
	return userID
}

func errorCode(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode error from %s: %v", body, err)
	}
	return payload.Error.Code
}

// TestRunNowEndpoint covers stories 62 and 66 and spec §11: a verified User
// triggers a manual Split Execution with an Idempotency-Key, a replay with the
// same key does not run twice, an unkeyed call is refused, and an empty state
// is a 409 no_available_funds.
func TestRunNowEndpoint(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := seedRunNowFixture(t, s, access, "ada@example.com")

	status, body := s.postKeyed(t, "/api/v1/splits/run-now", access, "run-1")
	if status != http.StatusCreated {
		t.Fatalf("run-now status = %d; body = %s", status, body)
	}
	var payload struct {
		Execution struct {
			ID              string `json:"id"`
			SalaryPaymentID string `json:"salary_payment_id"`
			Trigger         string `json:"trigger"`
			Status          string `json:"status"`
			Allocations     []struct {
				RuleName             string `json:"rule_name"`
				AllocatedAmountMinor int64  `json:"allocated_amount_minor"`
				Status               string `json:"status"`
			} `json:"allocations"`
		} `json:"execution"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode execution from %s: %v", body, err)
	}
	if payload.Execution.Trigger != "manual" {
		t.Errorf("trigger = %q, want manual", payload.Execution.Trigger)
	}
	if payload.Execution.SalaryPaymentID != "sp_run" {
		t.Errorf("payment = %q, want sp_run", payload.Execution.SalaryPaymentID)
	}
	if payload.Execution.Status != "successful" {
		t.Errorf("status = %q, want successful", payload.Execution.Status)
	}
	if len(payload.Execution.Allocations) != 1 ||
		payload.Execution.Allocations[0].AllocatedAmountMinor != 30000 {
		t.Errorf("allocations = %+v, want one 30000 allocation", payload.Execution.Allocations)
	}
	var remaining int64
	if err := s.pool.QueryRow(t.Context(),
		`SELECT remaining_minor FROM salary_payments WHERE id = 'sp_run'`).Scan(&remaining); err != nil {
		t.Fatalf("read payment: %v", err)
	}
	if remaining != 70000 {
		t.Errorf("remaining = %d, want 70000", remaining)
	}

	// A replay with the same key returns the stored response without a second
	// run (spec §11).
	if status2, body2 := s.postKeyed(t, "/api/v1/splits/run-now", access, "run-1"); status2 != http.StatusCreated {
		t.Errorf("replay status = %d; body = %s", status2, body2)
	} else if string(body2) != string(body) {
		t.Errorf("replay body = %s, want the original %s", body2, body)
	}
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM split_executions WHERE user_id = $1`, userID).Scan(&remaining); err != nil {
		t.Fatalf("count executions: %v", err)
	}
	if remaining != 1 {
		t.Errorf("executions = %d, want 1 (the replay must not run twice)", remaining)
	}

	// An unkeyed call is refused: a manual money action needs a key.
	if status3, body3 := s.post(t, "/api/v1/splits/run-now", "", access); status3 != http.StatusUnprocessableEntity {
		t.Errorf("unkeyed run-now status = %d; body = %s", status3, body3)
	}

	// Every rule is now satisfied for sp_run: the empty state is a 409 with
	// the no_available_funds code (story 66).
	if status4, body4 := s.postKeyed(t, "/api/v1/splits/run-now", access, "run-2"); status4 != http.StatusConflict {
		t.Errorf("empty-state status = %d; body = %s", status4, body4)
	} else if code := errorCode(t, body4); code != httpapi.CodeNoAvailableFunds {
		t.Errorf("empty-state code = %q, want %q", code, httpapi.CodeNoAvailableFunds)
	}
}

// TestRunNowRequiresAuth covers the guard: an unauthenticated call never
// reaches the Split Engine.
func TestRunNowRequiresAuth(t *testing.T) {
	s := newSalaryServer(t)
	if status, _ := s.postKeyed(t, "/api/v1/splits/run-now", "", "run-noauth"); status != http.StatusUnauthorized {
		t.Errorf("unauthenticated run-now status = %d, want 401", status)
	}
}
