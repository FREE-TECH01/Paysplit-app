// Package httpapi implements the HTTP surface: routing, middleware, the
// standard error envelope, and operations endpoints.
package httpapi

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	// apidoc is the module-root package that embeds the contract assets.
	apidoc "github.com/FREE-TECH01/Paysplit-app"
	"github.com/FREE-TECH01/Paysplit-app/internal/admin"
	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/beneficiaries"
	"github.com/FREE-TECH01/Paysplit-app/internal/cipher"
	"github.com/FREE-TECH01/Paysplit-app/internal/history"
	"github.com/FREE-TECH01/Paysplit-app/internal/idempotency"
	"github.com/FREE-TECH01/Paysplit-app/internal/jobs"
	"github.com/FREE-TECH01/Paysplit-app/internal/kyc"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/salary"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitexecutions"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitrules"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
	"github.com/FREE-TECH01/Paysplit-app/internal/wallets"
)

// Pinger is the subset of the PostgreSQL pool the readiness endpoint needs.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Dependencies are the collaborators the HTTP surface needs. Provider ports are
// injected here so later slices can use them without changing process startup.
type Dependencies struct {
	Logger               *slog.Logger
	Database             Pinger
	ReadinessTimeout     time.Duration
	VerificationProvider provider.VerificationProvider
	PaymentProvider      provider.PaymentProvider
	// Pool and JWTSecret enable the account authentication slice. They are
	// optional so the walking-skeleton router keeps working without them.
	Pool      *pgxpool.Pool
	JWTSecret string
	// EncryptionKey is the 32-byte AES-256 key sealing beneficiary account
	// numbers at rest (config.EncryptionKeyBytes).
	EncryptionKey []byte
	// KYCMatchThreshold is the minimum selfie match score for approval. Zero
	// uses the kyc package default.
	KYCMatchThreshold int
	// WebhookSecretSet reports whether a verification callback secret is
	// configured. The callback route is only mounted when one is.
	// PaymentWebhookSecretSet reports whether a payment callback secret is
	// configured. The payment callback route is only mounted when one is.
	PaymentWebhookSecretSet bool
	WebhookSecretSet        bool
	// InternalCredential authenticates POST /internal/tick. The route is
	// only mounted when it is set and a job runner is supplied.
	InternalCredential string
	// Jobs is the background worker the internal tick wakes.
	Jobs *jobs.Runner
	// Environment is APP_ENV. In production the internal tick (and thus the
	// background worker) is required, so readiness reports it.
	Environment string
}

// New builds the application router. It returns an error when a required
// dependency is missing so misconfiguration fails at startup.
func New(deps Dependencies) (http.Handler, error) {
	if deps.Logger == nil {
		return nil, fmt.Errorf("httpapi: Logger is required")
	}
	if deps.Database == nil {
		return nil, fmt.Errorf("httpapi: Database is required")
	}
	if deps.ReadinessTimeout <= 0 {
		deps.ReadinessTimeout = 2 * time.Second
	}

	api := &api{
		logger:           deps.Logger,
		database:         deps.Database,
		readinessTimeout: deps.ReadinessTimeout,
		jwtSecret:        deps.JWTSecret,
		limiter:          newRateLimiter(authRateLimit, authRateWindow),
	}
	if deps.Pool != nil {
		api.store = auth.NewStore(deps.Pool)
		api.kyc = kyc.NewStore(deps.Pool, deps.KYCMatchThreshold)
		api.salary = salary.NewStore(deps.Pool)
		api.ledger = ledger.NewStore(deps.Pool)
		api.idempotency = idempotency.NewStore(deps.Pool)
		api.wallets = wallets.NewStore(deps.Pool, api.ledger)
		box, err := cipher.New(deps.EncryptionKey)
		if err != nil {
			return nil, fmt.Errorf("httpapi: encryption key: %w", err)
		}
		api.beneficiaries = beneficiaries.NewStore(deps.Pool, deps.PaymentProvider, box)
		api.splitrules = splitrules.NewStore(deps.Pool)
		api.splitexecutions = splitexecutions.NewStore(deps.Pool)
		api.transfers = transfers.NewStore(deps.Pool, deps.PaymentProvider, api.beneficiaries)
		api.history = history.NewStore(deps.Pool)
		api.notifications = notifications.NewStore(deps.Pool)
		// The Admin surface reads platform data and owns Salary Pay-ins
		// (issue 16).
		api.admin = admin.NewStore(deps.Pool)
		// Split Rules are the real Split Rule claims on Wallets and
		// Beneficiaries; the delete guards consult them (issues 08, 09).
		api.destinations = api.splitrules
	}
	api.verification = deps.VerificationProvider
	api.payment = deps.PaymentProvider
	// The test-only simulate-credit fallback needs an adapter that can sign
	// the event it emits through the webhook handler.
	api.paymentSigner, _ = deps.PaymentProvider.(provider.WebhookSigner)
	api.webhookSecretSet = deps.WebhookSecretSet
	api.paymentWebhookSecretSet = deps.PaymentWebhookSecretSet
	api.internalCredential = deps.InternalCredential
	api.jobs = deps.Jobs
	api.environment = deps.Environment
	if deps.Pool != nil {
		if deps.VerificationProvider == nil {
			return nil, fmt.Errorf("httpapi: VerificationProvider is required when Pool is set")
		}
		if deps.PaymentProvider == nil {
			return nil, fmt.Errorf("httpapi: PaymentProvider is required when Pool is set")
		}
	}

	router := chi.NewRouter()
	router.Use(RequestID)
	router.Use(SecurityHeaders)
	router.Use(LogRequests(deps.Logger))
	router.Use(Recover(deps.Logger))

	router.NotFound(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, deps.Logger, NotFound("The requested resource was not found."))
	})
	router.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, deps.Logger, MethodNotAllowed("The request method is not allowed for this resource."))
	})

	// Liveness, readiness, and the documentation surface are deployment
	// concerns, not part of the versioned API contract, so they sit at the root
	// where probes and the docs link expect them.
	router.Get("/healthz", api.health)
	router.Get("/readyz", api.ready)
	router.Get("/docs", api.swaggerUI)
	router.Get("/openapi.yaml", api.serveOpenAPI)

	// Everything a client calls lives under the versioned base path the contract
	// declares (spec §16: "Base path /api/v1").
	router.Route("/api/v1", func(v1 chi.Router) {
		// An external cron wakes the worker here (spec §15). Without a
		// credential the route does not exist, so no unauthenticated caller can
		// drive background work.
		if api.jobs != nil && api.internalCredential != "" {
			v1.Post("/internal/tick", api.handleInternalTick)
		}

		if api.store != nil && api.jwtSecret != "" {
			api.authRoutes(v1)
		}
		if api.admin != nil && api.jwtSecret != "" {
			api.adminRoutes(v1)
		}
		if api.kyc != nil {
			api.kycRoutes(v1)
		}
		if api.salary != nil {
			api.salaryRoutes(v1)
			api.paystackWebhookRoutes(v1)
		}
		if api.wallets != nil {
			api.walletRoutes(v1)
		}
		if api.beneficiaries != nil {
			api.beneficiaryRoutes(v1)
		}
		if api.splitrules != nil {
			api.splitRuleRoutes(v1)
		}
		if api.splitexecutions != nil {
			api.splitRoutes(v1)
		}
		if api.history != nil {
			api.historyRoutes(v1)
		}
		if api.notifications != nil {
			api.notificationRoutes(v1)
		}
		if api.transfers != nil {
			api.transferRoutes(v1)
		}
	})

	return router, nil
}

type api struct {
	logger           *slog.Logger
	database         Pinger
	readinessTimeout time.Duration
	store            *auth.Store
	kyc              *kyc.Store
	salary           *salary.Store
	ledger           *ledger.Store
	// idempotency stores the replay records behind manual money endpoints.
	// The §11 money routes (wallet return, run now, pay-in, transfer retry)
	// mount requireIdempotencyKey on top of it as they land.
	idempotency   *idempotency.Store
	wallets       *wallets.Store
	beneficiaries *beneficiaries.Store
	splitrules    *splitrules.Store
	// splitexecutions runs the Split Engine against confirmed Salary
	// Payments (issue 11).
	splitexecutions *splitexecutions.Store
	// transfers moves a Beneficiary Allocation to a bank account and keeps
	// its money in TRANSFERS_PAYABLE until the provider settles it (issue 12).
	transfers *transfers.Store
	// history projects the Ledger into the User's transaction history,
	// receipts, and CSV statements (issue 14).
	history *history.Store
	// notifications is the transactional outbox: the in-app feed and the
	// preference list (issue 15).
	notifications *notifications.Store
	// admin reads platform data and owns Salary Pay-ins (issue 16).
	admin *admin.Store
	// jobs is the background worker; an external cron wakes it through
	// POST /internal/tick (issue 17).
	jobs               *jobs.Runner
	internalCredential string
	environment        string
	// destinations reports Split Rule claims on Wallets and Beneficiaries.
	// The splitrules store implements it.
	destinations destinationChecker
	jwtSecret    string
	limiter      *rateLimiter
	verification provider.VerificationProvider
	payment      provider.PaymentProvider
	// paymentSigner signs the test-only simulate-credit event. It is nil when
	// the selected adapter cannot sign a webhook.
	paymentSigner           provider.WebhookSigner
	webhookSecretSet        bool
	paymentWebhookSecretSet bool
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// swaggerUI serves the embedded Swagger UI page. It points at /openapi.yaml,
// the spec this same process serves, so the two can never disagree about where
// the contract lives.
func (a *api) swaggerUI(w http.ResponseWriter, r *http.Request) {
	asset, err := fs.ReadFile(apidoc.Assets, "docs/swagger-ui.html")
	if err != nil {
		a.logger.Error("swagger ui asset missing", "error", err)
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(asset)
}

// serveOpenAPI serves the committed contract. It is the document the drift test
// in contract_test.go reads, so what a client downloads is what the router is
// checked against.
func (a *api) serveOpenAPI(w http.ResponseWriter, r *http.Request) {
	asset, err := fs.ReadFile(apidoc.Assets, "openapi.yaml")
	if err != nil {
		a.logger.Error("openapi asset missing", "error", err)
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	_, _ = w.Write(asset)
}

func (a *api) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), a.readinessTimeout)
	defer cancel()

	if err := a.database.Ping(ctx); err != nil {
		WriteError(w, r, a.logger, ServiceUnavailable(
			"The service is not ready to accept traffic.",
			map[string]any{"postgres": "unavailable"},
		))
		return
	}

	// In production the background worker is mandatory: transfers stuck in
	// TRANSFERS_PAYABLE must be settled or failed by the worker, and the
	// external cron must be able to wake it through POST /internal/tick.
	if a.environment == "production" && (a.jobs == nil || a.internalCredential == "") {
		WriteError(w, r, a.logger, ServiceUnavailable(
			"The service is not ready to accept traffic.",
			map[string]any{"background_worker": "not configured"},
		))
		return
	}

	WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}
