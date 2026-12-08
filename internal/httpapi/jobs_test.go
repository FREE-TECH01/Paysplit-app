package httpapi_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/jobs"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

const testEncryptionKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

func newJobServer(t *testing.T, credential string) *testServer {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runner := jobs.New(pool, logger, jobs.Deps{})

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:               logger,
		Database:             pool,
		ReadinessTimeout:     time.Second,
		VerificationProvider: fake.NewVerification(),
		PaymentProvider:      fake.NewPayment(),
		Pool:                 pool,
		JWTSecret:            "test-jwt-secret-that-is-long-enough",
		EncryptionKey:        []byte("0123456789abcdef0123456789abcdef"),
		InternalCredential:   credential,
		Jobs:                 runner,
	})
	if err != nil {
		t.Fatalf("httpapi.New() error = %v", err)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &testServer{url: server.URL, http: server.Client(), logs: &safeBuffer{}}
}

func TestInternalTickRequiresTheInternalCredential(t *testing.T) {
	server := newJobServer(t, "internal-secret-value")

	for _, tt := range []struct {
		name    string
		headers map[string]string
	}{
		{name: "missing credential"},
		{name: "wrong credential", headers: map[string]string{httpapi.InternalCredentialHeader: "not-the-secret"}},
		{name: "wrong bearer", headers: map[string]string{"Authorization": "Bearer not-the-secret"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			response, body := server.do(t, http.MethodPost, "/api/v1/internal/tick", "", tt.headers)
			if response.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401; body = %s", response.StatusCode, body)
			}
			if envelope := decodeErrorEnvelope(t, body); envelope.Error.Code != httpapi.CodeUnauthorized {
				t.Errorf("code = %q, want %q", envelope.Error.Code, httpapi.CodeUnauthorized)
			}
		})
	}
}

func TestInternalTickIsIdempotentAndAcceptsEitherCredentialHeader(t *testing.T) {
	server := newJobServer(t, "internal-secret-value")

	for i, headers := range []map[string]string{
		{httpapi.InternalCredentialHeader: "internal-secret-value"},
		{"Authorization": "Bearer internal-secret-value"},
	} {
		response, body := server.do(t, http.MethodPost, "/api/v1/internal/tick", "", headers)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("tick %d status = %d, want 200; body = %s", i+1, response.StatusCode, body)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode tick response: %v", err)
		}
		if payload["status"] != "ok" {
			t.Errorf("tick %d status = %v, want ok", i+1, payload["status"])
		}
	}
}

func TestInternalTickRouteIsAbsentWithoutACredential(t *testing.T) {
	server := newJobServer(t, "")

	response, body := server.do(t, http.MethodPost, "/api/v1/internal/tick", "", nil)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 when no credential is configured; body = %s", response.StatusCode, body)
	}
}
