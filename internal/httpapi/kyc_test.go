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

type kycServer struct {
	*authServer
	verification *fake.Verification
	logs         *safeBuffer
}

func newKYCServer(t *testing.T) *kycServer {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	secret := "test-jwt-secret-that-is-long-enough"
	logs := &safeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	verification := fake.NewVerification()

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:               logger,
		Database:             pool,
		Pool:                 pool,
		ReadinessTimeout:     time.Second,
		VerificationProvider: verification,
		PaymentProvider:      fake.NewPayment(),
		JWTSecret:            secret,
	})
	if err != nil {
		t.Fatalf("httpapi.New() error = %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return &kycServer{
		authServer:   &authServer{url: server.URL, http: server.Client(), pool: pool, secret: secret},
		verification: verification,
		logs:         logs,
	}
}

// verifiedUser registers, verifies email, and returns an access token.
func (s *kycServer) verifiedUser(t *testing.T, email string) string {
	t.Helper()
	registerHelper(t, s.authServer, email)
	verifyHelper(t, s.authServer, email)
	access, _ := loginHelper(t, s.authServer, email)
	return access
}

type kycPayload struct {
	Status            string  `json:"status"`
	FailureReason     string  `json:"failure_reason"`
	Attempts          int     `json:"attempts"`
	ProviderReference *string `json:"provider_reference"`
}

func decodeKYC(t *testing.T, body []byte) kycPayload {
	t.Helper()
	var payload struct {
		KYC kycPayload `json:"kyc"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode kyc from %s: %v", body, err)
	}
	return payload.KYC
}

const startBody = `{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"c2VsZmll"}`

func TestKYCStartApprovedAndStatus(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")

	status, body := s.post(t, "/kyc/start", startBody, access)
	if status != http.StatusOK {
		t.Fatalf("start status = %d, want 200; body = %s", status, body)
	}
	state := decodeKYC(t, body)
	if state.Status != "approved" {
		t.Errorf("status = %q, want approved", state.Status)
	}

	status, body = s.get(t, "/kyc/status", access)
	if status != http.StatusOK {
		t.Fatalf("status endpoint = %d, want 200; body = %s", status, body)
	}
	state = decodeKYC(t, body)
	if state.Status != "approved" {
		t.Errorf("reported status = %q, want approved", state.Status)
	}
	if state.ProviderReference == nil || *state.ProviderReference == "" {
		t.Errorf("provider_reference = %v, want non-empty", state.ProviderReference)
	}
}

func TestKYCStatusDefaultsToNotStarted(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")

	status, body := s.get(t, "/kyc/status", access)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", status, body)
	}
	if got := decodeKYC(t, body).Status; got != "not_started" {
		t.Errorf("status = %q, want not_started", got)
	}
}

func TestKYCStartRequiresAuthentication(t *testing.T) {
	s := newKYCServer(t)
	status, _ := s.post(t, "/kyc/start", startBody, "")
	if status != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", status)
	}
}

func TestKYCStartRejectsUnknownIdentifier(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")

	status, body := s.post(t, "/kyc/start",
		`{"identifier_type":"passport","identifier":"12345678901","selfie_base64":"c2VsZmll"}`, access)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body = %s", status, body)
	}
}

func TestKYCStartMapsProviderUnavailable(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")
	s.verification.SetError(provider.ErrProviderUnavailable)

	status, body := s.post(t, "/kyc/start", startBody, access)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body = %s", status, body)
	}
	if !strings.Contains(string(body), "service_unavailable") {
		t.Errorf("body = %s, want service_unavailable code", body)
	}
}

func TestKYCStartTerminalRejectionConflicts(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")
	s.verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-reject",
		Status:            provider.VerificationRejected,
		Reason:            "identity not found",
	})

	status, body := s.post(t, "/kyc/start", startBody, access)
	if status != http.StatusOK {
		t.Fatalf("start status = %d, want 200; body = %s", status, body)
	}
	if got := decodeKYC(t, body); got.Status != "rejected" || got.FailureReason != "identity not found" {
		t.Errorf("kyc = %+v, want rejected/identity not found", got)
	}

	status, body = s.post(t, "/kyc/start", startBody, access)
	if status != http.StatusConflict {
		t.Fatalf("retry status = %d, want 409; body = %s", status, body)
	}
}

func TestKYCStatusReportsFailureReason(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")
	s.verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-action",
		Status:            provider.VerificationActionRequired,
		Reason:            "selfie unclear",
	})

	status, body := s.post(t, "/kyc/start", startBody, access)
	if status != http.StatusOK {
		t.Fatalf("start status = %d, want 200; body = %s", status, body)
	}
	status, body = s.get(t, "/kyc/status", access)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", status, body)
	}
	state := decodeKYC(t, body)
	if state.Status != "action_required" {
		t.Errorf("status = %q, want action_required", state.Status)
	}
	if state.FailureReason != "selfie unclear" {
		t.Errorf("failure_reason = %q, want selfie unclear", state.FailureReason)
	}
	if state.Attempts != 1 {
		t.Errorf("attempts = %d, want 1", state.Attempts)
	}
}

func TestKYCWebhookUpdatesPendingReview(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")
	s.verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-pending",
		Status:            provider.VerificationPendingReview,
	})

	status, body := s.post(t, "/kyc/start", startBody, access)
	if status != http.StatusOK {
		t.Fatalf("start status = %d, want 200; body = %s", status, body)
	}
	if got := decodeKYC(t, body); got.Status != "pending_review" {
		t.Fatalf("status = %q, want pending_review", got.Status)
	}

	event := `{"ProviderReference":"dojah-pending","Status":"approved","Reason":""}`
	status, body = s.post(t, "/webhooks/dojah", event, "")
	if status != http.StatusOK {
		t.Fatalf("webhook status = %d, want 200; body = %s", status, body)
	}

	status, body = s.get(t, "/kyc/status", access)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", status, body)
	}
	if got := decodeKYC(t, body); got.Status != "approved" {
		t.Errorf("status after webhook = %q, want approved", got.Status)
	}
}

func TestKYCWebhookIsIdempotent(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")
	s.verification.QueueResult(provider.VerificationResult{
		ProviderReference: "dojah-dup",
		Status:            provider.VerificationPendingReview,
	})
	if status, body := s.post(t, "/kyc/start", startBody, access); status != http.StatusOK {
		t.Fatalf("start status = %d; body = %s", status, body)
	}

	event := `{"ProviderReference":"dojah-dup","Status":"approved","Reason":""}`
	for i := 0; i < 2; i++ {
		status, body := s.post(t, "/webhooks/dojah", event, "")
		if status != http.StatusOK {
			t.Fatalf("webhook %d status = %d, want 200; body = %s", i+1, status, body)
		}
	}
	var count int
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM kyc_verifications WHERE provider_reference = 'dojah-dup'`).Scan(&count); err != nil {
		t.Fatalf("count verifications: %v", err)
	}
	if count != 1 {
		t.Errorf("verification rows = %d, want 1", count)
	}
}

func TestKYCWebhookRejectsBadSignature(t *testing.T) {
	s := newKYCServer(t)
	s.verification.SetWebhookSecret("dojah-shared-secret")

	event := `{"ProviderReference":"dojah-x","Status":"approved","Reason":""}`
	status, _ := s.post(t, "/webhooks/dojah", event, "")
	if status != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", status)
	}
}

func TestKYCWebhookUnknownReference(t *testing.T) {
	s := newKYCServer(t)
	event := `{"ProviderReference":"does-not-exist","Status":"approved","Reason":""}`
	status, body := s.post(t, "/webhooks/dojah", event, "")
	if status != http.StatusBadRequest {
		t.Errorf("status = %d, want 400; body = %s", status, body)
	}
}

func TestKYCSecretsAreNotPersistedOrLogged(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")
	if status, body := s.post(t, "/kyc/start", startBody, access); status != http.StatusOK {
		t.Fatalf("start status = %d; body = %s", status, body)
	}

	rows, err := s.pool.Query(t.Context(),
		`SELECT coalesce(identifier_masked,''), coalesce(identifier_hash,'') FROM kyc_verifications`)
	if err != nil {
		t.Fatalf("query verifications: %v", err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var masked, hash string
		if err := rows.Scan(&masked, &hash); err != nil {
			t.Fatalf("scan: %v", err)
		}
		seen++
		if strings.Contains(masked, "12345678901") {
			t.Errorf("masked identifier = %q, leaks the raw value", masked)
		}
		if len(hash) != 64 {
			t.Errorf("hash = %q, want 64 hex chars", hash)
		}
	}
	if seen == 0 {
		t.Fatal("no verification rows recorded")
	}

	logs := s.logs.String()
	for _, secret := range []string{"12345678901", "c2VsZmll"} {
		if strings.Contains(logs, secret) {
			t.Errorf("logs leak %q", secret)
		}
	}
}
