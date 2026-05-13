package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"model-test-platform/server/internal/adapters"
	artifactstore "model-test-platform/server/internal/artifacts"
	"model-test-platform/server/internal/config"
	"model-test-platform/server/internal/platform/database"
	httpplatform "model-test-platform/server/internal/platform/http"
	"model-test-platform/server/internal/platform/logger"
	redisplatform "model-test-platform/server/internal/platform/redis"
	"model-test-platform/server/internal/platform/storage"
	"model-test-platform/server/internal/platform/telemetry"
	"model-test-platform/server/internal/security"
	"model-test-platform/server/internal/workers"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	log, err := logger.New(cfg.Logging)
	if err != nil {
		panic(err)
	}
	defer func() { _ = log.Sync() }()

	shutdownTelemetry, err := telemetry.Init(ctx, cfg.Tracing)
	if err != nil {
		log.Error("failed to initialize telemetry", logger.Error(err))
		os.Exit(1)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTelemetry(shutdownCtx); err != nil {
			log.Warn("failed to shutdown telemetry", logger.Error(err))
		}
	}()

	db, err := database.Open(cfg.Database)
	if err != nil {
		log.Error("failed to open database", logger.Error(err))
		os.Exit(1)
	}
	defer func() {
		if err := database.Close(db); err != nil {
			log.Warn("failed to close database", logger.Error(err))
		}
	}()

	objectStore, err := storage.New(cfg.Storage)
	if err != nil {
		log.Error("failed to initialize storage", logger.Error(err))
		os.Exit(1)
	}
	asynqClient := redisplatform.NewClient(cfg.Redis)
	defer asynqClient.Close()
	cipher, err := security.NewSecretCipherFromString(cfg.Security.EncryptionKey)
	if err != nil {
		log.Error("failed to initialize secret cipher", logger.Error(err))
		os.Exit(1)
	}

	adapterRegistry := adapters.MustDefaultRegistry()
	secretResolver := workers.GormSecretResolver{DB: db, Cipher: cipher}
	server := httpplatform.NewServer(httpplatform.ServerOptions{
		Config:           cfg,
		Logger:           log,
		DB:               db,
		Adapters:         adapterRegistry,
		Cipher:           cipher,
		SecretResolver:   secretResolver,
		KeyCheckEnqueuer: workers.AsynqKeyCheckEnqueuer{Client: asynqClient},
		ExportEnqueuer:   workers.AsynqExportEnqueuer{Client: asynqClient},
		RunJobEnqueuer:   workers.AsynqRunJobEnqueuer{Client: asynqClient},
		ArtifactStore:    artifactstore.NewPlatformStore(objectStore),
	})

	go func() {
		log.Info("api server listening", logger.String("addr", cfg.HTTPAddr))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("api server failed", logger.Error(err))
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Error("api server shutdown failed", logger.Error(err))
		os.Exit(1)
	}
	log.Info("api server stopped")
}
