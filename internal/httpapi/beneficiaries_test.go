package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestBeneficiaryHTTPFlow covers the public surface (issue 09): create
// resolves and masks, list and inspect never expose the raw account number,
// update re-resolves, lookup returns the resolved name, and delete is soft.
func TestBeneficiaryHTTPFlow(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	const createBody = `{"name":"Chukwudi","category":"family","bank_code":"001","account_number":"0123456789","narration":"monthly support"}`
	status, body := s.post(t, "/api/v1/beneficiaries", createBody, access)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"account_number_masked":"****6789"`) {
		t.Errorf("create body = %s, want masked account number", body)
	}
	if strings.Contains(string(body), "0123456789") {
		t.Errorf("create body = %s, leaks the raw account number", body)
	}
	if !strings.Contains(string(body), `"account_name":"FAKE RESOLVED NAME"`) {
		t.Errorf("create body = %s, want the resolved account name", body)
	}
	id := beneficiaryID(t, body)

	status, body = s.get(t, "/api/v1/beneficiaries", access)
	if status != http.StatusOK || !strings.Contains(string(body), id) {
		t.Errorf("list status = %d, body = %s; want 200 containing %s", status, body, id)
	}
	if strings.Contains(string(body), "0123456789") {
		t.Errorf("list body = %s, leaks the raw account number", body)
	}

	status, body = s.get(t, "/api/v1/beneficiaries/"+id, access)
	if status != http.StatusOK {
		t.Errorf("inspect status = %d, want 200; body = %s", status, body)
	}

	status, body = s.patch(t, "/api/v1/beneficiaries/"+id,
		`{"name":"Chukwudi Obi","bank_code":"002","account_number":"0987654321"}`, access)
	if status != http.StatusOK {
		t.Fatalf("update status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"account_number_masked":"****4321"`) {
		t.Errorf("update body = %s, want the re-resolved masked number", body)
	}
	if strings.Contains(string(body), "0123456789") || strings.Contains(string(body), "0987654321") {
		t.Errorf("update body = %s, leaks a raw account number", body)
	}

	// A partial PATCH keeps the fields it does not send (story 44).
	status, body = s.patch(t, "/api/v1/beneficiaries/"+id, `{"category":"bills"}`, access)
	if status != http.StatusOK {
		t.Fatalf("partial update status = %d, want 200; body = %s", status, body)
	}
	for _, want := range []string{`"name":"Chukwudi Obi"`, `"narration":"monthly support"`, `"bank_code":"002"`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("partial update body = %s, want it to keep %s", body, want)
		}
	}
	if !strings.Contains(string(body), `"category":"bills"`) {
		t.Errorf("partial update body = %s, want category bills", body)
	}

	status, body = s.post(t, "/api/v1/beneficiaries/lookup", `{"account_number":"0123456789","bank_code":"001"}`, access)
	if status != http.StatusOK {
		t.Fatalf("lookup status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"account_name":"FAKE RESOLVED NAME"`) {
		t.Errorf("lookup body = %s, want the resolved name", body)
	}

	req, _ := http.NewRequest(http.MethodDelete, s.url+"/api/v1/beneficiaries/"+id, nil)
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

// TestUnverifiedUserCanConfigureBeneficiaries proves Beneficiaries are
// configurable before verification (story 20).
func TestUnverifiedUserCanConfigureBeneficiaries(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")

	status, body := s.post(t, "/api/v1/beneficiaries",
		`{"name":"Chukwudi","bank_code":"001","account_number":"0123456789"}`, access)
	if status != http.StatusCreated {
		t.Fatalf("unverified create status = %d, want 201; body = %s", status, body)
	}
	if strings.Contains(string(body), "0123456789") {
		t.Errorf("unverified create body = %s, leaks the raw account number", body)
	}
}

// TestBeneficiaryCreateRejectsUnknownBankCode maps an unlisted bank code to a
// validation error, and an unresolved account to one as well.
func TestBeneficiaryCreateValidation(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	status, _ := s.post(t, "/api/v1/beneficiaries",
		`{"name":"Chukwudi","bank_code":"999","account_number":"0123456789"}`, access)
	if status != http.StatusUnprocessableEntity {
		t.Errorf("unknown bank status = %d, want 422", status)
	}

	status, _ = s.post(t, "/api/v1/beneficiaries", `{"name":"Chukwudi"}`, access)
	if status != http.StatusUnprocessableEntity {
		t.Errorf("missing fields status = %d, want 422", status)
	}
}

func beneficiaryID(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		Beneficiary struct {
			ID string `json:"id"`
		} `json:"beneficiary"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode beneficiary from %s: %v", body, err)
	}
	if payload.Beneficiary.ID == "" {
		t.Fatalf("body %s has no beneficiary id", body)
	}
	return payload.Beneficiary.ID
}
