package httpapi_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

type authServer struct {
	url    string
	http   *http.Client
	pool   *pgxpool.Pool
	secret string
}

func newAuthServer(t *testing.T) *authServer {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	secret := "test-jwt-secret-that-is-long-enough"
	logs := &safeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:               logger,
		Database:             pool,
		Pool:                 pool,
		ReadinessTimeout:     time.Second,
		VerificationProvider: fake.NewVerification(),
		PaymentProvider:      fake.NewPayment(),
		JWTSecret:            secret,
		EncryptionKey:        make([]byte, 32),
	})
	if err != nil {
		t.Fatalf("httpapi.New() error = %v", err)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &authServer{url: server.URL, http: server.Client(), pool: pool, secret: secret}
}

func (s *authServer) do(t *testing.T, method, path, body, token string) (int, []byte) {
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
	response, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return response.StatusCode, responseBody
}

func (s *authServer) post(t *testing.T, path, body, token string) (int, []byte) {
	t.Helper()
	return s.do(t, http.MethodPost, path, body, token)
}

func (s *authServer) get(t *testing.T, path, token string) (int, []byte) {
	t.Helper()
	return s.do(t, http.MethodGet, path, "", token)
}

func (s *authServer) patch(t *testing.T, path, body, token string) (int, []byte) {
	t.Helper()
	return s.do(t, http.MethodPatch, path, body, token)
}

type authUser struct {
	ID            string  `json:"id"`
	FirstName     string  `json:"first_name"`
	LastName      string  `json:"last_name"`
	Email         string  `json:"email"`
	EmailVerified *string `json:"email_verified_at"`
}

func decodeUser(t *testing.T, body []byte) authUser {
	t.Helper()
	var payload struct {
		User authUser `json:"user"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode user from %s: %v", body, err)
	}
	return payload.User
}

func (s *authServer) verificationToken(t *testing.T, email string) string {
	t.Helper()
	var token string
	err := s.pool.QueryRow(t.Context(),
		`SELECT payload->>'token' FROM outbox WHERE type='email_verification' AND recipient=$1 ORDER BY created_at DESC LIMIT 1`,
		email).Scan(&token)
	if err != nil {
		t.Fatalf("read verification token from outbox: %v", err)
	}
	return token
}

func registerHelper(t *testing.T, s *authServer, email string) authUser {
	t.Helper()
	status, body := s.post(t, "/api/v1/auth/register",
		`{"first_name":"Ada","last_name":"Lovelace","email":"`+email+`","password":"correct-horse-12","confirm_password":"correct-horse-12"}`, "")
	if status != http.StatusCreated {
		t.Fatalf("register status = %d, want 201; body = %s", status, body)
	}
	return decodeUser(t, body)
}

func verifyHelper(t *testing.T, s *authServer, email string) {
	t.Helper()
	token := s.verificationToken(t, email)
	status, body := s.post(t, "/api/v1/auth/verify-email", `{"token":"`+token+`"}`, "")
	if status != http.StatusOK {
		t.Fatalf("verify status = %d, want 200; body = %s", status, body)
	}
}

func loginHelper(t *testing.T, s *authServer, email string) (access, refresh string) {
	t.Helper()
	status, body := s.post(t, "/api/v1/auth/login",
		`{"email":"`+email+`","password":"correct-horse-12"}`, "")
	if status != http.StatusOK {
		t.Fatalf("login status = %d, want 200; body = %s", status, body)
	}
	var payload struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode login from %s: %v", body, err)
	}
	if payload.AccessToken == "" || payload.RefreshToken == "" {
		t.Fatalf("login tokens empty; body = %s", body)
	}
	return payload.AccessToken, payload.RefreshToken
}

func TestRegisterVerifyAndResend(t *testing.T) {
	s := newAuthServer(t)

	user := registerHelper(t, s, "ada@example.com")
	if user.Email != "ada@example.com" {
		t.Errorf("email = %q, want ada@example.com", user.Email)
	}
	if user.EmailVerified != nil {
		t.Errorf("email_verified_at = %v, want nil before verification", user.EmailVerified)
	}

	// Duplicate registration is a conflict.
	status, body := s.post(t, "/api/v1/auth/register",
		`{"first_name":"Ada","last_name":"Other","email":"ADA@example.com","password":"correct-horse-34","confirm_password":"correct-horse-34"}`, "")
	if status != http.StatusConflict {
		t.Errorf("duplicate register status = %d, want 409; body = %s", status, body)
	}

	// Bad input is a validation error.
	for _, bad := range []string{
		`{"first_name":"","last_name":"Lovelace","email":"ada2@example.com","password":"correct-horse-12","confirm_password":"correct-horse-12"}`,
		`{"first_name":"Ada","last_name":"Lovelace","email":"not-an-email","password":"correct-horse-12","confirm_password":"correct-horse-12"}`,
		`{"first_name":"Ada","last_name":"Lovelace","email":"ada2@example.com","password":"short-1","confirm_password":"short-1"}`,
		`{"first_name":"Ada","last_name":"Lovelace","email":"ada2@example.com","password":"correct-horse-12","confirm_password":"different-horse-34"}`,
	} {
		status, body := s.post(t, "/api/v1/auth/register", bad, "")
		if status != http.StatusUnprocessableEntity {
			t.Errorf("bad register status = %d, want 422; body = %s", status, body)
		}
	}

	// Verify with the outbox token.
	verifyHelper(t, s, "ada@example.com")

	// Reusing the token fails.
	status, body = s.post(t, "/api/v1/auth/verify-email", `{"token":"`+s.verificationToken(t, "ada@example.com")+`"}`, "")
	if status != http.StatusBadRequest {
		t.Errorf("reused token status = %d, want 400; body = %s", status, body)
	}
}

func TestResendExpiresOldToken(t *testing.T) {
	s := newAuthServer(t)
	registerHelper(t, s, "grace@example.com")
	first := s.verificationToken(t, "grace@example.com")

	status, _ := s.post(t, "/api/v1/auth/resend-verification", `{"email":"grace@example.com"}`, "")
	if status != http.StatusAccepted {
		t.Fatalf("resend status = %d, want 202", status)
	}
	second := s.verificationToken(t, "grace@example.com")
	if second == first {
		t.Fatal("resend returned the same token; want a fresh one")
	}

	status, body := s.post(t, "/api/v1/auth/verify-email", `{"token":"`+first+`"}`, "")
	if status == http.StatusOK {
		t.Errorf("old token after resend still verifies; body = %s", body)
	}
	status, body = s.post(t, "/api/v1/auth/verify-email", `{"token":"`+second+`"}`, "")
	if status != http.StatusOK {
		t.Errorf("new token verify status = %d, want 200; body = %s", status, body)
	}
}

func TestLoginRefreshLogout(t *testing.T) {
	s := newAuthServer(t)
	registerHelper(t, s, "ada@example.com")
	verifyHelper(t, s, "ada@example.com")

	// Wrong password is unauthorized.
	status, _ := s.post(t, "/api/v1/auth/login", `{"email":"ada@example.com","password":"wrong-password-99"}`, "")
	if status != http.StatusUnauthorized {
		t.Errorf("bad login status = %d, want 401", status)
	}

	access, refresh := loginHelper(t, s, "ada@example.com")

	// Refresh rotates.
	status, body := s.post(t, "/api/v1/auth/refresh", `{"refresh_token":"`+refresh+`"}`, "")
	if status != http.StatusOK {
		t.Fatalf("refresh status = %d, want 200; body = %s", status, body)
	}
	var rotated struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(body, &rotated); err != nil {
		t.Fatalf("decode refresh from %s: %v", body, err)
	}
	if rotated.RefreshToken == refresh {
		t.Error("refresh returned the same token; want rotation")
	}

	// Replaying the old refresh token is rejected and kills the session.
	status, body = s.post(t, "/api/v1/auth/refresh", `{"refresh_token":"`+refresh+`"}`, "")
	if status != http.StatusUnauthorized {
		t.Errorf("replayed refresh status = %d, want 401; body = %s", status, body)
	}
	var alertCount int
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM security_alerts WHERE type='refresh_token_reuse'`).Scan(&alertCount); err != nil {
		t.Fatalf("count alerts: %v", err)
	}
	if alertCount != 1 {
		t.Errorf("security alerts = %d, want 1", alertCount)
	}

	// The rotated token no longer works either: the session was revoked.
	status, _ = s.post(t, "/api/v1/auth/refresh", `{"refresh_token":"`+rotated.RefreshToken+`"}`, "")
	if status != http.StatusUnauthorized {
		t.Errorf("refresh after revocation status = %d, want 401", status)
	}

	// Logout revokes the session; the access token stops working.
	_, freshRefresh := loginHelper(t, s, "ada@example.com")
	status, body = s.post(t, "/api/v1/auth/refresh", `{"refresh_token":"`+freshRefresh+`"}`, "")
	if status != http.StatusOK {
		t.Fatalf("refresh status = %d, want 200; body = %s", status, body)
	}
	var fresh struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &fresh); err != nil {
		t.Fatalf("decode refresh: %v", err)
	}
	_ = access
	status, _ = s.post(t, "/api/v1/auth/logout", "", fresh.AccessToken)
	if status != http.StatusNoContent {
		t.Errorf("logout status = %d, want 204", status)
	}
	status, _ = s.get(t, "/api/v1/me", fresh.AccessToken)
	if status != http.StatusUnauthorized {
		t.Errorf("GET /me after logout status = %d, want 401", status)
	}
}

func TestProtectedRoutesRequireBearerToken(t *testing.T) {
	s := newAuthServer(t)
	registerHelper(t, s, "ada@example.com")
	verifyHelper(t, s, "ada@example.com")
	access, _ := loginHelper(t, s, "ada@example.com")

	status, _ := s.get(t, "/api/v1/me", "")
	if status != http.StatusUnauthorized {
		t.Errorf("GET /me without token status = %d, want 401", status)
	}
	status, _ = s.get(t, "/api/v1/me", "bogus-token")
	if status != http.StatusUnauthorized {
		t.Errorf("GET /me with bogus token status = %d, want 401", status)
	}

	status, body := s.get(t, "/api/v1/me", access)
	if status != http.StatusOK {
		t.Fatalf("GET /me status = %d, want 200; body = %s", status, body)
	}
	user := decodeUser(t, body)
	if user.Email != "ada@example.com" {
		t.Errorf("GET /me email = %q, want ada@example.com", user.Email)
	}

	status, body = s.patch(t, "/api/v1/me", `{"first_name":"Augusta","last_name":"King"}`, access)
	if status != http.StatusOK {
		t.Fatalf("PATCH /me status = %d, want 200; body = %s", status, body)
	}
	if got := decodeUser(t, body); got.FirstName != "Augusta" || got.LastName != "King" {
		t.Errorf("PATCH /me = %+v, want Augusta King", got)
	}

	// Another user only ever sees their own profile.
	registerHelper(t, s, "other@example.com")
	verifyHelper(t, s, "other@example.com")
	otherAccess, _ := loginHelper(t, s, "other@example.com")
	status, body = s.get(t, "/api/v1/me", otherAccess)
	if status != http.StatusOK {
		t.Fatalf("GET /me (other) status = %d, want 200; body = %s", status, body)
	}
	if got := decodeUser(t, body); got.Email != "other@example.com" {
		t.Errorf("GET /me (other) email = %q, want other@example.com", got.Email)
	}
}

func TestAuthRateLimits(t *testing.T) {
	s := newAuthServer(t)

	var limited bool
	for i := 0; i < 60; i++ {
		status, _ := s.post(t, "/api/v1/auth/login",
			`{"email":"nobody@example.com","password":"wrong-password-99"}`, "")
		if status == http.StatusTooManyRequests {
			limited = true
			break
		}
		if status != http.StatusUnauthorized {
			t.Fatalf("login attempt %d status = %d, want 401 or 429", i, status)
		}
	}
	if !limited {
		t.Error("60 rapid login attempts never hit 429; want rate limiting")
	}
}

func TestForgotResetChangeExportFlow(t *testing.T) {
	s := newAuthServer(t)
	registerHelper(t, s, "ada@example.com")
	verifyHelper(t, s, "ada@example.com")

	// Unknown email: same 202, no outbox row.
	status, _ := s.post(t, "/api/v1/auth/forgot-password", `{"email":"nobody@example.com"}`, "")
	if status != http.StatusAccepted {
		t.Fatalf("forgot (unknown) status = %d, want 202", status)
	}
	var unknownCount int
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM outbox WHERE type='password_reset' AND recipient='nobody@example.com'`).Scan(&unknownCount); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if unknownCount != 0 {
		t.Errorf("outbox rows for unknown email = %d, want 0", unknownCount)
	}

	// Known email: 202 and one outbox row.
	status, _ = s.post(t, "/api/v1/auth/forgot-password", `{"email":"ada@example.com"}`, "")
	if status != http.StatusAccepted {
		t.Fatalf("forgot status = %d, want 202", status)
	}
	var token string
	if err := s.pool.QueryRow(t.Context(),
		`SELECT payload->>'token' FROM outbox WHERE type='password_reset' AND recipient='ada@example.com' ORDER BY created_at DESC LIMIT 1`).Scan(&token); err != nil {
		t.Fatalf("read reset token: %v", err)
	}

	// Reset with mismatched confirmation is rejected.
	status, _ = s.post(t, "/api/v1/auth/reset-password",
		`{"token":"`+token+`","password":"new-password-99","confirm_password":"other-pass-11"}`, "")
	if status != http.StatusUnprocessableEntity {
		t.Errorf("mismatched reset status = %d, want 422", status)
	}

	// Reset works; old password dies; token is single-use.
	access, _ := loginHelper(t, s, "ada@example.com")
	status, body := s.post(t, "/api/v1/auth/reset-password",
		`{"token":"`+token+`","password":"new-password-99","confirm_password":"new-password-99"}`, "")
	if status != http.StatusOK {
		t.Fatalf("reset status = %d, want 200; body = %s", status, body)
	}
	status, _ = s.post(t, "/api/v1/auth/login", `{"email":"ada@example.com","password":"correct-horse-12"}`, "")
	if status != http.StatusUnauthorized {
		t.Errorf("login with old password status = %d, want 401", status)
	}
	status, _ = s.get(t, "/api/v1/me", access)
	if status != http.StatusUnauthorized {
		t.Errorf("GET /me with pre-reset token status = %d, want 401 (sessions revoked)", status)
	}
	status, _ = s.post(t, "/api/v1/auth/reset-password",
		`{"token":"`+token+`","password":"another-pass-11","confirm_password":"another-pass-11"}`, "")
	if status == http.StatusOK {
		t.Error("reused reset token still works; want rejection")
	}

	// Authenticated change requires current password and revokes others.
	status, body = s.post(t, "/api/v1/auth/login",
		`{"email":"ada@example.com","password":"new-password-99"}`, "")
	if status != http.StatusOK {
		t.Fatalf("login with new password status = %d, want 200; body = %s", status, body)
	}
	var fresh struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &fresh); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	access = fresh.AccessToken
	status, _ = s.post(t, "/api/v1/auth/password",
		`{"current_password":"wrong-password-99","password":"third-pass-33","confirm_password":"third-pass-33"}`, access)
	if status != http.StatusUnauthorized {
		t.Errorf("change with wrong current status = %d, want 401", status)
	}
	status, _ = s.post(t, "/api/v1/auth/password",
		`{"current_password":"new-password-99","password":"third-pass-33","confirm_password":"third-pass-33"}`, access)
	if status != http.StatusOK {
		t.Fatalf("change status = %d, want 200", status)
	}

	// Export returns profile JSON without secrets.
	status, body = s.post(t, "/api/v1/me/export", "", access)
	if status != http.StatusOK {
		t.Fatalf("export status = %d, want 200; body = %s", status, body)
	}
	var exported struct {
		User map[string]any `json:"user"`
	}
	if err := json.Unmarshal(body, &exported); err != nil {
		t.Fatalf("decode export: %v", err)
	}
	for _, key := range []string{"password_hash", "password", "token", "secret", "bvn", "nin", "account_number"} {
		if _, ok := exported.User[key]; ok {
			t.Errorf("export contains %q; want secrets excluded", key)
		}
	}
	if exported.User["email"] != "ada@example.com" {
		t.Errorf("export email = %v, want ada@example.com", exported.User["email"])
	}

	// New-login notification exists.
	var notifCount int
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE type='security_alert'`).Scan(&notifCount); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if notifCount < 1 {
		t.Error("security_alert notifications = 0, want at least 1")
	}
}

func TestRecoveryRateLimits(t *testing.T) {
	s := newAuthServer(t)

	var limited bool
	for i := 0; i < 60; i++ {
		status, _ := s.post(t, "/api/v1/auth/forgot-password", `{"email":"nobody@example.com"}`, "")
		if status == http.StatusTooManyRequests {
			limited = true
			break
		}
		if status != http.StatusAccepted {
			t.Fatalf("forgot attempt %d status = %d, want 202 or 429", i, status)
		}
	}
	if !limited {
		t.Error("60 rapid forgot-password attempts never hit 429; want rate limiting")
	}
}
