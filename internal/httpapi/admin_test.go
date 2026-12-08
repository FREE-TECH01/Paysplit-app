package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
)

const adminPassword = "admin-password-12"

type adminServer struct{ *salaryServer }

func newAdminServer(t *testing.T) *adminServer {
	t.Helper()
	return &adminServer{salaryServer: newSalaryServer(t)}
}

// request performs one request with extra headers, which the basic helpers do
// not support (Idempotency-Key).
func (s *adminServer) request(t *testing.T, method, path, body, token string, headers map[string]string) (int, []byte, http.Header) {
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
	for key, value := range headers {
		req.Header.Set(key, value)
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

func (s *adminServer) createAdmin(t *testing.T) {
	t.Helper()
	hash, err := auth.HashPassword(adminPassword)
	if err != nil {
		t.Fatalf("hash admin password: %v", err)
	}
	if _, err := s.pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash, role, email_verified_at)
		 VALUES ('usr_admin_test', 'PaySplit', 'Admin', 'admin@paysplit.test', $1, 'admin', now())`,
		hash); err != nil {
		t.Fatalf("create admin: %v", err)
	}
}

func (s *adminServer) adminLogin(t *testing.T, email, password string) (int, []byte) {
	t.Helper()
	return s.post(t, "/api/v1/admin/auth/login", `{"email":"`+email+`","password":"`+password+`"}`, "")
}

func (s *adminServer) adminAccess(t *testing.T) string {
	t.Helper()
	status, body := s.adminLogin(t, "admin@paysplit.test", adminPassword)
	if status != http.StatusOK {
		t.Fatalf("admin login status = %d; body = %s", status, body)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode admin login: %v", err)
	}
	if payload.AccessToken == "" {
		t.Fatalf("admin access token is empty; body = %s", body)
	}
	return payload.AccessToken
}

func userIDByEmail(t *testing.T, s *adminServer, email string) string {
	t.Helper()
	var userID string
	if err := s.pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = $1`, email).Scan(&userID); err != nil {
		t.Fatalf("find user %s: %v", email, err)
	}
	return userID
}

func TestAdminLoginScopesTokens(t *testing.T) {
	s := newAdminServer(t)
	s.createAdmin(t)
	adminToken := s.adminAccess(t)

	userAccess := s.verifiedKYCAccess(t, "ada@example.com")

	t.Run("admin token opens admin routes", func(t *testing.T) {
		status, body := s.get(t, "/api/v1/admin/me", adminToken)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", status, body)
		}
		if !strings.Contains(string(body), `"role":"admin"`) {
			t.Errorf("body = %s, want the admin role", body)
		}
	})

	t.Run("user token is rejected on admin routes", func(t *testing.T) {
		status, body := s.get(t, "/api/v1/admin/users", userAccess)
		if status != http.StatusForbidden {
			t.Errorf("status = %d, want 403; body = %s", status, body)
		}
	})

	t.Run("admin token is rejected on user routes", func(t *testing.T) {
		for _, path := range []string{"/api/v1/me", "/api/v1/wallets", "/api/v1/salary-account"} {
			status, body := s.get(t, path, adminToken)
			if status != http.StatusForbidden {
				t.Errorf("GET %s status = %d, want 403; body = %s", path, status, body)
			}
		}
	})

	t.Run("there is no admin self-signup and customer login refuses admins", func(t *testing.T) {
		status, _ := s.post(t, "/api/v1/admin/register",
			`{"first_name":"Eve","last_name":"Admin","email":"eve@example.com","password":"admin-password-12","confirm_password":"admin-password-12"}`, "")
		if status != http.StatusNotFound {
			t.Errorf("admin register status = %d, want 404", status)
		}
		status, _ = s.adminLogin(t, "ada@example.com", "correct-horse-12")
		if status != http.StatusUnauthorized {
			t.Errorf("customer admin login status = %d, want 401", status)
		}
		status, _ = s.post(t, "/api/v1/auth/login",
			`{"email":"admin@paysplit.test","password":"`+adminPassword+`"}`, "")
		if status != http.StatusUnauthorized {
			t.Errorf("admin customer login status = %d, want 401", status)
		}
	})

	t.Run("admin routes require a token", func(t *testing.T) {
		status, _ := s.get(t, "/api/v1/admin/users", "")
		if status != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", status)
		}
	})
}

func TestAdminListsSearchesAndInspectsUsers(t *testing.T) {
	s := newAdminServer(t)
	s.createAdmin(t)
	adminToken := s.adminAccess(t)

	adaAccess := s.verifiedKYCAccess(t, "ada@example.com")
	if status, body := s.post(t, "/api/v1/salary-account/provision", "{}", adaAccess); status != http.StatusOK {
		t.Fatalf("provision status = %d; body = %s", status, body)
	}
	s.verifiedKYCAccess(t, "grace@example.com")

	status, body := s.get(t, "/api/v1/admin/users?search=ada%40", adminToken)
	if status != http.StatusOK {
		t.Fatalf("search status = %d; body = %s", status, body)
	}
	var list struct {
		Users []struct {
			ID                  string  `json:"id"`
			Email               string  `json:"email"`
			KYCStatus           string  `json:"kyc_status"`
			SalaryAccountStatus string  `json:"salary_account_status"`
			PasswordHash        *string `json:"password_hash"`
		} `json:"users"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode users: %v", err)
	}
	if len(list.Users) != 1 || list.Users[0].Email != "ada@example.com" {
		t.Fatalf("users = %+v, want only ada", list.Users)
	}
	if list.Users[0].KYCStatus != "approved" || list.Users[0].SalaryAccountStatus != "active" {
		t.Errorf("user = %+v, want approved KYC and an active Salary Account", list.Users[0])
	}
	if list.Users[0].PasswordHash != nil || strings.Contains(string(body), "password") {
		t.Errorf("user list leaks password data: %s", body)
	}
	if strings.Contains(string(body), "admin@paysplit.test") {
		t.Errorf("user list includes the admin account: %s", body)
	}

	adaID := userIDByEmail(t, s, "ada@example.com")
	status, body = s.get(t, "/api/v1/admin/users/"+adaID, adminToken)
	if status != http.StatusOK {
		t.Fatalf("detail status = %d; body = %s", status, body)
	}
	var detail struct {
		User struct {
			Email         string `json:"email"`
			SalaryAccount *struct {
				AccountNumber string `json:"account_number"`
				Status        string `json:"status"`
			} `json:"salary_account"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.User.SalaryAccount == nil || detail.User.SalaryAccount.AccountNumber == "" {
		t.Errorf("detail = %s, want the Salary Account", body)
	}
	for _, forbidden := range []string{"password", "bvn", "nin", "identifier_hash"} {
		if strings.Contains(strings.ToLower(string(body)), forbidden) {
			t.Errorf("detail contains %q: %s", forbidden, body)
		}
	}

	status, _ = s.get(t, "/api/v1/admin/users/usr_missing", adminToken)
	if status != http.StatusNotFound {
		t.Errorf("unknown user status = %d, want 404", status)
	}
}

func TestAdminSeesPlatformSalaryTransactions(t *testing.T) {
	s := newAdminServer(t)
	s.createAdmin(t)
	adminToken := s.adminAccess(t)

	access := s.verifiedKYCAccess(t, "ada@example.com")
	if status, body := s.post(t, "/api/v1/salary-account/provision", "{}", access); status != http.StatusOK {
		t.Fatalf("provision status = %d; body = %s", status, body)
	}
	walletID := createWallet(t, s.salaryServer, access, "Rent")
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
		`{"EventID":"evt-admin-1","Type":"charge.success","Reference":"ps-admin-1","AmountMinor":25000000,"Currency":"NGN","Destination":%q,"OccurredAt":"2026-03-12T09:00:00Z"}`,
		accountNumber(t, s.salaryServer, "ada@example.com"))
	if status, body := s.postWebhook(t, "/api/v1/webhooks/paystack", event, paymentWebhookSecret); status/100 != 2 {
		t.Fatalf("webhook status = %d; body = %s", status, body)
	}

	status, body = s.get(t, "/api/v1/admin/salary-transactions?search=ada", adminToken)
	if status != http.StatusOK {
		t.Fatalf("transactions status = %d; body = %s", status, body)
	}
	var payload struct {
		Transactions []struct {
			UserEmail string `json:"user_email"`
			User      struct {
				Email string `json:"email"`
			} `json:"user"`
			ProviderReference string `json:"provider_reference"`
			AmountMinor       int64  `json:"amount_minor"`
			AllocatedMinor    int64  `json:"allocated_minor"`
			RemainingMinor    int64  `json:"remaining_minor"`
			ExecutionStatus   string `json:"split_execution_status"`
		} `json:"salary_transactions"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode transactions: %v", err)
	}
	if len(payload.Transactions) != 1 {
		t.Fatalf("transactions = %d, want 1; body = %s", len(payload.Transactions), body)
	}
	tx := payload.Transactions[0]
	if tx.User.Email != "ada@example.com" || tx.ProviderReference != "ps-admin-1" {
		t.Errorf("transaction = %+v, want ada and ps-admin-1", tx)
	}
	if tx.AmountMinor != 25_000_000 || tx.AllocatedMinor != 500_000 || tx.RemainingMinor != 24_500_000 {
		t.Errorf("amounts = %d/%d/%d, want 25000000/500000/24500000", tx.AmountMinor, tx.AllocatedMinor, tx.RemainingMinor)
	}
	if tx.ExecutionStatus != "successful" {
		t.Errorf("execution status = %q, want successful", tx.ExecutionStatus)
	}
}

func TestAdminPayInConfirmsAndSplitsOnce(t *testing.T) {
	s := newAdminServer(t)
	s.createAdmin(t)
	adminToken := s.adminAccess(t)

	userAccess := s.verifiedKYCAccess(t, "ada@example.com")
	if status, body := s.post(t, "/api/v1/salary-account/provision", "{}", userAccess); status != http.StatusOK {
		t.Fatalf("provision status = %d; body = %s", status, body)
	}
	walletID := createWallet(t, s.salaryServer, userAccess, "Rent")
	status, body := s.post(t, "/api/v1/split-rules",
		`{"name":"Rent split","wallet_id":"`+walletID+`","fixed_minor":500000,"priority":1}`, userAccess)
	if status != http.StatusCreated {
		t.Fatalf("create split rule status = %d; body = %s", status, body)
	}
	ruleID := splitRuleID(t, body)
	if status, body = s.post(t, "/api/v1/split-rules/"+ruleID+"/activate", "", userAccess); status != http.StatusOK {
		t.Fatalf("activate status = %d; body = %s", status, body)
	}
	userID := userIDByEmail(t, s, "ada@example.com")

	payInBody := `{"user_id":"` + userID + `","amount_minor":25000000}`
	status, body, _ = s.request(t, http.MethodPost, "/api/v1/admin/pay-ins", payInBody, adminToken, nil)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("pay-in without key status = %d, want 422; body = %s", status, body)
	}

	status, body, _ = s.request(t, http.MethodPost, "/api/v1/admin/pay-ins", payInBody, adminToken,
		map[string]string{"Idempotency-Key": "payin-key-1"})
	if status != http.StatusCreated {
		t.Fatalf("create pay-in status = %d; body = %s", status, body)
	}
	var created struct {
		PayIn struct {
			ID                string `json:"id"`
			Status            string `json:"status"`
			ProviderReference string `json:"provider_reference"`
			DemoBankURL       string `json:"demo_bank_url"`
			TestMode          bool   `json:"test_mode"`
			AmountMinor       int64  `json:"amount_minor"`
		} `json:"pay_in"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode pay-in: %v", err)
	}
	if created.PayIn.Status != "pending" || created.PayIn.ProviderReference == "" || created.PayIn.DemoBankURL == "" {
		t.Errorf("pay-in = %+v, want a pending intent with a demo-bank link", created.PayIn)
	}
	if created.PayIn.TestMode || created.PayIn.AmountMinor != 25_000_000 {
		t.Errorf("pay-in = %+v, want test_mode false and the requested amount", created.PayIn)
	}

	// The same key and body replays the stored response instead of creating a
	// second Pay-in.
	status, _, header := s.request(t, http.MethodPost, "/api/v1/admin/pay-ins", payInBody, adminToken,
		map[string]string{"Idempotency-Key": "payin-key-1"})
	if status != http.StatusCreated || header.Get("Idempotent-Replayed") != "true" {
		t.Errorf("replay status = %d, replayed = %q; want 201 and replayed", status, header.Get("Idempotent-Replayed"))
	}
	var payInCount int
	if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM salary_payins`).Scan(&payInCount); err != nil {
		t.Fatalf("count pay-ins: %v", err)
	}
	if payInCount != 1 {
		t.Fatalf("pay-ins = %d, want 1", payInCount)
	}

	// The Pay-in is listable and inspectable while pending.
	status, body = s.get(t, "/api/v1/admin/pay-ins", adminToken)
	if status != http.StatusOK || !strings.Contains(string(body), created.PayIn.ID) {
		t.Fatalf("list status = %d; body = %s", status, body)
	}
	status, body = s.get(t, "/api/v1/admin/pay-ins/"+created.PayIn.ID, adminToken)
	if status != http.StatusOK || !strings.Contains(string(body), `"status":"pending"`) {
		t.Fatalf("detail status = %d; body = %s", status, body)
	}

	// simulate-credit goes through the signed webhook handler and is labelled
	// test_mode.
	status, body, _ = s.request(t, http.MethodPost, "/api/v1/admin/pay-ins/"+created.PayIn.ID+"/simulate-credit", "", adminToken, nil)
	if status/100 != 2 {
		t.Fatalf("simulate-credit status = %d; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"test_mode":true`) {
		t.Errorf("simulate-credit body = %s, want test_mode true", body)
	}

	// Exactly one Salary Payment and one automatic Split Execution exist.
	var payments, executions int
	var executionStatus string
	if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM salary_payments`).Scan(&payments); err != nil {
		t.Fatalf("count salary payments: %v", err)
	}
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*), coalesce(max(status), '') FROM split_executions WHERE trigger_kind = 'automatic'`).
		Scan(&executions, &executionStatus); err != nil {
		t.Fatalf("count executions: %v", err)
	}
	if payments != 1 || executions != 1 || executionStatus != "successful" {
		t.Errorf("payments=%d executions=%d status=%q; want 1, 1, successful", payments, executions, executionStatus)
	}

	// The intent is confirmed and linked to the Salary Payment.
	status, body = s.get(t, "/api/v1/admin/pay-ins/"+created.PayIn.ID, adminToken)
	if status != http.StatusOK {
		t.Fatalf("detail after credit status = %d; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"status":"confirmed"`) || !strings.Contains(string(body), `"salary_payment_id":"`) {
		t.Errorf("body = %s, want a confirmed pay-in linked to the Salary Payment", body)
	}
	if !strings.Contains(string(body), `"test_mode":true`) {
		t.Errorf("body = %s, want test_mode true", body)
	}

	// A second simulation is refused, so a Pay-in confirms once.
	status, body, _ = s.request(t, http.MethodPost, "/api/v1/admin/pay-ins/"+created.PayIn.ID+"/simulate-credit", "", adminToken, nil)
	if status != http.StatusConflict {
		t.Errorf("second simulate-credit status = %d, want 409; body = %s", status, body)
	}
}

func TestAdminPayInRequiresAnActiveSalaryAccount(t *testing.T) {
	s := newAdminServer(t)
	s.createAdmin(t)
	adminToken := s.adminAccess(t)

	s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDByEmail(t, s, "ada@example.com")

	status, body, _ := s.request(t, http.MethodPost, "/api/v1/admin/pay-ins",
		`{"user_id":"`+userID+`","amount_minor":1000}`, adminToken,
		map[string]string{"Idempotency-Key": "payin-key-no-account"})
	if status != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422; body = %s", status, body)
	}
}

func TestAdminProfileAndPasswordAndAudit(t *testing.T) {
	s := newAdminServer(t)
	s.createAdmin(t)
	adminToken := s.adminAccess(t)

	status, body := s.patch(t, "/api/v1/admin/me", `{"first_name":"Ada","last_name":"Admin"}`, adminToken)
	if status != http.StatusOK {
		t.Fatalf("patch me status = %d; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"first_name":"Ada"`) {
		t.Errorf("body = %s, want the updated name", body)
	}

	status, _ = s.post(t, "/api/v1/admin/me/password",
		`{"current_password":"wrong-password-99","password":"new-admin-pass-99","confirm_password":"new-admin-pass-99"}`, adminToken)
	if status != http.StatusUnauthorized {
		t.Errorf("wrong current password status = %d, want 401", status)
	}
	status, body = s.post(t, "/api/v1/admin/me/password",
		`{"current_password":"`+adminPassword+`","password":"new-admin-pass-99","confirm_password":"new-admin-pass-99"}`, adminToken)
	if status != http.StatusOK {
		t.Fatalf("change password status = %d; body = %s", status, body)
	}

	if status, _ := s.adminLogin(t, "admin@paysplit.test", adminPassword); status != http.StatusUnauthorized {
		t.Errorf("old admin password status = %d, want 401", status)
	}
	if status, body := s.adminLogin(t, "admin@paysplit.test", "new-admin-pass-99"); status != http.StatusOK {
		t.Errorf("new admin password status = %d, want 200; body = %s", status, body)
	}

	// Admin actions are audit-logged with request metadata and a redacted
	// diff: the new password never appears in the trail.
	deadline := time.Now().Add(2 * time.Second)
	var auditCount, metadataCount int
	for time.Now().Before(deadline) {
		if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_logs`).Scan(&auditCount); err != nil {
			t.Fatalf("count audit logs: %v", err)
		}
		if auditCount >= 4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if auditCount < 4 {
		t.Errorf("audit rows = %d, want login, profile, password, and route actions", auditCount)
	}
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM audit_logs WHERE request_id <> '' AND ip <> '' AND user_agent <> ''`).Scan(&metadataCount); err != nil {
		t.Fatalf("count audit metadata: %v", err)
	}
	if metadataCount == 0 {
		t.Error("no audit row carries request id, IP, and user agent")
	}
	var leaked int
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM audit_logs WHERE diff::text LIKE '%new-admin-pass-99%'`).Scan(&leaked); err != nil {
		t.Fatalf("check audit leak: %v", err)
	}
	if leaked != 0 {
		t.Error("audit diff contains the new password")
	}
}
