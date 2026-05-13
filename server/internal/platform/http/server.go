package http

import (
	"context"
	"net/http"
	"time"

	"model-test-platform/server/internal/adapters"
	artifactstore "model-test-platform/server/internal/artifacts"
	"model-test-platform/server/internal/config"
	catalogservice "model-test-platform/server/internal/domain/catalog"
	providerservice "model-test-platform/server/internal/domain/providers"
	runservice "model-test-platform/server/internal/domain/runs"
	"model-test-platform/server/internal/platform/logger"
	"model-test-platform/server/internal/security"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"gorm.io/gorm"
)

type ServerOptions struct {
	Config           config.Config
	Logger           *logger.Logger
	DB               *gorm.DB
	Adapters         *adapters.Registry
	Cipher           *security.SecretCipher
	SecretResolver   catalogservice.SecretResolver
	KeyCheckEnqueuer providerservice.KeyCheckEnqueuer
	ExportEnqueuer   ExportEnqueuer
	RunJobEnqueuer   runservice.JobEnqueuer
	ArtifactStore    artifactstore.Store
}

func NewRouter(opts ServerOptions) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RealIP)
	r.Use(RequestIDMiddleware)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(60 * time.Second))

	r.Get("/", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{"service": opts.Config.AppName})
	})

	health := HealthHandlers{
		Config: opts.Config,
		DB:     opts.DB,
		AdapterRegistry: func(context.Context) error {
			return nil
		},
	}
	if opts.Adapters != nil {
		health.AdapterRegistry = func(_ context.Context) error {
			return opts.Adapters.Validate()
		}
	}
	r.Mount("/health", health.Routes())
	r.Mount("/api/v1/health", health.Routes())
	r.Mount("/api/v1", APIHandlers{
		DB:               opts.DB,
		Adapters:         opts.Adapters,
		Cipher:           opts.Cipher,
		SecretResolver:   opts.SecretResolver,
		KeyCheckEnqueuer: opts.KeyCheckEnqueuer,
		ExportEnqueuer:   opts.ExportEnqueuer,
		RunJobEnqueuer:   opts.RunJobEnqueuer,
		ArtifactStore:    opts.ArtifactStore,
	}.Routes())

	return otelhttp.NewHandler(r, "http.server")
}

func NewServer(opts ServerOptions) *http.Server {
	return &http.Server{
		Addr:              opts.Config.HTTPAddr,
		Handler:           NewRouter(opts),
		ReadHeaderTimeout: 5 * time.Second,
	}
}
