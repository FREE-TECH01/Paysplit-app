package httpapi_test

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/jobs"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// The committed OpenAPI document is the contract a web or mobile team builds
// against, so it has to describe exactly the router that ships: every mounted
// route documented, nothing documented that is not mounted. These tests
// compare the two at that seam and fail in either direction.

// newContractRouter builds the router with every optional surface switched on,
// so the inventory is the full surface a production process mounts: the account
// routes, the admin surface, both provider callbacks, and the internal tick.
func newContractRouter(t *testing.T) (chi.Routes, *httptest.Server) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:                  logger,
		Database:                pool,
		ReadinessTimeout:        time.Second,
		VerificationProvider:    fake.NewVerification(),
		PaymentProvider:         fake.NewPayment(),
		Pool:                    pool,
		JWTSecret:               "test-jwt-secret-that-is-long-enough",
		EncryptionKey:           []byte("0123456789abcdef0123456789abcdef"),
		PaymentWebhookSecretSet: true,
		WebhookSecretSet:        true,
		InternalCredential:      "internal-credential-value",
		Jobs:                    jobs.New(pool, logger, jobs.Deps{}),
	})
	if err != nil {
		t.Fatalf("httpapi.New() error = %v", err)
	}

	routes, ok := handler.(chi.Routes)
	if !ok {
		t.Fatalf("router %T does not expose chi.Routes, cannot enumerate routes", handler)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return routes, server
}

// registeredOperations enumerates every method and pattern the router mounted.
func registeredOperations(t *testing.T, routes chi.Routes) map[string]bool {
	t.Helper()
	operations := map[string]bool{}
	err := chi.Walk(routes, func(method, pattern string, handler http.Handler,
		middlewares ...func(http.Handler) http.Handler) error {
		operations[canonical(method+" "+pattern)] = true
		return nil
	})
	if err != nil {
		t.Fatalf("walk router routes: %v", err)
	}
	if len(operations) == 0 {
		t.Fatal("router reported no routes; the enumeration is broken")
	}
	return operations
}

// servedOperations reads the OpenAPI document the server actually serves and
// extracts its method and path pairs. Consumers read the contract over HTTP, so
// the check runs against the served document rather than a copy on disk.
func servedOperations(t *testing.T, server *httptest.Server) map[string]bool {
	t.Helper()
	response, err := server.Client().Get(server.URL + "/openapi.yaml")
	if err != nil {
		t.Fatalf("GET /openapi.yaml: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read served spec: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET /openapi.yaml status = %d, want 200", response.StatusCode)
	}
	operations, err := specOperations(string(body))
	if err != nil {
		t.Fatalf("parse served spec: %v", err)
	}
	return operations
}

// canonical reduces an operation to the form the router actually matches. A
// collection mounted as chi's "/" subroute answers both /wallets and /wallets/,
// so the two spellings are one endpoint and the contract may name either.
// Without this the comparison would report every collection endpoint as both
// missing and phantom.
func canonical(operation string) string {
	method, path, found := strings.Cut(operation, " ")
	if !found {
		return operation
	}
	for len(path) > 1 && strings.HasSuffix(path, "/") {
		path = strings.TrimSuffix(path, "/")
	}
	return method + " " + path
}

var httpMethods = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true,
	"delete": true, "head": true, "options": true, "trace": true,
}

// specOperations extracts the "METHOD /path" pairs an OpenAPI 3 document
// declares. It reads the paths block by indentation: a path is a key at two
// spaces starting with a slash, an operation is a key at four spaces naming an
// HTTP method. It refuses to guess: a document with no paths block, or one that
// yields no operations, is an error rather than an empty contract that would
// silently agree with anything.
func specOperations(document string) (map[string]bool, error) {
	operations := map[string]bool{}
	inPaths := false
	path := ""

	for _, line := range strings.Split(document, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 {
			// Only the paths block is read; any other top-level key ends it.
			inPaths = strings.HasPrefix(line, "paths:")
			path = ""
			continue
		}
		if !inPaths || indent > 4 {
			continue
		}

		switch indent {
		case 2:
			candidate := strings.TrimSuffix(trimmed, ":")
			if !strings.HasPrefix(candidate, "/") {
				return nil, fmt.Errorf("paths entry %q is not a path", trimmed)
			}
			path = candidate
		case 4:
			method := strings.ToLower(strings.TrimSuffix(trimmed, ":"))
			if !httpMethods[method] {
				return nil, fmt.Errorf("operation %q under %s is not an HTTP method", trimmed, path)
			}
			if path == "" {
				return nil, fmt.Errorf("operation %q appears before any path", trimmed)
			}
			operations[canonical(strings.ToUpper(method)+" "+path)] = true
		}
	}

	if len(operations) == 0 {
		return nil, errors.New("document declares no operations under paths")
	}
	if len(operations) == 0 {
		return nil, errors.New("document declares no operations")
	}
	return operations, nil
}

func sortedKeys(operations map[string]bool) []string {
	keys := make([]string, 0, len(operations))
	for key := range operations {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func diffLines(from, to map[string]bool) []string {
	var missing []string
	for _, key := range sortedKeys(from) {
		if !to[key] {
			missing = append(missing, key)
		}
	}
	return missing
}

// TestEveryMountedRouteIsDocumented fails when the router serves an endpoint
// the committed contract does not mention: a client building from the spec
// cannot discover it.
func TestEveryMountedRouteIsDocumented(t *testing.T) {
	routes, server := newContractRouter(t)
	documented := servedOperations(t, server)

	missing := diffLines(registeredOperations(t, routes), documented)
	if len(missing) > 0 {
		t.Errorf("mounted but not documented (%d):\n  %s",
			len(missing), strings.Join(missing, "\n  "))
	}
}

// TestEveryDocumentedRouteIsMounted fails when the contract describes an
// endpoint the router does not serve: a client building from the spec codes
// against a route that answers 404.
func TestEveryDocumentedRouteIsMounted(t *testing.T) {
	routes, server := newContractRouter(t)
	documented := servedOperations(t, server)

	phantom := diffLines(documented, registeredOperations(t, routes))
	if len(phantom) > 0 {
		t.Errorf("documented but not mounted (%d):\n  %s",
			len(phantom), strings.Join(phantom, "\n  "))
	}
}

// TestSwaggerUIPointsAtASpecTheServerServes fails when the docs page asks for a
// contract this process does not serve: the page renders, and every request in
// it 404s.
func TestSwaggerUIPointsAtASpecTheServerServes(t *testing.T) {
	_, server := newContractRouter(t)

	response, err := server.Client().Get(server.URL + "/docs")
	if err != nil {
		t.Fatalf("GET /docs: %v", err)
	}
	defer response.Body.Close()
	page, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read /docs: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET /docs status = %d, want 200", response.StatusCode)
	}

	specURL := swaggerSpecURL(t, string(page))
	spec, err := server.Client().Get(server.URL + specURL)
	if err != nil {
		t.Fatalf("GET %s: %v", specURL, err)
	}
	defer spec.Body.Close()
	if spec.StatusCode != http.StatusOK {
		t.Errorf("the spec URL the docs page loads, %s, answers %d, want 200",
			specURL, spec.StatusCode)
	}
}

// swaggerSpecURL pulls the url the Swagger UI page hands to SwaggerUIBundle.
var swaggerSpecURLPattern = regexp.MustCompile(`url:\s*"([^"]+)"`)

func swaggerSpecURL(t *testing.T, page string) string {
	t.Helper()
	match := swaggerSpecURLPattern.FindStringSubmatch(page)
	if match == nil {
		t.Fatal("the docs page names no spec url")
	}
	return match[1]
}
