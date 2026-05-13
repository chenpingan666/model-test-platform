package http

import (
	"context"
	"net/http"
	"time"

	"model-test-platform/server/internal/config"
	"model-test-platform/server/internal/platform/database"
	redisplatform "model-test-platform/server/internal/platform/redis"
	"model-test-platform/server/internal/version"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

type HealthCheck func(context.Context) error

type HealthHandlers struct {
	Config          config.Config
	DB              *gorm.DB
	RedisCheck      HealthCheck
	AdapterRegistry HealthCheck
}

type healthResponse struct {
	Status    string            `json:"status"`
	Checks    map[string]string `json:"checks,omitempty"`
	Version   version.Info      `json:"version"`
	Timestamp time.Time         `json:"timestamp"`
}

func (h HealthHandlers) Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/live", h.Live)
	r.Get("/ready", h.Ready)
	r.Get("/db", h.Database)
	r.Get("/redis", h.Redis)
	r.Get("/adapters", h.Adapters)
	r.Get("/version", h.Version)
	return r
}

func (h HealthHandlers) Live(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, healthResponse{
		Status:    "ok",
		Version:   version.BuildInfo(),
		Timestamp: time.Now().UTC(),
	})
}

func (h HealthHandlers) Ready(w http.ResponseWriter, r *http.Request) {
	checks := map[string]string{}
	status := http.StatusOK
	if err := database.Ping(r.Context(), h.DB); err != nil {
		checks["database"] = err.Error()
		status = http.StatusServiceUnavailable
	} else {
		checks["database"] = "ok"
	}
	if err := h.redisCheck()(r.Context()); err != nil {
		checks["redis"] = err.Error()
		status = http.StatusServiceUnavailable
	} else {
		checks["redis"] = "ok"
	}
	if err := h.adapterCheck()(r.Context()); err != nil {
		checks["adapter_registry"] = err.Error()
		status = http.StatusServiceUnavailable
	} else {
		checks["adapter_registry"] = "ok"
	}

	bodyStatus := "ok"
	if status != http.StatusOK {
		bodyStatus = "degraded"
	}
	WriteJSON(w, status, healthResponse{
		Status:    bodyStatus,
		Checks:    checks,
		Version:   version.BuildInfo(),
		Timestamp: time.Now().UTC(),
	})
}

func (h HealthHandlers) Database(w http.ResponseWriter, r *http.Request) {
	if err := database.Ping(r.Context(), h.DB); err != nil {
		WriteError(w, r, http.StatusServiceUnavailable, "DATABASE_UNAVAILABLE", "database readiness check failed", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h HealthHandlers) Redis(w http.ResponseWriter, r *http.Request) {
	if err := h.redisCheck()(r.Context()); err != nil {
		WriteError(w, r, http.StatusServiceUnavailable, "REDIS_UNAVAILABLE", "redis readiness check failed", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h HealthHandlers) Adapters(w http.ResponseWriter, r *http.Request) {
	if err := h.adapterCheck()(r.Context()); err != nil {
		WriteError(w, r, http.StatusServiceUnavailable, "ADAPTER_REGISTRY_UNAVAILABLE", "adapter registry check failed", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h HealthHandlers) Version(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, version.BuildInfo())
}

func (h HealthHandlers) redisCheck() HealthCheck {
	if h.RedisCheck != nil {
		return h.RedisCheck
	}
	return func(ctx context.Context) error {
		return redisplatform.Ping(ctx, h.Config.Redis)
	}
}

func (h HealthHandlers) adapterCheck() HealthCheck {
	if h.AdapterRegistry != nil {
		return h.AdapterRegistry
	}
	return func(context.Context) error { return nil }
}
