package httpapi_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

const webhookSecret = "dojah-shared-secret"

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

	verification.SetWebhookSecret(webhookSecret)

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:               logger,
		Database:             pool,
		Pool:                 pool,
		ReadinessTimeout:     time.Second,
		VerificationProvider: verification,
		PaymentProvider:      fake.NewPayment(),
		JWTSecret:            secret,
		EncryptionKey:        make([]byte, 32),
		WebhookSecretSet:     true,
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
	Status        string `json:"status"`
	FailureReason string `json:"failure_reason"`
	Attempts      int    `json:"attempts"`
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

// postWebhook posts a provider callback signed with the fake signature header.
func (s *kycServer) postWebhook(t *testing.T, body, signature string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.url+"/api/v1/webhooks/dojah", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new webhook request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set(fake.WebhookSignatureHeader, signature)
	}
	response, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("post webhook: %v", err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read webhook body: %v", err)
	}
	return response.StatusCode, responseBody
}

const startBody = `{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"c2VsZmll"}`

// approvedWebhookEvent is a callback that approves and carries the evidence the
// approval rests on.
func approvedWebhookEvent(reference string) string {
	return `{"ProviderReference":"` + reference + `","Status":"approved","IdentityFound":true,"MatchScore":100}`
}

// A callback is the path a real Dojah integration resolves on, so the approval
// rule has to bite there too: an event that approves without saying it found an
// identity and how well the selfie matched must leave the User unverified, or
// the eligibility gate is bypassed by posting to the webhook route.
func TestKYCWebhookApprovalNeedsEvidence(t *testing.T) {
	for name, event := range map[string]string{
		"no evidence at all":         `{"ProviderReference":"dojah-unevidenced","Status":"approved"}`,
		"identity not found":         `{"ProviderReference":"dojah-unevidenced","Status":"approved","IdentityFound":false,"MatchScore":100}`,
		"selfie below the threshold": `{"ProviderReference":"dojah-unevidenced","Status":"approved","IdentityFound":true,"MatchScore":10}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newKYCServer(t)
			access := s.verifiedUser(t, "ada@example.com")
			s.verification.QueueResult(provider.VerificationResult{
				ProviderReference: "dojah-unevidenced",
				Status:            provider.VerificationPendingReview,
			})
			if status, body := s.post(t, "/api/v1/kyc/start", startBody, access); status != http.StatusOK {
				t.Fatalf("start status = %d, want 200; body = %s", status, body)
			}

			status, body := s.postWebhook(t, event, webhookSecret)
			if status != http.StatusOK {
				t.Fatalf("webhook status = %d, want 200; body = %s", status, body)
			}
			if got := decodeKYC(t, body); got.Status != "action_required" {
				t.Errorf("status after an unevidenced approval = %q, want action_required", got.Status)
			}

			_, body = s.get(t, "/api/v1/kyc/status", access)
			if got := decodeKYC(t, body); got.Status == "approved" {
				t.Error("status endpoint reports approved after an unevidenced approval")
			}
		})
	}
}

func TestKYCStartApprovedAndStatus(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")

	status, body := s.post(t, "/api/v1/kyc/start", startBody, access)
	if status != http.StatusOK {
		t.Fatalf("start status = %d, want 200; body = %s", status, body)
	}
	state := decodeKYC(t, body)
	if state.Status != "approved" {
		t.Errorf("status = %q, want approved", state.Status)
	}

	status, body = s.get(t, "/api/v1/kyc/status", access)
	if status != http.StatusOK {
		t.Fatalf("status endpoint = %d, want 200; body = %s", status, body)
	}
	state = decodeKYC(t, body)
	if state.Status != "approved" {
		t.Errorf("reported status = %q, want approved", state.Status)
	}
	if strings.Contains(string(body), "dojah-") {
		t.Errorf("status payload leaks the provider reference: %s", body)
	}
}

func TestKYCStatusDefaultsToNotStarted(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")

	status, body := s.get(t, "/api/v1/kyc/status", access)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", status, body)
	}
	if got := decodeKYC(t, body).Status; got != "not_started" {
		t.Errorf("status = %q, want not_started", got)
	}
}

func TestKYCStartRequiresAuthentication(t *testing.T) {
	s := newKYCServer(t)
	status, _ := s.post(t, "/api/v1/kyc/start", startBody, "")
	if status != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", status)
	}
}

func TestKYCStartRejectsUnknownIdentifier(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")

	status, body := s.post(t, "/api/v1/kyc/start",
		`{"identifier_type":"passport","identifier":"12345678901","selfie_base64":"c2VsZmll"}`, access)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body = %s", status, body)
	}
}

func TestKYCStartMapsProviderUnavailable(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")
	s.verification.SetError(provider.ErrProviderUnavailable)

	status, body := s.post(t, "/api/v1/kyc/start", startBody, access)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body = %s", status, body)
	}
	if !strings.Contains(string(body), "provider_unavailable") {
		t.Errorf("body = %s, want provider_unavailable code", body)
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

	status, body := s.post(t, "/api/v1/kyc/start", startBody, access)
	if status != http.StatusOK {
		t.Fatalf("start status = %d, want 200; body = %s", status, body)
	}
	if got := decodeKYC(t, body); got.Status != "rejected" || got.FailureReason != "identity not found" {
		t.Errorf("kyc = %+v, want rejected/identity not found", got)
	}

	status, body = s.post(t, "/api/v1/kyc/start", startBody, access)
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

	status, body := s.post(t, "/api/v1/kyc/start", startBody, access)
	if status != http.StatusOK {
		t.Fatalf("start status = %d, want 200; body = %s", status, body)
	}
	status, body = s.get(t, "/api/v1/kyc/status", access)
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

	status, body := s.post(t, "/api/v1/kyc/start", startBody, access)
	if status != http.StatusOK {
		t.Fatalf("start status = %d, want 200; body = %s", status, body)
	}
	if got := decodeKYC(t, body); got.Status != "pending_review" {
		t.Fatalf("status = %q, want pending_review", got.Status)
	}

	event := approvedWebhookEvent("dojah-pending")
	status, body = s.postWebhook(t, event, webhookSecret)
	if status != http.StatusOK {
		t.Fatalf("webhook status = %d, want 200; body = %s", status, body)
	}

	status, body = s.get(t, "/api/v1/kyc/status", access)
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
	if status, body := s.post(t, "/api/v1/kyc/start", startBody, access); status != http.StatusOK {
		t.Fatalf("start status = %d; body = %s", status, body)
	}

	event := approvedWebhookEvent("dojah-dup")
	for i := 0; i < 2; i++ {
		status, body := s.postWebhook(t, event, webhookSecret)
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
	event := `{"ProviderReference":"dojah-x","Status":"approved","Reason":""}`
	status, _ := s.postWebhook(t, event, "")
	if status != http.StatusUnauthorized {
		t.Errorf("unsigned status = %d, want 401", status)
	}
	status, _ = s.postWebhook(t, event, "wrong-secret")
	if status != http.StatusUnauthorized {
		t.Errorf("wrong signature status = %d, want 401", status)
	}
}

func TestKYCWebhookUnknownReference(t *testing.T) {
	s := newKYCServer(t)
	event := `{"ProviderReference":"does-not-exist","Status":"approved","Reason":""}`
	status, body := s.postWebhook(t, event, webhookSecret)
	if status != http.StatusNotFound {
		t.Errorf("status = %d, want 404; body = %s", status, body)
	}
}

func TestKYCWebhookNotMountedWithoutSecret(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	logs := &safeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:               logger,
		Database:             pool,
		Pool:                 pool,
		ReadinessTimeout:     time.Second,
		VerificationProvider: fake.NewVerification(),
		PaymentProvider:      fake.NewPayment(),
		JWTSecret:            "test-jwt-secret-that-is-long-enough",
		EncryptionKey:        make([]byte, 32),
	})
	if err != nil {
		t.Fatalf("httpapi.New() error = %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	resp, err := server.Client().Post(server.URL+"/api/v1/webhooks/dojah", "application/json",
		strings.NewReader(`{"ProviderReference":"x","Status":"approved"}`))
	if err != nil {
		t.Fatalf("post webhook: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404 when no webhook secret is configured", resp.StatusCode)
	}
}

func TestKYCConcurrentAttemptsStayWithinTheCap(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")
	for i := 0; i < 20; i++ {
		s.verification.QueueResult(provider.VerificationResult{
			ProviderReference: "dojah-race-" + strconv.Itoa(i),
			Status:            provider.VerificationActionRequired,
			Reason:            "selfie unclear",
		})
	}

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.post(t, "/api/v1/kyc/start", startBody, access)
		}()
	}
	wg.Wait()

	status, body := s.get(t, "/api/v1/kyc/status", access)
	if status != http.StatusOK {
		t.Fatalf("status = %d; body = %s", status, body)
	}
	state := decodeKYC(t, body)
	if state.Attempts > 3 {
		t.Errorf("attempts = %d, want at most 3", state.Attempts)
	}
	if state.Status != "action_required" && state.Status != "rejected" {
		t.Errorf("status = %q, want action_required or rejected", state.Status)
	}
}

func TestKYCSecretsAreNotPersistedOrLogged(t *testing.T) {
	s := newKYCServer(t)
	access := s.verifiedUser(t, "ada@example.com")
	if status, body := s.post(t, "/api/v1/kyc/start", startBody, access); status != http.StatusOK {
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
