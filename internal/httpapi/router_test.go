package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{8,128}$`)

type testServer struct {
	url  string
	http *http.Client
	logs *safeBuffer
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	return newTestServerWithPinger(t, pool)
}

func newTestServerWithPinger(t *testing.T, pinger httpapi.Pinger) *testServer {
	t.Helper()
	logs := &safeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:               logger,
		Database:             pinger,
		ReadinessTimeout:     time.Second,
		VerificationProvider: fake.NewVerification(),
		PaymentProvider:      fake.NewPayment(),
	})
	if err != nil {
		t.Fatalf("httpapi.New() error = %v", err)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return &testServer{url: server.URL, http: server.Client(), logs: logs}
}

func (s *testServer) do(t *testing.T, method, path, body string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, s.url+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := s.http.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return response, responseBody
}

type errorEnvelope struct {
	Error struct {
		Code      string         `json:"code"`
		Message   string         `json:"message"`
		Details   map[string]any `json:"details"`
		RequestID string         `json:"request_id"`
	} `json:"error"`
}

func decodeErrorEnvelope(t *testing.T, body []byte) errorEnvelope {
	t.Helper()
	var envelope errorEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode error envelope from %s: %v", body, err)
	}
	if envelope.Error.Code == "" {
		t.Fatalf("error envelope has no code: %s", body)
	}
	if envelope.Error.RequestID == "" {
		t.Fatalf("error envelope has no request id: %s", body)
	}
	return envelope
}

func TestHealthzReportsHealthy(t *testing.T) {
	server := newTestServer(t)

	response, body := server.do(t, http.MethodGet, "/healthz", "", nil)

	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", response.StatusCode, body)
	}
	if got := response.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want application/json; charset=utf-8", got)
	}
	if string(body) != `{"status":"ok"}`+"\n" {
		t.Errorf("body = %s, want {\"status\":\"ok\"}", body)
	}
	if requestID := response.Header.Get(httpapi.RequestIDHeader); !requestIDPattern.MatchString(requestID) {
		t.Errorf("X-Request-ID = %q, want a valid generated ID", requestID)
	}
}

func TestReadyzReportsReadyWhenPostgresIsAvailable(t *testing.T) {
	server := newTestServer(t)

	response, body := server.do(t, http.MethodGet, "/readyz", "", nil)

	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", response.StatusCode, body)
	}
	if string(body) != `{"status":"ready"}`+"\n" {
		t.Errorf("body = %s, want {\"status\":\"ready\"}", body)
	}
}

func TestReadyzUsesErrorEnvelopeWhenPostgresIsUnavailable(t *testing.T) {
	server := newTestServerWithPinger(t, testutil.PoolWithoutServer(t))

	response, body := server.do(t, http.MethodGet, "/readyz", "", nil)

	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body = %s", response.StatusCode, body)
	}
	envelope := decodeErrorEnvelope(t, body)
	if envelope.Error.Code != httpapi.CodeServiceUnavailable {
		t.Errorf("code = %q, want %q", envelope.Error.Code, httpapi.CodeServiceUnavailable)
	}
	if envelope.Error.Details["postgres"] != "unavailable" {
		t.Errorf("details = %v, want postgres=unavailable", envelope.Error.Details)
	}
	if headerID := response.Header.Get(httpapi.RequestIDHeader); headerID != envelope.Error.RequestID {
		t.Errorf("header request id = %q, body request id = %q; want them equal", headerID, envelope.Error.RequestID)
	}
}

func TestEveryErrorResponseUsesTheDocumentedEnvelope(t *testing.T) {
	server := newTestServer(t)

	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
		wantCode   string
	}{
		{
			name:       "unknown route",
			method:     http.MethodGet,
			path:       "/api/v1/does-not-exist",
			wantStatus: http.StatusNotFound,
			wantCode:   httpapi.CodeNotFound,
		},
		{
			name:       "method not allowed",
			method:     http.MethodPost,
			path:       "/healthz",
			wantStatus: http.StatusMethodNotAllowed,
			wantCode:   httpapi.CodeMethodNotAllowed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response, body := server.do(t, tt.method, tt.path, "", nil)

			if response.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", response.StatusCode, tt.wantStatus, body)
			}
			if got := response.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			envelope := decodeErrorEnvelope(t, body)
			if envelope.Error.Code != tt.wantCode {
				t.Errorf("code = %q, want %q", envelope.Error.Code, tt.wantCode)
			}
			if envelope.Error.Message == "" {
				t.Error("message is empty")
			}
			if envelope.Error.Details == nil {
				t.Errorf("details = null, want an object; body = %s", body)
			}
			if headerID := response.Header.Get(httpapi.RequestIDHeader); headerID != envelope.Error.RequestID {
				t.Errorf("header request id = %q, body request id = %q; want them equal", headerID, envelope.Error.RequestID)
			}
		})
	}
}

func TestRequestIDIsPropagatedOrReplaced(t *testing.T) {
	server := newTestServer(t)

	t.Run("valid client request id is echoed", func(t *testing.T) {
		response, _ := server.do(t, http.MethodGet, "/healthz", "", map[string]string{
			httpapi.RequestIDHeader: "client-request-123",
		})
		if got := response.Header.Get(httpapi.RequestIDHeader); got != "client-request-123" {
			t.Errorf("X-Request-ID = %q, want client-request-123", got)
		}
	})

	t.Run("malformed client request id is replaced", func(t *testing.T) {
		response, body := server.do(t, http.MethodGet, "/api/v1/does-not-exist", "", map[string]string{
			httpapi.RequestIDHeader: "bad id with spaces",
		})
		headerID := response.Header.Get(httpapi.RequestIDHeader)
		if headerID == "bad id with spaces" {
			t.Fatal("malformed request id was accepted")
		}
		if !requestIDPattern.MatchString(headerID) {
			t.Errorf("X-Request-ID = %q, want a valid generated ID", headerID)
		}
		envelope := decodeErrorEnvelope(t, body)
		if envelope.Error.RequestID != headerID {
			t.Errorf("body request id = %q, header = %q; want them equal", envelope.Error.RequestID, headerID)
		}
	})
}

func TestStructuredLogsIncludeRequestIDAndNoSensitiveRequestData(t *testing.T) {
	server := newTestServer(t)

	const (
		accountNumber = "0123456789"
		bvn           = "12345678901"
		bearerToken   = "super-secret-bearer-token"
		querySecret   = "query-secret-value"
	)

	response, _ := server.do(t,
		http.MethodPost,
		"/api/v1/does-not-exist?token="+querySecret,
		`{"account_number":"`+accountNumber+`","bvn":"`+bvn+`"}`,
		map[string]string{"Authorization": "Bearer " + bearerToken},
	)
	requestID := response.Header.Get(httpapi.RequestIDHeader)

	logs := server.logs.String()
	if !strings.Contains(logs, `"request_id":"`+requestID+`"`) {
		t.Errorf("logs do not include request id %q:\n%s", requestID, logs)
	}
	if !strings.Contains(logs, `"path":"/api/v1/does-not-exist"`) {
		t.Errorf("logs do not include the request path:\n%s", logs)
	}
	for _, secret := range []string{accountNumber, bvn, bearerToken, querySecret, "Authorization"} {
		if strings.Contains(logs, secret) {
			t.Errorf("logs contain sensitive value %q:\n%s", secret, logs)
		}
	}

	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		if !json.Valid([]byte(line)) {
			t.Errorf("log line is not valid JSON: %s", line)
		}
	}
}

func TestNewRequiresDependencies(t *testing.T) {
	if _, err := httpapi.New(httpapi.Dependencies{}); err == nil {
		t.Fatal("New() error = nil, want an error when Logger and Database are missing")
	}
}

func TestPanicUsesErrorEnvelopeAndIsLogged(t *testing.T) {
	logs := &safeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	handler := httpapi.RequestID(httpapi.LogRequests(logger)(httpapi.Recover(logger)(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			panic("unexpected failure")
		}),
	)))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/panic", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body = %s", response.Code, response.Body.String())
	}
	envelope := decodeErrorEnvelope(t, response.Body.Bytes())
	if envelope.Error.Code != httpapi.CodeInternal {
		t.Errorf("code = %q, want %q", envelope.Error.Code, httpapi.CodeInternal)
	}
	requestID := response.Header().Get(httpapi.RequestIDHeader)
	if envelope.Error.RequestID != requestID {
		t.Errorf("body request id = %q, header = %q; want them equal", envelope.Error.RequestID, requestID)
	}
	if !strings.Contains(logs.String(), `"status":500`) {
		t.Errorf("request log does not record status 500:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "unexpected failure") {
		t.Errorf("logs contain the raw panic value:\n%s", logs.String())
	}
}

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
