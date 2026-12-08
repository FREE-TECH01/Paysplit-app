package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/admin"
	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/beneficiaries"
	"github.com/FREE-TECH01/Paysplit-app/internal/cipher"
	"github.com/FREE-TECH01/Paysplit-app/internal/config"
	"github.com/FREE-TECH01/Paysplit-app/internal/database"
	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/idempotency"
	"github.com/FREE-TECH01/Paysplit-app/internal/jobs"
	"github.com/FREE-TECH01/Paysplit-app/internal/logging"
	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/providers"
	"github.com/FREE-TECH01/Paysplit-app/internal/salary"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitexecutions"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
)

func main() {
	if err := run(); err != nil {
		logging.New(os.Stderr, "info").Error("service stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnvironment()
	if err != nil {
		return err
	}

	logger := logging.New(os.Stdout, cfg.LogLevel)
	logger.Debug("configuration loaded", "config", cfg.Redacted())

	providerSet, err := providers.New(providers.Options{
		Verification: cfg.VerificationProvider,
		Payment:      cfg.PaymentProvider,
		Email:        cfg.EmailProvider,

		VerificationWebhookSecret: cfg.VerificationWebhookSecret,
		PaymentWebhookSecret:      cfg.PaymentWebhookSecret,
		VerificationAppID:                cfg.DojahAppID,
		VerificationAppKey:               cfg.DojahAppKey,
		VerificationBaseURL:       cfg.DojahBaseURL,
		PaymentSecretKey:          cfg.PaystackSecretKey,
		PaymentBaseURL:            cfg.PaystackBaseURL,
		ResendAPIKey:              cfg.ResendAPIKey,
		EmailFrom:                 cfg.EmailFrom,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cfg.MigrateOnStart {
		if err := database.Migrate(cfg.DatabaseURL); err != nil {
			return err
		}
		logger.Info("database migrations applied")
	}

	pool, err := database.Open(ctx, cfg.DatabaseURL, cfg.DatabaseMaxConns)
	if err != nil {
		return err
	}
	defer pool.Close()

	// The single admin account is seeded from configuration; there is no
	// admin self-signup endpoint (spec §14).
	if cfg.AdminEmail != "" {
		if _, err := admin.EnsureSeeded(ctx, pool, cfg.AdminEmail, cfg.AdminPassword); err != nil {
			return err
		}
		logger.Info("admin account seeded", "admin_email", cfg.AdminEmail)
	}

	// The background worker runs the job queue: Transfer retries,
	// Reconciliation, the DVA sweep, provisioning retry, reminders, the
	// notification outbox, and lifecycle cleanup (spec §15). It starts before
	// the HTTP server so queued work is never stranded by a process that comes
	// up but never drains it.
	dispatcher := notifications.NewDispatcher(pool, providerSet.Email)
	runner, err := newJobRunner(pool, cfg, providerSet.Payment, dispatcher, logger)
	if err != nil {
		return err
	}
	go runJobWorker(ctx, runner, logger)

	handler, err := httpapi.New(httpapi.Dependencies{
		Logger:                  logger,
		Database:                pool,
		ReadinessTimeout:        cfg.ReadinessTimeout,
		VerificationProvider:    providerSet.Verification,
		PaymentProvider:         providerSet.Payment,
		Pool:                    pool,
		JWTSecret:               cfg.JWTSecret,
		EncryptionKey:           cfg.EncryptionKeyBytes(),
		KYCMatchThreshold:       int(cfg.KYCMatchThreshold),
		WebhookSecretSet:        cfg.VerificationWebhookSecret != "",
		PaymentWebhookSecretSet: cfg.PaymentWebhookSecret != "",
		InternalCredential:      cfg.InternalCredential,
		Jobs:                    runner,
	})
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serverErrors := make(chan error, 1)
	go func() {
		logger.Info("http server listening",
			"addr", cfg.HTTPAddr,
			"environment", string(cfg.Environment),
			"verification_provider", cfg.VerificationProvider,
			"payment_provider", cfg.PaymentProvider,
		)
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown requested")
	case err := <-serverErrors:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return err
	}
	logger.Info("shutdown complete")
	return nil
}

// newJobRunner assembles the worker's collaborators over the shared pool.
func newJobRunner(pool *pgxpool.Pool, cfg config.Config, payment provider.PaymentProvider, dispatcher *notifications.Dispatcher, logger *slog.Logger) (*jobs.Runner, error) {
	box, err := cipher.New(cfg.EncryptionKeyBytes())
	if err != nil {
		return nil, err
	}
	beneficiaryStore := beneficiaries.NewStore(pool, payment, box)
	return jobs.New(pool, logger, jobs.Deps{
		Transfers:       transfers.NewStore(pool, payment, beneficiaryStore),
		Salary:          salary.NewStore(pool),
		Payment:         payment,
		SplitExecutions: splitexecutions.NewStore(pool),
		Dispatcher:      dispatcher,
		Auth:            auth.NewStore(pool),
		Idempotency:     idempotency.NewStore(pool),
		Admin:           admin.NewStore(pool),
	}), nil
}

// jobInterval is how often the in-process worker wakes. The external cron at
// POST /internal/tick is an additional wake-up, not the only one.
const jobInterval = 30 * time.Second

// runJobWorker ticks the scheduler and worker until the process stops. A
// failed tick is logged and retried on the next one; claimed work stays in the
// queue, so a transient database or provider failure loses nothing.
func runJobWorker(ctx context.Context, runner *jobs.Runner, logger *slog.Logger) {
	ticker := time.NewTicker(jobInterval)
	defer ticker.Stop()
	for {
		runJobTick(ctx, runner, logger)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func runJobTick(ctx context.Context, runner *jobs.Runner, logger *slog.Logger) {
	summary, err := runner.Tick(ctx, time.Now().UTC())
	if err != nil {
		if ctx.Err() == nil {
			logger.Error("background tick failed", "error_type", fmt.Sprintf("%T", err))
		}
		return
	}
	if summary.Scheduled > 0 || summary.Claimed > 0 {
		logger.Info("background tick",
			"scheduled", summary.Scheduled,
			"claimed", summary.Claimed,
			"succeeded", summary.Succeeded,
			"failed", summary.Failed,
			"dead", summary.Dead,
		)
	}
}
