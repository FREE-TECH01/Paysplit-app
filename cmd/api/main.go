package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/config"
	"github.com/FREE-TECH01/Paysplit-app/internal/database"
	"github.com/FREE-TECH01/Paysplit-app/internal/httpapi"
	"github.com/FREE-TECH01/Paysplit-app/internal/logging"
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

		PaymentWebhookSecret: cfg.PaymentWebhookSecret,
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
