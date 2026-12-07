package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/admin"
	"github.com/FREE-TECH01/Paysplit-app/internal/config"
	"github.com/FREE-TECH01/Paysplit-app/internal/database"
	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/logging"
	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/providers"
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

	// The notification worker delivers the email channel of the outbox. It
	// starts before the HTTP server so a queued email is never stranded by a
	// process that comes up but never drains the queue.
	dispatcher := notifications.NewDispatcher(pool, providerSet.Email)
	go runNotificationWorker(ctx, dispatcher, logger)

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

// notificationInterval is how often the worker sweeps the outbox for due
// email rows. In-app rows are delivered by existing and need no sweep.
const notificationInterval = time.Minute

// runNotificationWorker drains the outbox until the process stops. A failed
// sweep is logged and retried on the next tick; the rows stay pending, so a
// transient database or provider failure never loses a notification.
func runNotificationWorker(ctx context.Context, dispatcher *notifications.Dispatcher, logger *slog.Logger) {
	ticker := time.NewTicker(notificationInterval)
	defer ticker.Stop()
	for {
		deliverDue(ctx, dispatcher, logger)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func deliverDue(ctx context.Context, dispatcher *notifications.Dispatcher, logger *slog.Logger) {
	sent, err := dispatcher.DeliverDue(ctx, time.Now(), 50)
	if err != nil {
		logger.Error("notification delivery sweep failed", "error", err)
		return
	}
	if sent > 0 {
		logger.Info("notifications delivered", "sent", sent)
	}
}
