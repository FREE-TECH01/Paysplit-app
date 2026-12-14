package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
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

const paymentWebhookSecret = "paystack-shared-secret"

func newSalaryServer(t *testing.T) *salaryServer {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	secret := "test-jwt-secret-that-is-long-enough"
	logs := &safeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	payment := fake.NewPayment()
	payment.SetWebhookSecret(paymentWebhookSecret)
	verification := fake.NewVerification()

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:                  logger,
		Database:                pool,
		Pool:                    pool,
		ReadinessTimeout:        time.Second,
		VerificationProvider:    verification,
		PaymentProvider:         payment,
		JWTSecret:               secret,
		EncryptionKey:           make([]byte, 32),
		PaymentWebhookSecretSet: true,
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
		{http.MethodGet, "/api/v1/salary-account"},
		{http.MethodPost, "/api/v1/salary-account/provision"},
		{http.MethodGet, "/api/v1/salary-account/balance"},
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
	status, _ := s.get(t, "/api/v1/salary-account", "")
	if status != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", status)
	}
}

func TestVerifiedUserProvisionsSalaryAccount(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	status, body := s.post(t, "/api/v1/salary-account/provision", "{}", access)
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

	status, body = s.get(t, "/api/v1/salary-account", access)
	if status != http.StatusOK {
		t.Fatalf("get status = %d, want 200; body = %s", status, body)
	}

	status, body = s.get(t, "/api/v1/salary-account/balance", access)
	if status != http.StatusOK {
		t.Fatalf("balance status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"currency":"NGN"`) || !strings.Contains(string(body), `"amount_minor":0`) {
		t.Errorf("balance = %s, want zero NGN", body)
	}

	// A second provision is rejected because the account is active.
	status, body = s.post(t, "/api/v1/salary-account/provision", "{}", access)
	if status != http.StatusConflict {
		t.Errorf("repeat provision status = %d, want 409; body = %s", status, body)
	}
}

func TestSalaryAccountExpectedDateEndpoint(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	if status, body := s.post(t, "/api/v1/salary-account/provision", "{}", access); status != http.StatusOK {
		t.Fatalf("provision status = %d; body = %s", status, body)
	}

	status, body := s.patch(t, "/api/v1/salary-account/expected-date", `{"day":40}`, access)
	if status != http.StatusUnprocessableEntity {
		t.Errorf("day 40 status = %d, want 422; body = %s", status, body)
	}

	status, body = s.patch(t, "/api/v1/salary-account/expected-date", `{"day":3}`, access)
	if status != http.StatusOK {
		t.Fatalf("day 3 status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"expected_salary_day":3`) {
		t.Errorf("body = %s, want expected_salary_day 3", body)
	}

	status, body = s.get(t, "/api/v1/salary-account", access)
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

	if status, body := s.post(t, "/api/v1/salary-account/provision", "{}", access); status != http.StatusServiceUnavailable {
		t.Fatalf("failed provision status = %d, want 503; body = %s", status, body)
	}

	status, body := s.get(t, "/api/v1/salary-account", access)
	if status != http.StatusOK {
		t.Fatalf("get status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"status":"failed"`) {
		t.Errorf("body = %s, want failed status", body)
	}

	s.payment.SetProvisionError(nil)
	status, body = s.post(t, "/api/v1/salary-account/provision", "{}", access)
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
	if status, _ := s.get(t, "/api/v1/salary-account", access); status != http.StatusForbidden {
		t.Errorf("unverified GET status = %d, want 403", status)
	}

	// Approving KYC provisions the Salary Account without a POST.
	access = s.verifiedKYCAccess(t, "grace@example.com")
	status, body := s.get(t, "/api/v1/salary-account", access)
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
	status, body := s.patch(t, "/api/v1/salary-account/expected-date", `{"day":5}`, access)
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
	status, body := s.post(t, "/api/v1/kyc/start",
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

// TestKYCApprovalSurfacesProvisioningFailure proves a Salary Account provisioning
// failure triggered by KYC approval is returned to the user instead of being
// swallowed, and that the KYC status exposes the signal so the user can retry.
func TestKYCApprovalSurfacesProvisioningFailure(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")

	// Provisioning fails: the payment provider is unavailable.
	s.payment.SetProvisionError(provider.ErrProviderUnavailable)

	// KYC approval triggers provisioning, so the failure surfaces here instead
	// of being silently logged.
	status, body := s.post(t, "/api/v1/kyc/start",
		`{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"c2VsZmll"}`, access)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("kyc start status = %d, want 503; body = %s", status, body)
	}
	if !strings.Contains(string(body), "provider_unavailable") {
		t.Errorf("body = %s, want a provider_unavailable error", body)
	}

	// The KYC state is approved, but the salary account provisioning failed:
	// the status endpoint exposes the signal.
	status, body = s.get(t, "/api/v1/kyc/status", access)
	if status != http.StatusOK {
		t.Fatalf("kyc status = %d, want 200; body = %s", status, body)
	}
	var payload struct {
		KYC struct {
			Status                          string `json:"status"`
			SalaryAccountProvisioningFailed bool   `json:"salary_account_provisioning_failed"`
		} `json:"kyc"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode kyc status: %v", err)
	}
	if payload.KYC.Status != "approved" {
		t.Errorf("kyc status = %q, want approved", payload.KYC.Status)
	}
	if !payload.KYC.SalaryAccountProvisioningFailed {
		t.Error("salary_account_provisioning_failed = false, want true")
	}

	// The user can retry provisioning once the provider recovers.
	s.payment.SetProvisionError(nil)
	status, _ = s.post(t, "/api/v1/salary-account/provision", "{}", access)
	if status != http.StatusOK {
		t.Fatalf("retry provision status = %d, want 200; body = %s", status, body)
	}
}

func (s *salaryServer) postWebhook(t *testing.T, path, body, signature string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new webhook request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set(fake.WebhookSignatureHeader, signature)
	}
	response, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("post %s: %v", path, err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s body: %v", path, err)
	}
	return response.StatusCode, responseBody
}

func TestPaystackWebhookCreditsSalaryAndRejectsBadSignature(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")
	if status, body := s.post(t, "/api/v1/kyc/start",
		`{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"c2VsZmll"}`, access); status != http.StatusOK {
		t.Fatalf("kyc status = %d; body = %s", status, body)
	}

	body := fmt.Sprintf(
		`{"EventID":"evt-1","Type":"charge.success","Reference":"ps-chk-1","AmountMinor":25000000,"Currency":"NGN","Destination":%q,"OccurredAt":"2026-03-12T09:00:00Z"}`,
		accountNumber(t, s, "ada@example.com"))

	status, resp := s.postWebhook(t, "/api/v1/webhooks/paystack", body, "")
	if status != http.StatusUnauthorized {
		t.Errorf("unsigned status = %d, want 401; body = %s", status, resp)
	}

	status, resp = s.postWebhook(t, "/api/v1/webhooks/paystack", body, paymentWebhookSecret)
	if status/100 != 2 {
		t.Fatalf("signed status = %d, want 2xx; body = %s", status, resp)
	}

	balance, err := ledger.NewStore(s.pool).Balance(t.Context(), salaryAccountKey(t, s, "ada@example.com"))
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	// 250,000 naira is 25,000,000 kobo.
	if balance != 25_000_000 {
		t.Errorf("balance = %d, want 25000000", balance)
	}

	// A replayed delivery is acknowledged without crediting twice.
	status, resp = s.postWebhook(t, "/api/v1/webhooks/paystack", body, paymentWebhookSecret)
	if status/100 != 2 {
		t.Errorf("replay status = %d, want 2xx; body = %s", status, resp)
	}
	var payments int
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM salary_payments`).Scan(&payments); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if payments != 1 {
		t.Errorf("salary payments = %d, want 1", payments)
	}
}

func TestPaystackWebhookIgnoresOtherEventTypes(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")
	if status, body := s.post(t, "/api/v1/kyc/start",
		`{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"c2VsZmll"}`, access); status != http.StatusOK {
		t.Fatalf("kyc status = %d; body = %s", status, body)
	}

	// The event carries a real destination and amount, so if the event-type guard
	// were removed this would credit the salary rather than fail to.
	body := fmt.Sprintf(
		`{"EventID":"evt-2","Type":"transfer.success","Reference":"ps-tr-1","AmountMinor":50000000,"Currency":"NGN","Destination":%q,"OccurredAt":"2026-03-12T09:00:00Z"}`,
		accountNumber(t, s, "ada@example.com"))
	status, resp := s.postWebhook(t, "/api/v1/webhooks/paystack", body, paymentWebhookSecret)
	if status/100 != 2 {
		t.Fatalf("status = %d, want 2xx; body = %s", status, resp)
	}
	var payments int
	if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM salary_payments`).Scan(&payments); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if payments != 0 {
		t.Errorf("salary payments = %d, want 0 for an event type that is not a salary receipt", payments)
	}
	var userID string
	if err := s.pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = 'ada@example.com'`).Scan(&userID); err != nil {
		t.Fatalf("find user: %v", err)
	}
	balance, err := ledger.NewStore(s.pool).Balance(t.Context(), "SALARY_ACCOUNT:"+userID)
	if err != nil {
		t.Fatalf("ledger Balance() error = %v", err)
	}
	if balance != 0 {
		t.Errorf("balance = %d, want 0 for an event type that is not a salary receipt", balance)
	}
}

// accountNumber reads the account number issued to a user, which is the
// destination a provider credit would carry.
func accountNumber(t *testing.T, s *salaryServer, email string) string {
	t.Helper()
	var number string
	if err := s.pool.QueryRow(t.Context(),
		`SELECT sa.account_number FROM salary_accounts sa JOIN users u ON u.id = sa.user_id WHERE u.email = $1`,
		email).Scan(&number); err != nil {
		t.Fatalf("read account number: %v", err)
	}
	if number == "" {
		t.Fatal("user has no salary account number")
	}
	return number
}

func salaryAccountKey(t *testing.T, s *salaryServer, email string) string {
	t.Helper()
	var userID string
	if err := s.pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = $1`, email).Scan(&userID); err != nil {
		t.Fatalf("find user: %v", err)
	}
	return "SALARY_ACCOUNT:" + userID
}

func TestSalaryAccountBalanceComesFromTheLedger(t *testing.T) {
	s := newSalaryServer(t)
	access := s.registeredUser(t, "ada@example.com")
	if status, body := s.post(t, "/api/v1/kyc/start",
		`{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"c2VsZmll"}`, access); status != http.StatusOK {
		t.Fatalf("kyc status = %d; body = %s", status, body)
	}

	// A brand-new account reports a zero balance.
	status, body := s.get(t, "/api/v1/salary-account/balance", access)
	if status != http.StatusOK {
		t.Fatalf("balance status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"amount_minor":0`) || !strings.Contains(string(body), `"currency":"NGN"`) {
		t.Fatalf("balance = %s, want zero NGN", body)
	}

	// A salary credit is visible in the balance because it is derived from
	// postings, not a mutable column.
	event := fmt.Sprintf(
		`{"EventID":"evt-balance","Type":"charge.success","Reference":"ps-chk-balance","AmountMinor":50000000,"Currency":"NGN","Destination":%q,"OccurredAt":"2026-05-02T09:00:00Z"}`,
		accountNumber(t, s, "ada@example.com"))
	if status, resp := s.postWebhook(t, "/api/v1/webhooks/paystack", event, paymentWebhookSecret); status/100 != 2 {
		t.Fatalf("webhook status = %d; body = %s", status, resp)
	}

	status, body = s.get(t, "/api/v1/salary-account/balance", access)
	if status != http.StatusOK {
		t.Fatalf("balance status = %d, want 200; body = %s", status, body)
	}
	if !strings.Contains(string(body), `"amount_minor":50000000`) {
		t.Errorf("balance = %s, want 50000000 derived from the ledger", body)
	}
}
