package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	"model-test-platform/server/internal/adapters"
	artifactstore "model-test-platform/server/internal/artifacts"
	"model-test-platform/server/internal/circuit"
	"model-test-platform/server/internal/config"
	"model-test-platform/server/internal/platform/database"
	"model-test-platform/server/internal/platform/logger"
	redisplatform "model-test-platform/server/internal/platform/redis"
	"model-test-platform/server/internal/platform/storage"
	"model-test-platform/server/internal/platform/telemetry"
	"model-test-platform/server/internal/ratelimit"
	"model-test-platform/server/internal/security"
	"model-test-platform/server/internal/workers"

	"github.com/hibiken/asynq"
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
	cipher, err := security.NewSecretCipherFromString(cfg.Security.EncryptionKey)
	if err != nil {
		log.Error("failed to initialize secret cipher", logger.Error(err))
		os.Exit(1)
	}

	server := asynq.NewServer(
		redisplatform.ClientOptions(cfg.Redis),
		asynq.Config{
			Concurrency: cfg.Worker.Concurrency,
			Queues:      cfg.Worker.Queues,
		},
	)
	asynqClient := redisplatform.NewClient(cfg.Redis)
	defer asynqClient.Close()
	redisClient := redisplatform.GoRedisClient(cfg.Redis)
	defer redisClient.Close()

	mux := asynq.NewServeMux()
	handlerRegistry, err := workers.NewHandlerRegistry(workers.Dependencies{
		DB:       db,
		Adapters: adapters.MustDefaultRegistry(),
		Logger:   log.Slog(),
		ProviderSecrets: workers.GormSecretResolver{
			DB:     db,
			Cipher: cipher,
		},
		RateLimiter:     ratelimit.NewRedisLimiter(redisClient),
		JobRequeuer:     workers.AsynqRunJobEnqueuer{Client: asynqClient},
		PollRequeuer:    workers.AsynqRunJobEnqueuer{Client: asynqClient},
		ArtifactStore:   artifactstore.NewPlatformStore(objectStore),
		CircuitRecorder: circuit.NewService(db),
	})
	if err != nil {
		log.Error("failed to initialize worker handlers", logger.Error(err))
		os.Exit(1)
	}
	handlerRegistry.Register(mux)

	errCh := make(chan error, 1)
	go func() {
		log.Info("worker started", logger.Int("concurrency", cfg.Worker.Concurrency))
		if err := server.Run(mux); err != nil && !errors.Is(err, asynq.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil {
			log.Error("worker failed", logger.Error(err))
			stop()
		}
	}

	server.Shutdown()
	log.Info("worker stopped")
}
