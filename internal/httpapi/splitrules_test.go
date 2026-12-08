package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func createWallet(t *testing.T, s *salaryServer, access, name string) string {
	t.Helper()
	status, body := s.post(t, "/api/v1/wallets", `{"name":"`+name+`"}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create wallet %q status = %d; body = %s", name, status, body)
	}
	return walletID(t, body)
}

func readAll(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return string(body)
}

func splitRuleID(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		SplitRule struct {
			ID string `json:"id"`
		} `json:"split_rule"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode split rule from %s: %v", body, err)
	}
	if payload.SplitRule.ID == "" {
		t.Fatalf("body %s has no split_rule id", body)
	}
	return payload.SplitRule.ID
}

// TestSplitRuleHTTPFlow covers the public surface (issue 10): create, list in
// evaluation order, update, activate with the percentage cap and warning,
// pause, resume, and delete.
func TestSplitRuleHTTPFlow(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	walletID := createWallet(t, s, access, "Rent")

	status, body := s.post(t, "/api/v1/split-rules",
		`{"name":"Rent split","wallet_id":"`+walletID+`","fixed_minor":5000,"priority":1}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body = %s", status, body)
	}
	id := splitRuleID(t, body)
	if !strings.Contains(string(body), `"status":"draft"`) {
		t.Errorf("create body = %s, want draft status", body)
	}

	// A second rule for the same wallet is refused.
	status, _ = s.post(t, "/api/v1/split-rules",
		`{"name":"Rent split 2","wallet_id":"`+walletID+`","fixed_minor":3000,"priority":2}`, access)
	if status != http.StatusConflict {
		t.Errorf("duplicate destination status = %d, want 409", status)
	}

	// Both destinations at once is a validation error.
	status, _ = s.post(t, "/api/v1/split-rules",
		`{"name":"Both","wallet_id":"`+walletID+`","beneficiary_id":"ben_1","fixed_minor":100,"priority":1}`, access)
	if status != http.StatusUnprocessableEntity {
		t.Errorf("both destinations status = %d, want 422", status)
	}

	status, body = s.get(t, "/api/v1/split-rules", access)
	if status != http.StatusOK || !strings.Contains(string(body), id) {
		t.Errorf("list status = %d, body = %s; want 200 containing %s", status, body, id)
	}

	status, body = s.patch(t, "/api/v1/split-rules/"+id, `{"name":"Rent 2027"}`, access)
	if status != http.StatusOK || !strings.Contains(string(body), `"name":"Rent 2027"`) {
		t.Errorf("update status = %d, body = %s; want 200 with new name", status, body)
	}

	// Activate.
	status, body = s.post(t, "/api/v1/split-rules/"+id+"/activate", "", access)
	if status != http.StatusOK {
		t.Fatalf("activate status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"status":"active"`) {
		t.Errorf("activate body = %s, want active", body)
	}

	status, _ = s.post(t, "/api/v1/split-rules/"+id+"/pause", "", access)
	if status != http.StatusOK {
		t.Errorf("pause status = %d, want 200", status)
	}
	status, _ = s.post(t, "/api/v1/split-rules/"+id+"/activate", "", access)
	if status != http.StatusOK {
		t.Errorf("resume status = %d, want 200", status)
	}

	// Wallet deletion is now blocked by the real Split Rule guard.
	req, _ := http.NewRequest(http.MethodDelete, s.url+"/api/v1/wallets/"+walletID, nil)
	req.Header.Set("Authorization", "Bearer "+access)
	response, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("delete wallet: %v", err)
	}
	responseBody := readAll(t, response)
	if response.StatusCode != http.StatusConflict || !strings.Contains(responseBody, "destination_in_use") {
		t.Errorf("wallet delete status = %d, body = %s; want 409 destination_in_use", response.StatusCode, responseBody)
	}

	req, _ = http.NewRequest(http.MethodDelete, s.url+"/api/v1/split-rules/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+access)
	response, err = s.http.Do(req)
	if err != nil {
		t.Fatalf("delete rule: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Errorf("delete rule status = %d, want 204", response.StatusCode)
	}

	// With the rule gone, the wallet deletes.
	req, _ = http.NewRequest(http.MethodDelete, s.url+"/api/v1/wallets/"+walletID, nil)
	req.Header.Set("Authorization", "Bearer "+access)
	response, err = s.http.Do(req)
	if err != nil {
		t.Fatalf("delete wallet after rule delete: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Errorf("wallet delete after rule delete = %d, want 204", response.StatusCode)
	}
}

// TestSplitRuleHTTPValidationCodes covers the stable error codes and the
// Destination ownership check (spec §7, §16).
func TestSplitRuleHTTPValidationCodes(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	walletID := createWallet(t, s, access, "Rent")
	status, body := s.post(t, "/api/v1/split-rules",
		`{"name":"Rent split","wallet_id":"`+walletID+`","fixed_minor":5000,"priority":1}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body = %s", status, body)
	}
	id := splitRuleID(t, body)

	// A duplicate Destination carries the stable rule_exists code (§16).
	status, body = s.post(t, "/api/v1/split-rules",
		`{"name":"Rent split 2","wallet_id":"`+walletID+`","fixed_minor":3000,"priority":2}`, access)
	if status != http.StatusConflict || !strings.Contains(string(body), "rule_exists") {
		t.Errorf("duplicate destination status = %d, body = %s; want 409 rule_exists", status, body)
	}

	// PATCH carrying both methods is rejected, not silently ignored (§7).
	status, _ = s.patch(t, "/api/v1/split-rules/"+id, `{"fixed_minor":100,"basis_points":100}`, access)
	if status != http.StatusUnprocessableEntity {
		t.Errorf("patch both methods status = %d, want 422", status)
	}

	// A Destination that does not exist or is not owned is rejected (§7).
	status, _ = s.post(t, "/api/v1/split-rules",
		`{"name":"Ghost","wallet_id":"w_ghost","fixed_minor":100,"priority":1}`, access)
	if status != http.StatusUnprocessableEntity {
		t.Errorf("unowned destination status = %d, want 422", status)
	}
}

// TestSplitRuleActivationPercentageCap covers over_allocated and the fixed-
// rule warning through HTTP.
func TestSplitRuleActivationPercentageCap(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	walletA := createWallet(t, s, access, "Half A")
	walletB := createWallet(t, s, access, "Half B")
	walletC := createWallet(t, s, access, "Rent C")

	status, body := s.post(t, "/api/v1/split-rules",
		`{"name":"Half A","wallet_id":"`+walletA+`","basis_points":5000,"priority":1}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create A status = %d; body = %s", status, body)
	}
	a := splitRuleID(t, body)

	status, body = s.post(t, "/api/v1/split-rules",
		`{"name":"Half B","wallet_id":"`+walletB+`","basis_points":5000,"priority":2}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create B status = %d; body = %s", status, body)
	}
	b := splitRuleID(t, body)

	status, body = s.post(t, "/api/v1/split-rules",
		`{"name":"Rent C","wallet_id":"`+walletC+`","fixed_minor":5000,"priority":3}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create C status = %d; body = %s", status, body)
	}
	c := splitRuleID(t, body)

	if status, _ := s.post(t, "/api/v1/split-rules/"+a+"/activate", "", access); status != http.StatusOK {
		t.Fatalf("activate A status = %d, want 200", status)
	}
	if status, _ := s.post(t, "/api/v1/split-rules/"+b+"/activate", "", access); status != http.StatusOK {
		t.Fatalf("activate B status = %d, want 200", status)
	}

	// A fixed rule beside the 100% set activates with a warning.
	status, body = s.post(t, "/api/v1/split-rules/"+c+"/activate", "", access)
	if status != http.StatusOK {
		t.Fatalf("activate fixed status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), "warning") {
		t.Errorf("activate fixed body = %s, want a warning", body)
	}

	// A third percentage rule exceeds the cap.
	walletD := createWallet(t, s, access, "Extra D")
	status, body = s.post(t, "/api/v1/split-rules",
		`{"name":"Extra D","wallet_id":"`+walletD+`","basis_points":1000,"priority":4}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create D status = %d; body = %s", status, body)
	}
	d := splitRuleID(t, body)
	status, body = s.post(t, "/api/v1/split-rules/"+d+"/activate", "", access)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("activate over cap status = %d, want 422; body = %s", status, body)
	}
	if !strings.Contains(string(body), "over_allocated") {
		t.Errorf("activate over cap body = %s, want over_allocated", body)
	}
}

// TestUnverifiedUserCanDraftSplitRules proves drafts are configurable before
// verification (story 20) while activation stays gated (kyc_required).
func TestUnverifiedUserCanDraftSplitRules(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")

	walletID := createWallet(t, s, access, "Rent")

	status, body := s.post(t, "/api/v1/split-rules",
		`{"name":"Rent split","wallet_id":"`+walletID+`","fixed_minor":5000,"priority":1}`, access)
	if status != http.StatusCreated {
		t.Fatalf("unverified draft status = %d, want 201; body = %s", status, body)
	}
	id := splitRuleID(t, body)

	status, body = s.post(t, "/api/v1/split-rules/"+id+"/activate", "", access)
	if status != http.StatusForbidden {
		t.Errorf("unverified activate status = %d, want 403; body = %s", status, body)
	}
	if !strings.Contains(string(body), "kyc_required") {
		t.Errorf("unverified activate body = %s, want kyc_required", body)
	}
}
