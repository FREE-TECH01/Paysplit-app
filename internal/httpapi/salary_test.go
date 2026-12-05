package httpapi_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

type salaryServer struct {
	*authServer
	payment      *fake.Payment
	verification *fake.Verification
	logs         *safeBuffer
}

func newSalaryServer(t *testing.T) *salaryServer {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	secret := "test-jwt-secret-that-is-long-enough"
	logs := &safeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	payment := fake.NewPayment()
	verification := fake.NewVerification()

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:               logger,
		Database:             pool,
		Pool:                 pool,
		ReadinessTimeout:     time.Second,
		VerificationProvider: verification,
		PaymentProvider:      payment,
		JWTSecret:            secret,
	})
	if err != nil {
		t.Fatalf("httpapi.New() error = %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return &salaryServer{
		authServer:   &authServer{url: server.URL, http: server.Client(), pool: pool, secret: secret},
		payment:      payment,
		verification: verification,
		logs:         logs,
	}
}

// registeredUser registers, verifies email, and returns an access token.
func (s *salaryServer) registeredUser(t *testing.T, email string) string {
	t.Helper()
	registerHelper(t, s.authServer, email)
	verifyHelper(t, s.authServer, email)
	access, _ := loginHelper(t, s.authServer, email)
	return access
}

// verifiedKYCAccess registers, verifies email, approves KYC, and returns a token.
func (s *salaryServer) verifiedKYCAccess(t *testing.T, email string) string {
	t.Helper()
	registerHelper(t, s.authServer, email)
	verifyHelper(t, s.authServer, email)
	access, _ := loginHelper(t, s.authServer, email)

	rows, err := s.pool.Query(t.Context(),
		`INSERT INTO kyc_states (user_id, status, failure_reason)
		 SELECT id, 'approved', '' FROM users WHERE email = $1
		 ON CONFLICT (user_id) DO UPDATE SET status = 'approved' RETURNING user_id`, email)
	if err != nil {
		t.Fatalf("approve kyc: %v", err)
	}
	defer rows.Close()
	return access
}

func TestSalaryAccountRequiresKYC(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")

	for _, probe := range []struct{ method, path string }{
		{http.MethodGet, "/salary-account"},
		{http.MethodPost, "/salary-account/provision"},
		{http.MethodGet, "/salary-account/balance"},
	} {
		var status int
		var body []byte
		if probe.method == http.MethodPost {
			status, body = s.post(t, probe.path, "{}", access)
		} else {
			status, body = s.get(t, probe.path, access)
		}
		if status != http.StatusForbidden {
			t.Errorf("%s %s status = %d, want 403; body = %s", probe.method, probe.path, status, body)
		}
		if !strings.Contains(string(body), "kyc_required") {
			t.Errorf("%s %s body = %s, want kyc_required code", probe.method, probe.path, body)
		}
	}

	if s.payment.ProvisionCalls() != 0 {
		t.Errorf("provider calls = %d, want 0 for an unverified user", s.payment.ProvisionCalls())
	}
}

func TestSalaryAccountRequiresAuthentication(t *testing.T) {
	s := newSalaryServer(t)
	status, _ := s.get(t, "/salary-account", "")
	if status != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", status)
	}
}

func TestVerifiedUserProvisionsSalaryAccount(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	status, body := s.post(t, "/salary-account/provision", "{}", access)
	if status != http.StatusOK {
		t.Fatalf("provision status = %d, want 200; body = %s", status, body)
	}
	var payload struct {
		SalaryAccount struct {
			AccountNumber string `json:"account_number"`
			AccountName   string `json:"account_name"`
			BankName      string `json:"bank_name"`
			Status        string `json:"status"`
			ExpectedDay   *int   `json:"expected_salary_day"`
		} `json:"salary_account"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode from %s: %v", body, err)
	}
	if payload.SalaryAccount.Status != "active" {
		t.Errorf("status = %q, want active", payload.SalaryAccount.Status)
	}
	if payload.SalaryAccount.AccountNumber == "" || payload.SalaryAccount.BankName == "" {
		t.Errorf("account = %+v, want number and bank", payload.SalaryAccount)
	}
	if payload.SalaryAccount.ExpectedDay != nil {
		t.Errorf("expected salary day = %v, want null before it is set", payload.SalaryAccount.ExpectedDay)
	}

	status, body = s.get(t, "/salary-account", access)
	if status != http.StatusOK {
		t.Fatalf("get status = %d, want 200; body = %s", status, body)
	}

	status, body = s.get(t, "/salary-account/balance", access)
	if status != http.StatusOK {
		t.Fatalf("balance status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"currency":"NGN"`) || !strings.Contains(string(body), `"amount_minor":0`) {
		t.Errorf("balance = %s, want zero NGN", body)
	}

	// A second provision is rejected because the account is active.
	status, body = s.post(t, "/salary-account/provision", "{}", access)
	if status != http.StatusConflict {
		t.Errorf("repeat provision status = %d, want 409; body = %s", status, body)
	}
}

func TestSalaryAccountExpectedDateEndpoint(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	if status, body := s.post(t, "/salary-account/provision", "{}", access); status != http.StatusOK {
		t.Fatalf("provision status = %d; body = %s", status, body)
	}

	status, body := s.patch(t, "/salary-account/expected-date", `{"day":40}`, access)
	if status != http.StatusUnprocessableEntity {
		t.Errorf("day 40 status = %d, want 422; body = %s", status, body)
	}

	status, body = s.patch(t, "/salary-account/expected-date", `{"day":3}`, access)
	if status != http.StatusOK {
		t.Fatalf("day 3 status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"expected_salary_day":3`) {
		t.Errorf("body = %s, want expected_salary_day 3", body)
	}

	status, body = s.get(t, "/salary-account", access)
	if status != http.StatusOK {
		t.Fatalf("get status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"expected_salary_day":3`) {
		t.Errorf("body = %s, want expected_salary_day 3 persisted", body)
	}
}

func TestSalaryAccountProvisionRetriesFailedAccount(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	s.payment.SetProvisionError(provider.ErrProviderUnavailable)

	if status, body := s.post(t, "/salary-account/provision", "{}", access); status != http.StatusServiceUnavailable {
		t.Fatalf("failed provision status = %d, want 503; body = %s", status, body)
	}

	status, body := s.get(t, "/salary-account", access)
	if status != http.StatusOK {
		t.Fatalf("get status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"status":"failed"`) {
		t.Errorf("body = %s, want failed status", body)
	}

	s.payment.SetProvisionError(nil)
	status, body = s.post(t, "/salary-account/provision", "{}", access)
	if status != http.StatusOK {
		t.Fatalf("retry status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"status":"active"`) {
		t.Errorf("body = %s, want active after retry", body)
	}
}

func TestVerifiedUserIsProvisionedWithoutAsking(t *testing.T) {
	s := newSalaryServer(t)

	// Registration and email verification alone must not provision.
	access := s.registeredUser(t, "ada@example.com")
	if status, _ := s.get(t, "/salary-account", access); status != http.StatusForbidden {
		t.Errorf("unverified GET status = %d, want 403", status)
	}

	// Approving KYC provisions the Salary Account without a POST.
	access = s.verifiedKYCAccess(t, "grace@example.com")
	status, body := s.get(t, "/salary-account", access)
	if status != http.StatusOK {
		t.Fatalf("get status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"status":"active"`) {
		t.Errorf("body = %s, want an active account provisioned automatically", body)
	}

	// The account number is never written to the logs.
	if strings.Contains(s.logs.String(), mustAccountNumber(t, s, "grace@example.com")) {
		t.Error("logs leak the salary account number")
	}
}

func mustAccountNumber(t *testing.T, s *salaryServer, email string) string {
	t.Helper()
	var number string
	if err := s.pool.QueryRow(t.Context(),
		`SELECT account_number FROM salary_accounts sa JOIN users u ON u.id = sa.user_id WHERE u.email = $1`,
		email).Scan(&number); err != nil {
		t.Fatalf("read account number: %v", err)
	}
	return number
}

func TestSalaryAccountGateCoversExpectedDate(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")
	status, body := s.patch(t, "/salary-account/expected-date", `{"day":5}`, access)
	if status != http.StatusForbidden {
		t.Errorf("status = %d, want 403; body = %s", status, body)
	}
	if !strings.Contains(string(body), "kyc_required") {
		t.Errorf("body = %s, want kyc_required", body)
	}
}

func TestKYCApprovalProvisionsSalaryAccount(t *testing.T) {
	s := newSalaryServer(t)
	registerHelper(t, s.authServer, "ada@example.com")
	verifyHelper(t, s.authServer, "ada@example.com")
	access, _ := loginHelper(t, s.authServer, "ada@example.com")

	// The fake provider approves on the first attempt, which unlocks the account.
	status, body := s.post(t, "/kyc/start",
		`{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"c2VsZmll"}`, access)
	if status != http.StatusOK {
		t.Fatalf("kyc status = %d, want 200; body = %s", status, body)
	}

	// The Salary Account exists without the user ever requesting one.
	var accountNumber string
	err := s.pool.QueryRow(t.Context(), `
		SELECT sa.account_number FROM salary_accounts sa
		JOIN users u ON u.id = sa.user_id
		WHERE u.email = 'ada@example.com' AND sa.status = 'active'`).Scan(&accountNumber)
	if err != nil {
		t.Fatalf("no active Salary Account after KYC approval: %v", err)
	}
	if accountNumber == "" {
		t.Error("active Salary Account has an empty account number")
	}
}
