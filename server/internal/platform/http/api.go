package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"model-test-platform/server/internal/adapters"
	artifactstore "model-test-platform/server/internal/artifacts"
	"model-test-platform/server/internal/domain"
	catalogservice "model-test-platform/server/internal/domain/catalog"
	exportservice "model-test-platform/server/internal/domain/exports"
	probeservice "model-test-platform/server/internal/domain/probes"
	providerservice "model-test-platform/server/internal/domain/providers"
	reportservice "model-test-platform/server/internal/domain/reports"
	resultservice "model-test-platform/server/internal/domain/results"
	runservice "model-test-platform/server/internal/domain/runs"
	suiteservice "model-test-platform/server/internal/domain/suites"
	templateservice "model-test-platform/server/internal/domain/templates"
	"model-test-platform/server/internal/routing"
	"model-test-platform/server/internal/security"
)

type APIHandlers struct {
	DB               *gorm.DB
	Adapters         *adapters.Registry
	Cipher           *security.SecretCipher
	SecretResolver   catalogservice.SecretResolver
	KeyCheckEnqueuer providerservice.KeyCheckEnqueuer
	ExportEnqueuer   ExportEnqueuer
	RunJobEnqueuer   runservice.JobEnqueuer
	ArtifactStore    artifactstore.Store
}

type ExportEnqueuer interface {
	EnqueueExport(ctx context.Context, exportID uint64, requestID string) error
}

func (h APIHandlers) Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/overview", h.Overview)
	r.Get("/providers", h.ListProviders)
	r.Post("/providers", h.CreateProvider)
	r.Put("/providers/{providerID}", h.UpdateProvider)
	r.Post("/providers/{providerID}/disable", h.DisableProvider)
	r.Delete("/providers/{providerID}", h.DeleteProvider)
	r.Post("/providers/{providerID}/keys", h.CreateProviderKey)
	r.Get("/providers/{providerID}/models/discover", h.DiscoverProviderModels)
	r.Post("/providers/{providerID}/models/discover", h.DiscoverProviderModels)
	r.Get("/providers/{providerID}/models/discovery-runs", h.ListDiscoveryRuns)
	r.Get("/providers/{providerID}/keys", h.ListProviderKeys)
	r.Post("/providers/{providerID}/models", h.CreateManualModel)
	r.Put("/provider-keys/{keyID}", h.UpdateProviderKey)
	r.Post("/provider-keys/{keyID}/rotate", h.RotateProviderKey)
	r.Post("/provider-keys/{keyID}/disable", h.DisableProviderKey)
	r.Delete("/provider-keys/{keyID}", h.DeleteProviderKey)
	r.Post("/provider-keys/{keyID}/check", h.CheckProviderKey)
	r.Get("/models", h.ListModels)
	r.Get("/models/capabilities", h.CapabilityMatrix)
	r.Get("/models/discovery-runs", h.ListDiscoveryRuns)
	r.Put("/models/{modelID}", h.UpdateManualModel)
	r.Post("/models/{modelID}/probe", h.TriggerProbe)
	r.Get("/runtime/adapters", h.AdapterRuntime)
	r.Get("/fixtures", h.ListFixtures)
	r.Post("/fixtures", h.CreateFixture)
	r.Get("/fixtures/{fixtureID}", h.GetFixture)
	r.Put("/fixtures/{fixtureID}", h.UpdateFixture)
	r.Delete("/fixtures/{fixtureID}", h.DeleteFixture)
	r.Get("/test-cases", h.ListTestCases)
	r.Post("/test-cases", h.CreateTestCase)
	r.Get("/test-cases/{caseID}", h.GetTestCase)
	r.Put("/test-cases/{caseID}", h.UpdateTestCase)
	r.Delete("/test-cases/{caseID}", h.DeleteTestCase)
	r.Post("/test-case-versions/{versionID}/render", h.RenderTestCaseVersion)
	r.Get("/suites", h.ListSuites)
	r.Get("/suites/target-candidates", h.SuiteTargetCandidates)
	r.Post("/suites", h.CreateSuite)
	r.Get("/suites/{suiteID}", h.GetSuite)
	r.Put("/suites/{suiteID}", h.UpdateSuite)
	r.Delete("/suites/{suiteID}", h.DeleteSuite)
	r.Get("/suites/{suiteID}/preview", h.PreviewSuite)
	r.Post("/suites/{suiteID}/preview", h.PreviewSuite)
	r.Post("/suites/{suiteID}/runs", h.CreateSuiteRun)
	r.Get("/runs", h.ListRuns)
	r.Get("/runs/{runID}", h.GetRun)
	r.Get("/runs/{runID}/progress", h.RunProgress)
	r.Post("/runs/{runID}/{action}", h.RunAction)
	r.Get("/results", h.ListResults)
	r.Get("/artifacts/{artifactID}", h.DownloadArtifact)
	r.Get("/reports", h.ListReports)
	r.Post("/exports", h.CreateExport)
	return r
}

func (h APIHandlers) Overview(w http.ResponseWriter, r *http.Request) {
	if h.DB == nil {
		WriteJSON(w, http.StatusOK, overviewDTO{})
		return
	}
	ctx := r.Context()
	var activeProviders, activeKeys, availableModels, runningRuns int64
	_ = h.DB.WithContext(ctx).Model(&domain.Provider{}).Where("status = ? AND deleted_at IS NULL", domain.StatusActive).Count(&activeProviders).Error
	_ = h.DB.WithContext(ctx).Model(&domain.ProviderKey{}).Where("status = ? AND deleted_at IS NULL", domain.StatusActive).Count(&activeKeys).Error
	_ = h.DB.WithContext(ctx).Model(&domain.Model{}).Where("status = ? AND deleted_at IS NULL", domain.StatusActive).Count(&availableModels).Error
	_ = h.DB.WithContext(ctx).Model(&domain.Run{}).Where("status = ? AND deleted_at IS NULL", domain.RunRunning).Count(&runningRuns).Error

	var runs []domain.Run
	_ = h.DB.WithContext(ctx).Order("created_at desc").Limit(5).Find(&runs).Error
	var providers []domain.Provider
	_ = h.DB.WithContext(ctx).Order("updated_at desc").Limit(5).Find(&providers).Error
	var keys []domain.ProviderKey
	_ = h.DB.WithContext(ctx).Where("health_status <> ? OR status <> ?", domain.HealthHealthy, domain.StatusActive).Order("updated_at desc").Limit(5).Find(&keys).Error

	WriteJSON(w, http.StatusOK, overviewDTO{
		ActiveProviders:  int(activeProviders),
		ActiveKeys:       int(activeKeys),
		AvailableModels:  int(availableModels),
		RunningRuns:      int(runningRuns),
		PassRate:         0,
		FailureRate:      0,
		AvgLatencyMs:     0,
		EstimatedCostUSD: 0,
		ProviderHealth:   providerHealthDTOs(providers),
		FailureTrends:    []failureTrendDTO{},
		LatestRuns:       runDTOs(runs, nil, resultEnrichment{}),
		KeyIssues:        keyDTOs(keys),
	})
}

func (h APIHandlers) ListProviders(w http.ResponseWriter, r *http.Request) {
	var providers []domain.Provider
	if err := h.DB.WithContext(r.Context()).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).Order("created_at desc").Find(&providers).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "PROVIDER_LIST_FAILED", "failed to list providers", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, providerDTOs(h.DB.WithContext(r.Context()), providers))
}

type createProviderRequest struct {
	Name         string              `json:"name" validate:"required"`
	Kind         domain.ProtocolType `json:"kind" validate:"required"`
	BaseURL      string              `json:"baseUrl" validate:"required"`
	ProxyURL     string              `json:"proxyUrl"`
	TimeoutMs    int                 `json:"timeoutMs"`
	RatePolicy   string              `json:"ratePolicy"`
	RateConfig   map[string]any      `json:"rateConfig"`
	BudgetPolicy map[string]any      `json:"budgetPolicy"`
	Metadata     map[string]any      `json:"metadata"`
	Status       domain.Status       `json:"status"`
}

func (h APIHandlers) CreateProvider(w http.ResponseWriter, r *http.Request) {
	var input createProviderRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER", "invalid provider payload", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	provider, err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).CreateProvider(r.Context(), providerservice.CreateProviderInput{
		Name:          fallbackSlug(input.Name),
		DisplayName:   input.Name,
		Protocol:      input.Kind,
		BaseURL:       input.BaseURL,
		ProxyURL:      optionalString(input.ProxyURL),
		TimeoutMillis: input.TimeoutMs,
		RatePolicy:    displayPolicyMap(input.RatePolicy, input.RateConfig),
		BudgetPolicy:  input.BudgetPolicy,
		Metadata:      input.Metadata,
		Actor:         "console",
		RequestID:     requestID,
	})
	if err != nil {
		WriteError(w, r, providerErrorStatus(err), "PROVIDER_CREATE_FAILED", "failed to create provider", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusCreated, toProviderDTO(h.DB.WithContext(r.Context()), *provider))
}

func (h APIHandlers) UpdateProvider(w http.ResponseWriter, r *http.Request) {
	providerID, err := parseUintParam(chi.URLParam(r, "providerID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_ID", "invalid provider id", map[string]any{"reason": err.Error()})
		return
	}
	var input createProviderRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER", "invalid provider payload", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	name := fallbackSlug(input.Name)
	displayName := input.Name
	protocol := input.Kind
	baseURL := input.BaseURL
	timeout := input.TimeoutMs
	var status *domain.Status
	if input.Status != "" {
		status = &input.Status
	}
	provider, err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).UpdateProvider(r.Context(), providerservice.UpdateProviderInput{
		ID:            providerID,
		Name:          &name,
		DisplayName:   &displayName,
		Protocol:      &protocol,
		BaseURL:       &baseURL,
		ProxyURL:      stringPtr(input.ProxyURL),
		TimeoutMillis: &timeout,
		RatePolicy:    displayPolicyMap(input.RatePolicy, input.RateConfig),
		BudgetPolicy:  input.BudgetPolicy,
		Metadata:      input.Metadata,
		Status:        status,
		Actor:         "console",
		RequestID:     requestID,
	})
	if err != nil {
		WriteError(w, r, providerErrorStatus(err), "PROVIDER_UPDATE_FAILED", "failed to update provider", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, toProviderDTO(h.DB.WithContext(r.Context()), *provider))
}

func (h APIHandlers) DisableProvider(w http.ResponseWriter, r *http.Request) {
	providerID, err := parseUintParam(chi.URLParam(r, "providerID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_ID", "invalid provider id", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	provider, err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).DisableProvider(r.Context(), providerID, "console", requestID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "PROVIDER_DISABLE_FAILED", "failed to disable provider", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, toProviderDTO(h.DB.WithContext(r.Context()), *provider))
}

func (h APIHandlers) DeleteProvider(w http.ResponseWriter, r *http.Request) {
	providerID, err := parseUintParam(chi.URLParam(r, "providerID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_ID", "invalid provider id", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	if err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).DeleteProvider(r.Context(), providerID, "console", requestID); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "PROVIDER_DELETE_FAILED", "failed to delete provider", map[string]any{"reason": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h APIHandlers) ListProviderKeys(w http.ResponseWriter, r *http.Request) {
	providerID := chi.URLParam(r, "providerID")
	query := h.DB.WithContext(r.Context()).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).Order("created_at desc")
	if providerID != "" && providerID != "all" {
		query = query.Where("provider_id = ?", providerID)
	}
	var keys []domain.ProviderKey
	if err := query.Find(&keys).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "KEY_LIST_FAILED", "failed to list provider keys", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, keyDTOs(keys))
}

type createProviderKeyRequest struct {
	Name         string         `json:"name"`
	Secret       string         `json:"secret" validate:"required"`
	Owner        string         `json:"owner"`
	Labels       map[string]any `json:"labels"`
	RatePolicy   map[string]any `json:"ratePolicy"`
	BudgetPolicy map[string]any `json:"budgetPolicy"`
	Metadata     map[string]any `json:"metadata"`
}

func (h APIHandlers) CreateProviderKey(w http.ResponseWriter, r *http.Request) {
	providerID, err := parseUintParam(chi.URLParam(r, "providerID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_ID", "invalid provider id", map[string]any{"reason": err.Error()})
		return
	}
	var input createProviderKeyRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_KEY", "invalid provider key payload", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	key, err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).AddKey(r.Context(), providerservice.AddKeyInput{
		ProviderID:   providerID,
		Name:         firstNonEmpty(input.Name, "default"),
		Secret:       input.Secret,
		Owner:        input.Owner,
		Labels:       input.Labels,
		RatePolicy:   input.RatePolicy,
		BudgetPolicy: input.BudgetPolicy,
		Metadata:     input.Metadata,
		Actor:        "console",
		RequestID:    requestID,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "KEY_CREATE_FAILED", "failed to create provider key", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusCreated, toKeyDTO(*key))
}

type updateProviderKeyRequest struct {
	Name         *string        `json:"name"`
	Owner        *string        `json:"owner"`
	Labels       map[string]any `json:"labels"`
	RatePolicy   map[string]any `json:"ratePolicy"`
	BudgetPolicy map[string]any `json:"budgetPolicy"`
	Metadata     map[string]any `json:"metadata"`
	Status       *domain.Status `json:"status"`
}

func (h APIHandlers) UpdateProviderKey(w http.ResponseWriter, r *http.Request) {
	keyID, err := parseUintParam(chi.URLParam(r, "keyID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_KEY_ID", "invalid key id", map[string]any{"reason": err.Error()})
		return
	}
	var input updateProviderKeyRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_KEY", "invalid provider key payload", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	key, err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).UpdateKey(r.Context(), providerservice.UpdateKeyInput{
		ID:           keyID,
		Name:         input.Name,
		Owner:        input.Owner,
		Labels:       input.Labels,
		RatePolicy:   input.RatePolicy,
		BudgetPolicy: input.BudgetPolicy,
		Metadata:     input.Metadata,
		Status:       input.Status,
		Actor:        "console",
		RequestID:    requestID,
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			WriteError(w, r, http.StatusNotFound, "KEY_NOT_FOUND", "provider key not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "KEY_UPDATE_FAILED", "failed to update provider key", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, toKeyDTO(*key))
}

type rotateProviderKeyRequest struct {
	Secret string `json:"secret" validate:"required"`
}

func (h APIHandlers) RotateProviderKey(w http.ResponseWriter, r *http.Request) {
	keyID, err := parseUintParam(chi.URLParam(r, "keyID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_KEY_ID", "invalid key id", map[string]any{"reason": err.Error()})
		return
	}
	var input rotateProviderKeyRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_KEY_ROTATION", "invalid key rotation payload", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	if err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).RotateKey(r.Context(), keyID, input.Secret, "console", requestID); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "KEY_ROTATE_FAILED", "failed to rotate provider key", map[string]any{"reason": err.Error()})
		return
	}
	var key domain.ProviderKey
	if err := h.DB.WithContext(r.Context()).First(&key, keyID).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "KEY_LOAD_FAILED", "failed to load provider key", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, toKeyDTO(key))
}

func (h APIHandlers) DisableProviderKey(w http.ResponseWriter, r *http.Request) {
	keyID, err := parseUintParam(chi.URLParam(r, "keyID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_KEY_ID", "invalid key id", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	if err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).DisableKey(r.Context(), keyID, "console", requestID); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "KEY_DISABLE_FAILED", "failed to disable provider key", map[string]any{"reason": err.Error()})
		return
	}
	var key domain.ProviderKey
	if err := h.DB.WithContext(r.Context()).First(&key, keyID).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "KEY_LOAD_FAILED", "failed to load provider key", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, toKeyDTO(key))
}

func (h APIHandlers) DeleteProviderKey(w http.ResponseWriter, r *http.Request) {
	keyID, err := parseUintParam(chi.URLParam(r, "keyID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_KEY_ID", "invalid key id", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	if err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).DeleteKey(r.Context(), keyID, "console", requestID); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "KEY_DELETE_FAILED", "failed to delete provider key", map[string]any{"reason": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h APIHandlers) CheckProviderKey(w http.ResponseWriter, r *http.Request) {
	keyID, err := parseUintParam(chi.URLParam(r, "keyID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_KEY_ID", "invalid key id", map[string]any{"reason": err.Error()})
		return
	}
	key, err := providerservice.NewService(h.DB, h.Cipher, h.KeyCheckEnqueuer).TriggerKeyCheck(r.Context(), keyID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			WriteError(w, r, http.StatusNotFound, "KEY_NOT_FOUND", "provider key not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "KEY_CHECK_FAILED", "failed to queue key check", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusAccepted, toKeyDTO(*key))
}

func (h APIHandlers) loadProviderKey(w http.ResponseWriter, r *http.Request) (*domain.ProviderKey, bool) {
	var key domain.ProviderKey
	if err := h.DB.WithContext(r.Context()).First(&key, chi.URLParam(r, "keyID")).Error; err != nil {
		WriteError(w, r, http.StatusNotFound, "KEY_NOT_FOUND", "provider key not found", nil)
		return nil, false
	}
	return &key, true
}

func (h APIHandlers) ListModels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var models []domain.Model
	if err := h.DB.WithContext(ctx).Order("updated_at desc").Find(&models).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "MODEL_LIST_FAILED", "failed to list models", map[string]any{"reason": err.Error()})
		return
	}
	providersByID := map[uint64]domain.Provider{}
	var providers []domain.Provider
	_ = h.DB.WithContext(ctx).Find(&providers).Error
	for _, provider := range providers {
		providersByID[provider.ID] = provider
	}
	caps := map[uint64][]domain.ModelCapability{}
	var capabilities []domain.ModelCapability
	_ = h.DB.WithContext(ctx).Find(&capabilities).Error
	for _, capability := range capabilities {
		caps[capability.ModelID] = append(caps[capability.ModelID], capability)
	}
	profilePresets, err := h.loadModelCallProfiles(ctx, providerIDSetFromModels(models), modelIDSetFromModels(models))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "MODEL_PROFILE_LOAD_FAILED", "failed to load model call profiles", map[string]any{"reason": err.Error()})
		return
	}
	var discoveryRuns []domain.DiscoveryRun
	_ = h.DB.WithContext(ctx).Order("started_at desc").Limit(20).Find(&discoveryRuns).Error
	WriteJSON(w, http.StatusOK, map[string]any{
		"models":        h.modelDTOs(models, providersByID, caps, profilePresets),
		"discoveryRuns": discoveryRunDTOs(discoveryRuns, providerNamesFromMap(providersByID)),
	})
}

func (h APIHandlers) AdapterRuntime(w http.ResponseWriter, r *http.Request) {
	if h.Adapters == nil {
		WriteJSON(w, http.StatusOK, map[string]any{"adapters": []adapterRuntimeDTO{}})
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"adapters": adapterRuntimeDTOs(h.Adapters.SupportMatrix())})
}

func (h APIHandlers) SuiteTargetCandidates(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	selectors := selectorsFromQuery(r)
	requestedCapabilities := queryCapabilities(r)

	var providers []domain.Provider
	if err := h.DB.WithContext(ctx).Where("deleted_at IS NULL").Find(&providers).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "PROVIDER_LIST_FAILED", "failed to list providers", map[string]any{"reason": err.Error()})
		return
	}
	providersByID := map[uint64]domain.Provider{}
	for _, provider := range providers {
		if selectorAllowsProvider(provider, selectors) {
			providersByID[provider.ID] = provider
		}
	}

	var keys []domain.ProviderKey
	if err := h.DB.WithContext(ctx).Where("deleted_at IS NULL").Find(&keys).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "KEY_LIST_FAILED", "failed to list provider keys", map[string]any{"reason": err.Error()})
		return
	}
	keyCountByProvider := map[uint64]int{}
	for _, key := range keys {
		if key.Status != domain.StatusActive || key.HealthStatus == domain.HealthUnhealthy {
			continue
		}
		if _, ok := providersByID[key.ProviderID]; !ok {
			continue
		}
		if !selectorAllowsKey(key, selectors) {
			continue
		}
		keyCountByProvider[key.ProviderID]++
	}

	var models []domain.Model
	if err := h.DB.WithContext(ctx).Where("deleted_at IS NULL").Find(&models).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "MODEL_LIST_FAILED", "failed to list models", map[string]any{"reason": err.Error()})
		return
	}
	var capabilities []domain.ModelCapability
	if err := h.DB.WithContext(ctx).Where("deleted_at IS NULL").Find(&capabilities).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "MODEL_CAPABILITY_LIST_FAILED", "failed to list model capabilities", map[string]any{"reason": err.Error()})
		return
	}
	capsByModel := map[uint64][]domain.ModelCapability{}
	for _, capability := range capabilities {
		capsByModel[capability.ModelID] = append(capsByModel[capability.ModelID], capability)
	}
	providerIDs := map[uint64]struct{}{}
	modelIDs := map[uint64]struct{}{}
	for _, model := range models {
		if _, ok := providersByID[model.ProviderID]; !ok {
			continue
		}
		providerIDs[model.ProviderID] = struct{}{}
		modelIDs[model.ID] = struct{}{}
	}
	profilePresets, err := h.loadModelCallProfiles(ctx, providerIDs, modelIDs)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "MODEL_PROFILE_LOAD_FAILED", "failed to load model call profiles", map[string]any{"reason": err.Error()})
		return
	}

	candidates := make([]suiteTargetCandidateDTO, 0, len(models))
	for _, model := range models {
		provider, ok := providersByID[model.ProviderID]
		if !ok {
			continue
		}
		if !selectorAllowsModel(model, selectors) {
			continue
		}
		candidate := h.suiteTargetCandidate(provider, model, capsByModel[model.ID], keyCountByProvider[model.ProviderID], requestedCapabilities, profilePresets)
		if !queryRunnableAllowed(r, candidate.Runnable) {
			continue
		}
		candidates = append(candidates, candidate)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].ProviderName != candidates[j].ProviderName {
			return candidates[i].ProviderName < candidates[j].ProviderName
		}
		if candidates[i].Brand != candidates[j].Brand {
			return candidates[i].Brand < candidates[j].Brand
		}
		if candidates[i].Family != candidates[j].Family {
			return candidates[i].Family < candidates[j].Family
		}
		return candidates[i].ModelID < candidates[j].ModelID
	})

	WriteJSON(w, http.StatusOK, suiteTargetCandidatesDTO{
		Models:   candidates,
		Groups:   suiteTargetGroups(candidates),
		Summary:  suiteTargetSummary(candidates),
		Adapters: adapterRuntimeDTOsFromRegistry(h.Adapters),
	})
}

func (h APIHandlers) ListDiscoveryRuns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := h.DB.WithContext(ctx).Order("started_at desc").Limit(100)
	if raw := chi.URLParam(r, "providerID"); raw != "" {
		providerID, err := parseUintParam(raw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_ID", "invalid provider id", map[string]any{"reason": err.Error()})
			return
		}
		query = query.Where("provider_id = ?", providerID)
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("provider_id")); raw != "" {
		providerID, err := parseUintParam(raw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_ID", "invalid provider id", map[string]any{"reason": err.Error()})
			return
		}
		query = query.Where("provider_id = ?", providerID)
	}
	if raw := strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("provider_key_id"), r.URL.Query().Get("providerKeyId"))); raw != "" {
		keyID, err := parseUintParam(raw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_KEY_ID", "invalid provider key id", map[string]any{"reason": err.Error()})
			return
		}
		query = query.Where("provider_key_id = ?", keyID)
	}
	if status := strings.TrimSpace(r.URL.Query().Get("status")); status != "" {
		query = query.Where("status = ?", status)
	}
	var runs []domain.DiscoveryRun
	if err := query.Find(&runs).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "DISCOVERY_HISTORY_FAILED", "failed to list discovery runs", map[string]any{"reason": err.Error()})
		return
	}
	providerNames := map[uint64]string{}
	var providers []domain.Provider
	_ = h.DB.WithContext(ctx).Find(&providers).Error
	for _, provider := range providers {
		providerNames[provider.ID] = displayProviderName(provider)
	}
	WriteJSON(w, http.StatusOK, discoveryRunDTOs(runs, providerNames))
}

func (h APIHandlers) DiscoverProviderModels(w http.ResponseWriter, r *http.Request) {
	providerID, err := parseUintParam(chi.URLParam(r, "providerID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_ID", "invalid provider id", map[string]any{"reason": err.Error()})
		return
	}
	var providerKeyID *uint64
	if raw := strings.TrimSpace(r.URL.Query().Get("provider_key_id")); raw != "" {
		value, err := parseUintParam(raw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_KEY_ID", "invalid provider key id", map[string]any{"reason": err.Error()})
			return
		}
		providerKeyID = &value
	}
	run, err := catalogservice.NewService(h.DB, h.Adapters, h.SecretResolver).DiscoverModels(r.Context(), catalogservice.DiscoverInput{
		ProviderID:    providerID,
		ProviderKeyID: providerKeyID,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "DISCOVERY_FAILED", "failed to discover models", map[string]any{"reason": err.Error()})
		return
	}
	providerNames := map[uint64]string{}
	var provider domain.Provider
	if err := h.DB.WithContext(r.Context()).First(&provider, providerID).Error; err == nil {
		providerNames[provider.ID] = displayProviderName(provider)
	}
	WriteJSON(w, http.StatusAccepted, discoveryRunDTOs([]domain.DiscoveryRun{*run}, providerNames)[0])
}

func (h APIHandlers) CapabilityMatrix(w http.ResponseWriter, r *http.Request) {
	query, err := parseCapabilityMatrixQuery(r)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_CAPABILITY_QUERY", "invalid capability matrix query", map[string]any{"reason": err.Error()})
		return
	}
	rows, err := catalogservice.NewService(h.DB, h.Adapters, h.SecretResolver).CapabilityMatrix(r.Context(), query)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "CAPABILITY_MATRIX_FAILED", "failed to load capability matrix", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, capabilityMatrixDTOs(rows))
}

type triggerProbeRequest struct {
	ProviderKeyID *uint64           `json:"providerKeyId"`
	Capability    domain.Capability `json:"capability"`
	Payload       map[string]any    `json:"payload"`
	Reason        string            `json:"reason"`
}

func (h APIHandlers) TriggerProbe(w http.ResponseWriter, r *http.Request) {
	modelID, err := parseUintParam(chi.URLParam(r, "modelID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_MODEL_ID", "invalid model id", map[string]any{"reason": err.Error()})
		return
	}
	var input triggerProbeRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
			WriteError(w, r, http.StatusBadRequest, "INVALID_PROBE", "invalid probe payload", map[string]any{"reason": err.Error()})
			return
		}
	}
	if input.Capability == "" {
		input.Capability = domain.CapabilityChat
	}
	result, err := probeservice.NewService(h.DB, h.Adapters, h.SecretResolver).Trigger(r.Context(), probeservice.TriggerInput{
		ModelID:       modelID,
		ProviderKeyID: input.ProviderKeyID,
		Capability:    input.Capability,
		Payload:       input.Payload,
		Actor:         "console",
		Reason:        input.Reason,
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			WriteError(w, r, http.StatusNotFound, "MODEL_NOT_FOUND", "model or probe key not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "PROBE_FAILED", "failed to probe model capability", map[string]any{"reason": err.Error()})
		return
	}
	var capabilities []domain.ModelCapability
	if err := h.DB.WithContext(r.Context()).Where("model_id = ?", result.Model.ID).Find(&capabilities).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "MODEL_CAPABILITY_LOAD_FAILED", "failed to load model capabilities", map[string]any{"reason": err.Error()})
		return
	}
	profilePreset := h.loadModelCallProfile(r.Context(), result.Provider.ID, result.Model.ID, input.Capability)
	var profilePresets []domain.ModelCallProfile
	if profilePreset != nil {
		profilePresets = []domain.ModelCallProfile{*profilePreset}
	}
	WriteJSON(w, http.StatusAccepted, h.toModelDTO(result.Model, result.Provider, capabilities, profilePresets))
}

type manualPricingRequest struct {
	Currency             string         `json:"currency"`
	InputTokenUnitPrice  *float64       `json:"inputTokenUnitPrice"`
	OutputTokenUnitPrice *float64       `json:"outputTokenUnitPrice"`
	ImageUnitPrice       *float64       `json:"imageUnitPrice"`
	AudioSecondUnitPrice *float64       `json:"audioSecondUnitPrice"`
	VideoSecondUnitPrice *float64       `json:"videoSecondUnitPrice"`
	Details              map[string]any `json:"details"`
}

type createManualModelRequest struct {
	ExternalModelID string                `json:"externalModelId"`
	ModelID         string                `json:"modelId"`
	DisplayName     string                `json:"displayName"`
	Owner           string                `json:"owner"`
	Family          string                `json:"family"`
	Status          domain.Status         `json:"status"`
	AdapterOverride string                `json:"adapterOverride"`
	ContextWindow   *int                  `json:"contextWindow"`
	Modalities      []string              `json:"modalities"`
	Metadata        map[string]any        `json:"metadata"`
	Capabilities    []domain.Capability   `json:"capabilities"`
	Pricing         *manualPricingRequest `json:"pricing"`
}

type updateManualModelRequest struct {
	ExternalModelID *string               `json:"externalModelId"`
	ModelID         *string               `json:"modelId"`
	DisplayName     *string               `json:"displayName"`
	Owner           *string               `json:"owner"`
	Family          *string               `json:"family"`
	Status          *domain.Status        `json:"status"`
	AdapterOverride *string               `json:"adapterOverride"`
	ContextWindow   *int                  `json:"contextWindow"`
	Modalities      []string              `json:"modalities"`
	Metadata        map[string]any        `json:"metadata"`
	Capabilities    []domain.Capability   `json:"capabilities"`
	Pricing         *manualPricingRequest `json:"pricing"`
}

func (h APIHandlers) CreateManualModel(w http.ResponseWriter, r *http.Request) {
	providerID, err := parseUintParam(chi.URLParam(r, "providerID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_PROVIDER_ID", "invalid provider id", map[string]any{"reason": err.Error()})
		return
	}
	var input createManualModelRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_MODEL", "invalid manual model payload", map[string]any{"reason": err.Error()})
		return
	}
	externalID := firstNonEmpty(input.ExternalModelID, input.ModelID)
	model, err := catalogservice.NewService(h.DB, h.Adapters, h.SecretResolver).CreateManualModel(r.Context(), catalogservice.CreateManualModelInput{
		ProviderID:      providerID,
		ExternalID:      externalID,
		DisplayName:     input.DisplayName,
		Owner:           input.Owner,
		Family:          input.Family,
		Status:          input.Status,
		AdapterOverride: input.AdapterOverride,
		ContextWindow:   input.ContextWindow,
		Modalities:      input.Modalities,
		Metadata:        input.Metadata,
		Capabilities:    input.Capabilities,
		Pricing:         toManualPricingInput(input.Pricing),
	})
	if err != nil {
		writeDomainError(w, r, err, "MODEL_CREATE_FAILED", "failed to create manual model")
		return
	}
	WriteJSON(w, http.StatusCreated, h.modelDTO(r.Context(), *model))
}

func (h APIHandlers) UpdateManualModel(w http.ResponseWriter, r *http.Request) {
	modelID, err := parseUintParam(chi.URLParam(r, "modelID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_MODEL_ID", "invalid model id", map[string]any{"reason": err.Error()})
		return
	}
	var input updateManualModelRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_MODEL", "invalid manual model payload", map[string]any{"reason": err.Error()})
		return
	}
	externalID := input.ExternalModelID
	if externalID == nil {
		externalID = input.ModelID
	}
	model, err := catalogservice.NewService(h.DB, h.Adapters, h.SecretResolver).UpdateManualModel(r.Context(), catalogservice.UpdateManualModelInput{
		ID:              modelID,
		ExternalID:      externalID,
		DisplayName:     input.DisplayName,
		Owner:           input.Owner,
		Family:          input.Family,
		Status:          input.Status,
		AdapterOverride: input.AdapterOverride,
		ContextWindow:   input.ContextWindow,
		Modalities:      input.Modalities,
		Metadata:        input.Metadata,
		Capabilities:    input.Capabilities,
		Pricing:         toManualPricingInput(input.Pricing),
	})
	if err != nil {
		writeDomainError(w, r, err, "MODEL_UPDATE_FAILED", "failed to update manual model")
		return
	}
	WriteJSON(w, http.StatusOK, h.modelDTO(r.Context(), *model))
}

func (h APIHandlers) loadProbeModel(w http.ResponseWriter, r *http.Request) (*domain.Model, bool) {
	var model domain.Model
	if err := h.DB.WithContext(r.Context()).First(&model, chi.URLParam(r, "modelID")).Error; err != nil {
		WriteError(w, r, http.StatusNotFound, "MODEL_NOT_FOUND", "model not found", nil)
		return nil, false
	}
	return &model, true
}

func (h APIHandlers) ListSuites(w http.ResponseWriter, r *http.Request) {
	records, err := suiteservice.NewService(h.DB, h.ArtifactStore).ListSuites(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "SUITE_LIST_FAILED", "failed to list suites", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, h.suiteDTOs(r.Context(), records))
}

type fixtureRequest struct {
	Name        string         `json:"name"`
	Kind        string         `json:"kind"`
	Content     any            `json:"content"`
	SourceURL   string         `json:"sourceUrl"`
	Metadata    map[string]any `json:"metadata"`
	ObjectKey   string         `json:"objectKey"`
	ObjectURI   string         `json:"objectUri"`
	Checksum    string         `json:"checksum"`
	SizeBytes   int64          `json:"sizeBytes"`
	ArtifactID  *uint64        `json:"artifactId"`
	ContentType string         `json:"contentType"`
	Body        io.Reader
}

type assertionRequest struct {
	Kind      string         `json:"kind"`
	Path      string         `json:"path"`
	Expected  any            `json:"expected"`
	Config    map[string]any `json:"config"`
	SortOrder int            `json:"sortOrder"`
}

type testCaseRequest struct {
	Name            string             `json:"name"`
	Description     string             `json:"description"`
	Status          *domain.Status     `json:"status"`
	Capability      domain.Capability  `json:"capability"`
	RequestTemplate any                `json:"requestTemplate"`
	FixtureRefs     map[string]any     `json:"fixtureRefs"`
	Assertions      []assertionRequest `json:"assertions"`
	TimeoutMillis   int                `json:"timeoutMillis"`
	TimeoutMs       int                `json:"timeoutMs"`
	Tags            map[string]any     `json:"tags"`
	CostWeight      float64            `json:"costWeight"`
	Metadata        map[string]any     `json:"metadata"`
	CreatedBy       string             `json:"createdBy"`
}

type suiteCaseRequest struct {
	TestCaseID        uint64                         `json:"testCaseId"`
	TestCaseVersionID uint64                         `json:"testCaseVersionId"`
	VersionBinding    domain.SuiteCaseVersionBinding `json:"versionBinding"`
	SortOrder         int                            `json:"sortOrder"`
}

type suiteRequest struct {
	Name              string             `json:"name"`
	Description       string             `json:"description"`
	Status            *domain.Status     `json:"status"`
	Tags              map[string]any     `json:"tags"`
	Metadata          map[string]any     `json:"metadata"`
	CaseSelectors     map[string]any     `json:"caseSelectors"`
	TargetSelectors   map[string]any     `json:"targetSelectors"`
	Schedule          map[string]any     `json:"schedule"`
	ConcurrencyPolicy map[string]any     `json:"concurrencyPolicy"`
	BudgetPolicy      map[string]any     `json:"budgetPolicy"`
	Cases             []suiteCaseRequest `json:"cases"`
	CreatedBy         string             `json:"createdBy"`
}

type previewSuiteRequest struct {
	TargetSelectors map[string]any `json:"targetSelectors"`
	CaseSelectors   map[string]any `json:"caseSelectors"`
	PreviewID       string         `json:"previewId"`
}

type createSuiteRunRequest struct {
	Name            string         `json:"name"`
	InitiatedBy     string         `json:"initiatedBy"`
	TargetSelectors map[string]any `json:"targetSelectors"`
	CaseSelectors   map[string]any `json:"caseSelectors"`
	PreviewID       string         `json:"previewId"`
	Runtime         map[string]any `json:"runtime"`
	ExecutionHints  map[string]any `json:"executionHints"`
	BudgetPolicy    map[string]any `json:"budgetPolicy"`
}

type renderTemplateRequest struct {
	ModelID       uint64         `json:"modelId"`
	ProviderID    uint64         `json:"providerId"`
	ProviderKeyID uint64         `json:"providerKeyId"`
	SuiteID       uint64         `json:"suiteId"`
	Runtime       map[string]any `json:"runtime"`
	Fixtures      map[string]any `json:"fixtures"`
}

func (h APIHandlers) ListFixtures(w http.ResponseWriter, r *http.Request) {
	fixtures, err := suiteservice.NewService(h.DB, h.ArtifactStore).ListFixtures(r.Context(), r.URL.Query().Get("kind"))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "FIXTURE_LIST_FAILED", "failed to list fixtures", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, fixtureDTOs(fixtures))
}

func (h APIHandlers) CreateFixture(w http.ResponseWriter, r *http.Request) {
	input, err := decodeFixtureRequest(r)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_FIXTURE", "invalid fixture payload", map[string]any{"reason": err.Error()})
		return
	}
	fixture, err := suiteservice.NewService(h.DB, h.ArtifactStore).CreateFixture(r.Context(), suiteservice.CreateFixtureInput{
		Name:        input.Name,
		Kind:        input.Kind,
		Content:     input.Content,
		SourceURL:   input.SourceURL,
		Metadata:    input.Metadata,
		ObjectKey:   input.ObjectKey,
		ObjectURI:   input.ObjectURI,
		Checksum:    input.Checksum,
		SizeBytes:   input.SizeBytes,
		ArtifactID:  input.ArtifactID,
		ContentType: input.ContentType,
		Body:        input.Body,
	})
	if err != nil {
		writeDomainError(w, r, err, "FIXTURE_CREATE_FAILED", "failed to create fixture")
		return
	}
	WriteJSON(w, http.StatusCreated, toFixtureDTO(*fixture))
}

func (h APIHandlers) GetFixture(w http.ResponseWriter, r *http.Request) {
	fixtureID, err := parseUintParam(chi.URLParam(r, "fixtureID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_FIXTURE_ID", "invalid fixture id", map[string]any{"reason": err.Error()})
		return
	}
	fixture, err := suiteservice.NewService(h.DB, h.ArtifactStore).GetFixture(r.Context(), fixtureID)
	if err != nil {
		writeDomainError(w, r, err, "FIXTURE_LOAD_FAILED", "failed to load fixture")
		return
	}
	WriteJSON(w, http.StatusOK, toFixtureDTO(*fixture))
}

func (h APIHandlers) UpdateFixture(w http.ResponseWriter, r *http.Request) {
	fixtureID, err := parseUintParam(chi.URLParam(r, "fixtureID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_FIXTURE_ID", "invalid fixture id", map[string]any{"reason": err.Error()})
		return
	}
	input, err := decodeFixtureRequest(r)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_FIXTURE", "invalid fixture payload", map[string]any{"reason": err.Error()})
		return
	}
	name := optionalString(input.Name)
	kind := optionalString(input.Kind)
	sourceURL := optionalString(input.SourceURL)
	objectURI := optionalString(input.ObjectURI)
	checksum := optionalString(input.Checksum)
	sizeBytes := optionalInt64(input.SizeBytes)
	fixture, err := suiteservice.NewService(h.DB, h.ArtifactStore).UpdateFixture(r.Context(), fixtureID, suiteservice.UpdateFixtureInput{
		Name:        name,
		Kind:        kind,
		Content:     input.Content,
		ContentSet:  input.Content != nil,
		SourceURL:   sourceURL,
		Metadata:    input.Metadata,
		ObjectKey:   input.ObjectKey,
		ContentType: input.ContentType,
		ObjectURI:   objectURI,
		Checksum:    checksum,
		SizeBytes:   sizeBytes,
		ArtifactID:  input.ArtifactID,
		Body:        input.Body,
	})
	if err != nil {
		writeDomainError(w, r, err, "FIXTURE_UPDATE_FAILED", "failed to update fixture")
		return
	}
	WriteJSON(w, http.StatusOK, toFixtureDTO(*fixture))
}

func (h APIHandlers) DeleteFixture(w http.ResponseWriter, r *http.Request) {
	fixtureID, err := parseUintParam(chi.URLParam(r, "fixtureID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_FIXTURE_ID", "invalid fixture id", map[string]any{"reason": err.Error()})
		return
	}
	if err := suiteservice.NewService(h.DB, h.ArtifactStore).DeleteFixture(r.Context(), fixtureID); err != nil {
		writeDomainError(w, r, err, "FIXTURE_DELETE_FAILED", "failed to delete fixture")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h APIHandlers) ListTestCases(w http.ResponseWriter, r *http.Request) {
	cases, err := suiteservice.NewService(h.DB, h.ArtifactStore).ListTestCases(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "TEST_CASE_LIST_FAILED", "failed to list test cases", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, h.testCaseDTOs(r.Context(), cases))
}

func (h APIHandlers) CreateTestCase(w http.ResponseWriter, r *http.Request) {
	var input testCaseRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_TEST_CASE", "invalid test case payload", map[string]any{"reason": err.Error()})
		return
	}
	record, err := suiteservice.NewService(h.DB, h.ArtifactStore).CreateTestCase(r.Context(), suiteservice.CreateTestCaseInput{
		Name:            input.Name,
		Description:     input.Description,
		Capability:      input.Capability,
		RequestTemplate: input.RequestTemplate,
		FixtureRefs:     input.FixtureRefs,
		Assertions:      assertionInputs(input.Assertions),
		TimeoutMillis:   firstPositive(input.TimeoutMillis, input.TimeoutMs),
		Tags:            input.Tags,
		CostWeight:      input.CostWeight,
		Metadata:        input.Metadata,
		CreatedBy:       firstNonEmpty(input.CreatedBy, "console"),
	})
	if err != nil {
		writeDomainError(w, r, err, "TEST_CASE_CREATE_FAILED", "failed to create test case")
		return
	}
	WriteJSON(w, http.StatusCreated, toTestCaseRecordDTO(*record))
}

func (h APIHandlers) GetTestCase(w http.ResponseWriter, r *http.Request) {
	caseID, err := parseUintParam(chi.URLParam(r, "caseID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_TEST_CASE_ID", "invalid test case id", map[string]any{"reason": err.Error()})
		return
	}
	record, err := suiteservice.NewService(h.DB, h.ArtifactStore).GetTestCase(r.Context(), caseID)
	if err != nil {
		writeDomainError(w, r, err, "TEST_CASE_LOAD_FAILED", "failed to load test case")
		return
	}
	WriteJSON(w, http.StatusOK, toTestCaseRecordDTO(*record))
}

func (h APIHandlers) UpdateTestCase(w http.ResponseWriter, r *http.Request) {
	caseID, err := parseUintParam(chi.URLParam(r, "caseID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_TEST_CASE_ID", "invalid test case id", map[string]any{"reason": err.Error()})
		return
	}
	var input testCaseRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_TEST_CASE", "invalid test case payload", map[string]any{"reason": err.Error()})
		return
	}
	name := optionalString(input.Name)
	description := optionalString(input.Description)
	capability := optionalCapability(input.Capability)
	timeout := optionalInt(firstPositive(input.TimeoutMillis, input.TimeoutMs))
	costWeight := optionalFloat(input.CostWeight)
	record, err := suiteservice.NewService(h.DB, h.ArtifactStore).UpdateTestCase(r.Context(), suiteservice.UpdateTestCaseInput{
		ID:                 caseID,
		Name:               name,
		Description:        description,
		Status:             input.Status,
		Capability:         capability,
		RequestTemplate:    input.RequestTemplate,
		RequestTemplateSet: input.RequestTemplate != nil,
		FixtureRefs:        input.FixtureRefs,
		Assertions:         assertionInputs(input.Assertions),
		AssertionsSet:      input.Assertions != nil,
		TimeoutMillis:      timeout,
		Tags:               input.Tags,
		CostWeight:         costWeight,
		Metadata:           input.Metadata,
		CreatedBy:          firstNonEmpty(input.CreatedBy, "console"),
	})
	if err != nil {
		writeDomainError(w, r, err, "TEST_CASE_UPDATE_FAILED", "failed to update test case")
		return
	}
	WriteJSON(w, http.StatusOK, toTestCaseRecordDTO(*record))
}

func (h APIHandlers) DeleteTestCase(w http.ResponseWriter, r *http.Request) {
	caseID, err := parseUintParam(chi.URLParam(r, "caseID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_TEST_CASE_ID", "invalid test case id", map[string]any{"reason": err.Error()})
		return
	}
	if err := suiteservice.NewService(h.DB, h.ArtifactStore).DeleteTestCase(r.Context(), caseID); err != nil {
		writeDomainError(w, r, err, "TEST_CASE_DELETE_FAILED", "failed to delete test case")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h APIHandlers) RenderTestCaseVersion(w http.ResponseWriter, r *http.Request) {
	versionID, err := parseUintParam(chi.URLParam(r, "versionID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_VERSION_ID", "invalid test case version id", map[string]any{"reason": err.Error()})
		return
	}
	var input renderTemplateRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_RENDER_REQUEST", "invalid render payload", map[string]any{"reason": err.Error()})
		return
	}
	rendered, err := h.renderCaseVersion(r.Context(), versionID, input)
	if err != nil {
		if errors.Is(err, templateservice.ErrValidation) {
			WriteError(w, r, http.StatusUnprocessableEntity, "TEMPLATE_VALIDATION_FAILED", "template validation failed", map[string]any{"reason": err.Error()})
			return
		}
		writeDomainError(w, r, err, "TEMPLATE_RENDER_FAILED", "failed to render request template")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"renderedRequest": rendered})
}

func (h APIHandlers) CreateSuite(w http.ResponseWriter, r *http.Request) {
	var input suiteRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_SUITE", "invalid suite payload", map[string]any{"reason": err.Error()})
		return
	}
	record, err := suiteservice.NewService(h.DB, h.ArtifactStore).CreateSuite(r.Context(), suiteservice.CreateSuiteInput{
		Name:              input.Name,
		Description:       input.Description,
		Tags:              input.Tags,
		Metadata:          input.Metadata,
		CaseSelectors:     input.CaseSelectors,
		TargetSelectors:   input.TargetSelectors,
		Schedule:          input.Schedule,
		ConcurrencyPolicy: input.ConcurrencyPolicy,
		BudgetPolicy:      input.BudgetPolicy,
		Cases:             suiteCaseInputs(input.Cases),
		CreatedBy:         firstNonEmpty(input.CreatedBy, "console"),
	})
	if err != nil {
		writeDomainError(w, r, err, "SUITE_CREATE_FAILED", "failed to create suite")
		return
	}
	WriteJSON(w, http.StatusCreated, h.suiteRecordDTO(r.Context(), *record))
}

func (h APIHandlers) GetSuite(w http.ResponseWriter, r *http.Request) {
	suiteID, err := parseUintParam(chi.URLParam(r, "suiteID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_SUITE_ID", "invalid suite id", map[string]any{"reason": err.Error()})
		return
	}
	record, err := suiteservice.NewService(h.DB, h.ArtifactStore).GetSuite(r.Context(), suiteID)
	if err != nil {
		writeDomainError(w, r, err, "SUITE_LOAD_FAILED", "failed to load suite")
		return
	}
	WriteJSON(w, http.StatusOK, h.suiteRecordDTO(r.Context(), *record))
}

func (h APIHandlers) UpdateSuite(w http.ResponseWriter, r *http.Request) {
	suiteID, err := parseUintParam(chi.URLParam(r, "suiteID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_SUITE_ID", "invalid suite id", map[string]any{"reason": err.Error()})
		return
	}
	var input suiteRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_SUITE", "invalid suite payload", map[string]any{"reason": err.Error()})
		return
	}
	name := optionalString(input.Name)
	description := optionalString(input.Description)
	record, err := suiteservice.NewService(h.DB, h.ArtifactStore).UpdateSuite(r.Context(), suiteservice.UpdateSuiteInput{
		ID:                  suiteID,
		Name:                name,
		Description:         description,
		Status:              input.Status,
		Tags:                input.Tags,
		Metadata:            input.Metadata,
		CaseSelectors:       input.CaseSelectors,
		TargetSelectors:     input.TargetSelectors,
		Schedule:            input.Schedule,
		ConcurrencyPolicy:   input.ConcurrencyPolicy,
		BudgetPolicy:        input.BudgetPolicy,
		Cases:               suiteCaseInputs(input.Cases),
		CasesSet:            input.Cases != nil,
		VersionSelectorsSet: input.CaseSelectors != nil || input.TargetSelectors != nil || input.Schedule != nil || input.ConcurrencyPolicy != nil || input.BudgetPolicy != nil,
		CreatedBy:           firstNonEmpty(input.CreatedBy, "console"),
	})
	if err != nil {
		writeDomainError(w, r, err, "SUITE_UPDATE_FAILED", "failed to update suite")
		return
	}
	WriteJSON(w, http.StatusOK, h.suiteRecordDTO(r.Context(), *record))
}

func (h APIHandlers) DeleteSuite(w http.ResponseWriter, r *http.Request) {
	suiteID, err := parseUintParam(chi.URLParam(r, "suiteID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_SUITE_ID", "invalid suite id", map[string]any{"reason": err.Error()})
		return
	}
	if err := suiteservice.NewService(h.DB, h.ArtifactStore).DeleteSuite(r.Context(), suiteID); err != nil {
		writeDomainError(w, r, err, "SUITE_DELETE_FAILED", "failed to delete suite")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h APIHandlers) PreviewSuite(w http.ResponseWriter, r *http.Request) {
	suiteID, err := parseUintParam(chi.URLParam(r, "suiteID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_SUITE_ID", "invalid suite id", map[string]any{"reason": err.Error()})
		return
	}
	var input previewSuiteRequest
	if r.Method == http.MethodPost {
		if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
			WriteError(w, r, http.StatusBadRequest, "INVALID_SUITE_PREVIEW", "invalid suite preview payload", map[string]any{"reason": err.Error()})
			return
		}
	}
	preview, err := suiteservice.NewService(h.DB, h.ArtifactStore).PreviewSuite(r.Context(), suiteID, suiteservice.PreviewInput{
		TargetSelectors: input.TargetSelectors,
		CaseSelectors:   input.CaseSelectors,
	})
	if err != nil {
		writeDomainError(w, r, err, "SUITE_PREVIEW_FAILED", "failed to preview suite expansion")
		return
	}
	filteredPreview, blocked := h.filterPreviewByRuntime(r.Context(), preview)
	previewID := cleanPreviewID(input.PreviewID)
	if previewID == "" {
		previewID = newPreviewID()
	}
	if err := h.persistSuiteTargetCandidates(r.Context(), previewID, &filteredPreview, blocked, previewSelectorSnapshot(input.TargetSelectors, input.CaseSelectors)); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "SUITE_PREVIEW_PERSIST_FAILED", "failed to persist suite target candidates", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, h.toSuitePreviewDTO(r.Context(), previewID, filteredPreview, blocked, len(preview.Jobs)))
}

func (h APIHandlers) CreateSuiteRun(w http.ResponseWriter, r *http.Request) {
	suiteID, err := parseUintParam(chi.URLParam(r, "suiteID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_SUITE_ID", "invalid suite id", map[string]any{"reason": err.Error()})
		return
	}
	var input createSuiteRunRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_RUN", "invalid suite run payload", map[string]any{"reason": err.Error()})
		return
	}
	suiteRecord, err := suiteservice.NewService(h.DB, h.ArtifactStore).GetSuite(r.Context(), suiteID)
	if err != nil {
		writeDomainError(w, r, err, "SUITE_LOAD_FAILED", "failed to load suite")
		return
	}
	previewID := cleanPreviewID(input.PreviewID)
	filteredPreview, snapshotFound, blocked, err := h.previewFromPersistedCandidates(r.Context(), previewID, suiteRecord.Suite.ID, suiteRecord.Version.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "SUITE_PREVIEW_LOAD_FAILED", "failed to load suite target candidate snapshot", map[string]any{"reason": err.Error()})
		return
	}
	if !snapshotFound {
		preview, err := suiteservice.NewService(h.DB, h.ArtifactStore).PreviewSuite(r.Context(), suiteID, suiteservice.PreviewInput{
			TargetSelectors: input.TargetSelectors,
			CaseSelectors:   input.CaseSelectors,
		})
		if err != nil {
			writeDomainError(w, r, err, "SUITE_PREVIEW_FAILED", "failed to preview suite expansion")
			return
		}
		filteredPreview, blocked = h.filterPreviewByRuntime(r.Context(), preview)
		if previewID == "" {
			previewID = newPreviewID()
		}
		if err := h.persistSuiteTargetCandidates(r.Context(), previewID, &filteredPreview, blocked, previewSelectorSnapshot(input.TargetSelectors, input.CaseSelectors)); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "SUITE_PREVIEW_PERSIST_FAILED", "failed to persist suite target candidates", map[string]any{"reason": err.Error()})
			return
		}
	}
	targets := runTargetsFromPreview(filteredPreview, input.ExecutionHints, input.Runtime)
	if len(targets) == 0 {
		WriteError(w, r, http.StatusBadRequest, "EMPTY_RUN_TARGETS", "suite run target set is empty", map[string]any{"warnings": filteredPreview.Warnings, "blockedTargets": blocked})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	runName := strings.TrimSpace(input.Name)
	if runName == "" {
		runName = suiteRecord.Suite.Name
	}
	run, jobs, err := runservice.NewService(h.DB, h.RunJobEnqueuer).CreateRun(r.Context(), runservice.CreateRunInput{
		SuiteID:        suiteRecord.Suite.ID,
		SuiteVersionID: suiteRecord.Version.ID,
		Name:           runName,
		InitiatedBy:    firstNonEmpty(input.InitiatedBy, "console"),
		RequestID:      requestID,
		Selectors: datatypes.JSONMap{
			"caseSelectors":   firstMap(input.CaseSelectors, mapStringAny(suiteRecord.Version.CaseSelectors)),
			"targetSelectors": firstMap(input.TargetSelectors, mapStringAny(suiteRecord.Version.TargetSelectors)),
			"previewId":       previewID,
		},
		BudgetPolicy: firstMap(input.BudgetPolicy, mapStringAny(suiteRecord.Version.BudgetPolicy)),
		Targets:      targets,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "RUN_CREATE_FAILED", "failed to create suite run", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusCreated, toRunDTO(*run, jobs, h.loadResultEnrichment(r.Context(), jobs, nil)))
}

func (h APIHandlers) ListRuns(w http.ResponseWriter, r *http.Request) {
	var runs []domain.Run
	limit := boundedIntQuery(r, "limit", 30, 1, 100)
	if err := h.DB.WithContext(r.Context()).Order("created_at desc").Limit(limit).Find(&runs).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "RUN_LIST_FAILED", "failed to list runs", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, runDTOs(runs, nil, resultEnrichment{}))
}

func (h APIHandlers) GetRun(w http.ResponseWriter, r *http.Request) {
	runID, err := parseUintParam(chi.URLParam(r, "runID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_RUN_ID", "invalid run id", map[string]any{"reason": err.Error()})
		return
	}
	var run domain.Run
	if err := h.DB.WithContext(r.Context()).First(&run, runID).Error; err != nil {
		WriteError(w, r, http.StatusNotFound, "RUN_NOT_FOUND", "run not found", map[string]any{"reason": err.Error()})
		return
	}
	jobLimit := boundedIntQuery(r, "job_limit", 1000, 1, 5000)
	var jobs []domain.Job
	if err := h.DB.WithContext(r.Context()).Where("run_id = ?", runID).Order("id asc").Limit(jobLimit).Find(&jobs).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "RUN_JOBS_FAILED", "failed to load run jobs", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, toRunDTO(run, jobs, h.loadResultEnrichment(r.Context(), jobs, nil)))
}

func (h APIHandlers) RunAction(w http.ResponseWriter, r *http.Request) {
	action := chi.URLParam(r, "action")
	runID, err := parseUintParam(chi.URLParam(r, "runID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_RUN_ID", "invalid run id", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	service := runservice.NewService(h.DB, nil)
	var run *domain.Run
	switch action {
	case "cancel":
		run, err = service.CancelRun(r.Context(), runID, "console", requestID)
	case "pause":
		run, err = service.PauseRun(r.Context(), runID, "console", requestID)
	case "resume":
		run, err = service.ResumeRun(r.Context(), runID, "console", requestID)
	default:
		WriteError(w, r, http.StatusBadRequest, "INVALID_RUN_ACTION", "unsupported run action", nil)
		return
	}
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			WriteError(w, r, http.StatusNotFound, "RUN_NOT_FOUND", "run not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "RUN_ACTION_FAILED", "failed to update run", map[string]any{"reason": err.Error()})
		return
	}
	if run == nil {
		WriteError(w, r, http.StatusNotFound, "RUN_NOT_FOUND", "run not found", nil)
		return
	}
	WriteJSON(w, http.StatusOK, toRunDTO(*run, nil, resultEnrichment{}))
}

func (h APIHandlers) RunProgress(w http.ResponseWriter, r *http.Request) {
	runID, err := parseUintParam(chi.URLParam(r, "runID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_RUN_ID", "invalid run id", map[string]any{"reason": err.Error()})
		return
	}
	progress, err := runservice.NewService(h.DB, nil).GetProgress(r.Context(), runID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			WriteError(w, r, http.StatusNotFound, "RUN_NOT_FOUND", "run not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "RUN_PROGRESS_FAILED", "failed to load run progress", map[string]any{"reason": err.Error()})
		return
	}
	WriteJSON(w, http.StatusOK, toRunProgressDTO(progress))
}

func (h APIHandlers) ListResults(w http.ResponseWriter, r *http.Request) {
	pageParams := ParsePage(r)
	sortParams := ParseSort(r, map[string]bool{
		"created_at":     true,
		"finished_at":    true,
		"latency_millis": true,
		"status":         true,
		"error_class":    true,
	}, "created_at")
	if strings.TrimSpace(r.URL.Query().Get("sort")) == "" {
		sortParams.Desc = true
	}
	query, err := parseResultQuery(r, pageParams, sortParams)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_RESULT_QUERY", "invalid result query", map[string]any{"reason": err.Error()})
		return
	}
	page, err := resultservice.NewService(h.DB).QueryResults(r.Context(), query)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "RESULT_LIST_FAILED", "failed to list results", map[string]any{"reason": err.Error()})
		return
	}
	w.Header().Set("X-Total-Count", strconv.FormatInt(page.Total, 10))
	w.Header().Set("X-Limit", strconv.Itoa(page.Limit))
	w.Header().Set("X-Offset", strconv.Itoa(page.Offset))
	WriteJSON(w, http.StatusOK, resultDTOs(page.Results, page.UsageByResult, page.CostByResult, h.loadResultEnrichment(r.Context(), nil, page.Results)))
}

func (h APIHandlers) ListReports(w http.ResponseWriter, r *http.Request) {
	var exports []domain.Export
	if err := h.DB.WithContext(r.Context()).Order("created_at desc").Limit(100).Find(&exports).Error; err != nil {
		WriteError(w, r, http.StatusInternalServerError, "EXPORT_LIST_FAILED", "failed to list exports", map[string]any{"reason": err.Error()})
		return
	}
	artifacts := map[uint64]domain.Artifact{}
	var artifactIDs []uint64
	for _, export := range exports {
		if export.ArtifactID != nil {
			artifactIDs = append(artifactIDs, *export.ArtifactID)
		}
	}
	if len(artifactIDs) > 0 {
		var rows []domain.Artifact
		if err := h.DB.WithContext(r.Context()).Where("id IN ?", artifactIDs).Find(&rows).Error; err != nil {
			WriteError(w, r, http.StatusInternalServerError, "EXPORT_ARTIFACT_LIST_FAILED", "failed to list export artifacts", map[string]any{"reason": err.Error()})
			return
		}
		for _, artifact := range rows {
			artifacts[artifact.ID] = artifact
		}
	}
	comparison := emptyComparisonDTO()
	baseRunID, compareRunID, ok, err := parseComparisonRunIDs(r)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_COMPARISON_QUERY", "invalid comparison query", map[string]any{"reason": err.Error()})
		return
	}
	if ok {
		result, err := reportservice.NewService(h.DB).CompareRuns(r.Context(), baseRunID, compareRunID)
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, "RUN_COMPARISON_FAILED", "failed to compare runs", map[string]any{"reason": err.Error()})
			return
		}
		comparison = toComparisonDTO(result)
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"exports":    exportDTOs(exports, artifacts),
		"comparison": comparison,
	})
}

func (h APIHandlers) DownloadArtifact(w http.ResponseWriter, r *http.Request) {
	if h.DB == nil || h.ArtifactStore == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "ARTIFACT_STORE_UNAVAILABLE", "artifact store is unavailable", nil)
		return
	}
	artifactID, err := parseUintParam(chi.URLParam(r, "artifactID"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_ARTIFACT_ID", "invalid artifact id", map[string]any{"reason": err.Error()})
		return
	}
	var artifact domain.Artifact
	if err := h.DB.WithContext(r.Context()).Where("deleted_at IS NULL").First(&artifact, artifactID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			WriteError(w, r, http.StatusNotFound, "ARTIFACT_NOT_FOUND", "artifact not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "ARTIFACT_LOAD_FAILED", "failed to load artifact", map[string]any{"reason": err.Error()})
		return
	}
	if artifact.ObjectURI == "" {
		WriteError(w, r, http.StatusNotFound, "ARTIFACT_OBJECT_MISSING", "artifact object is missing", nil)
		return
	}
	body, err := h.ArtifactStore.Get(r.Context(), artifact.ObjectURI)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "ARTIFACT_READ_FAILED", "failed to read artifact", map[string]any{"reason": err.Error()})
		return
	}
	defer body.Close()
	contentType := strings.TrimSpace(artifact.MimeType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", artifactContentDisposition(artifact))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if artifact.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(artifact.SizeBytes, 10))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, body)
}

type createExportRequest struct {
	Name   string            `json:"name"`
	Format domain.ExportType `json:"format"`
	Scope  string            `json:"scope"`
}

func (h APIHandlers) CreateExport(w http.ResponseWriter, r *http.Request) {
	var input createExportRequest
	if err := NewValidator().DecodeAndValidate(r, &input); err != nil {
		WriteError(w, r, http.StatusBadRequest, "INVALID_EXPORT", "invalid export payload", map[string]any{"reason": err.Error()})
		return
	}
	requestID, _ := RequestIDFromContext(r.Context())
	export, err := exportservice.NewService(h.DB, nil).CreateExport(r.Context(), exportservice.CreateExportInput{
		Type:        input.Format,
		RequestedBy: "console",
		RequestID:   requestID,
		Filters:     exportFilters(input),
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "EXPORT_CREATE_FAILED", "failed to create export", map[string]any{"reason": err.Error()})
		return
	}
	if h.ExportEnqueuer != nil {
		if err := h.ExportEnqueuer.EnqueueExport(r.Context(), export.ID, requestID); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "EXPORT_QUEUE_FAILED", "failed to enqueue export", map[string]any{"reason": err.Error()})
			return
		}
	}
	WriteJSON(w, http.StatusCreated, toExportDTO(export, nil))
}

func parseComparisonRunIDs(r *http.Request) (uint64, uint64, bool, error) {
	values := r.URL.Query()
	baseRaw := strings.TrimSpace(firstNonEmpty(values.Get("base_run_id"), values.Get("baseRunId")))
	compareRaw := strings.TrimSpace(firstNonEmpty(values.Get("compare_run_id"), values.Get("compareRunId")))
	if baseRaw == "" && compareRaw == "" {
		return 0, 0, false, nil
	}
	if baseRaw == "" || compareRaw == "" {
		return 0, 0, false, fmt.Errorf("both base_run_id and compare_run_id are required")
	}
	baseRunID, err := parseUintParam(baseRaw)
	if err != nil {
		return 0, 0, false, fmt.Errorf("base_run_id: %w", err)
	}
	compareRunID, err := parseUintParam(compareRaw)
	if err != nil {
		return 0, 0, false, fmt.Errorf("compare_run_id: %w", err)
	}
	return baseRunID, compareRunID, true, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (h APIHandlers) modelDTO(ctx context.Context, model domain.Model) modelDTO {
	var provider domain.Provider
	_ = h.DB.WithContext(ctx).First(&provider, model.ProviderID).Error
	var capabilities []domain.ModelCapability
	_ = h.DB.WithContext(ctx).Where("model_id = ?", model.ID).Find(&capabilities).Error
	return h.toModelDTO(model, provider, capabilities, nil)
}

func toManualPricingInput(input *manualPricingRequest) *catalogservice.ManualPricingInput {
	if input == nil {
		return nil
	}
	return &catalogservice.ManualPricingInput{
		Currency:             input.Currency,
		InputTokenUnitPrice:  input.InputTokenUnitPrice,
		OutputTokenUnitPrice: input.OutputTokenUnitPrice,
		ImageUnitPrice:       input.ImageUnitPrice,
		AudioSecondUnitPrice: input.AudioSecondUnitPrice,
		VideoSecondUnitPrice: input.VideoSecondUnitPrice,
		Details:              input.Details,
	}
}

func decodeFixtureRequest(r *http.Request) (fixtureRequest, error) {
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		return decodeMultipartFixtureRequest(r)
	}
	var input fixtureRequest
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		return input, fmt.Errorf("decode json: %w", err)
	}
	return input, nil
}

func decodeMultipartFixtureRequest(r *http.Request) (fixtureRequest, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return fixtureRequest{}, fmt.Errorf("multipart reader: %w", err)
	}
	var input fixtureRequest
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return input, fmt.Errorf("read multipart: %w", err)
		}
		name := part.FormName()
		if name == "" {
			continue
		}
		if name == "file" || part.FileName() != "" {
			input.Body = part
			if input.ObjectKey == "" && part.FileName() != "" {
				input.ObjectKey = part.FileName()
			}
			if input.ContentType == "" {
				input.ContentType = part.Header.Get("Content-Type")
			}
			break
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return input, fmt.Errorf("read multipart field %s: %w", name, err)
		}
		if err := applyFixtureFormField(&input, name, string(data)); err != nil {
			return input, err
		}
	}
	return input, nil
}

func applyFixtureFormField(input *fixtureRequest, name string, value string) error {
	switch name {
	case "name":
		input.Name = value
	case "kind":
		input.Kind = value
	case "content":
		var content any
		if err := json.Unmarshal([]byte(value), &content); err == nil {
			input.Content = content
		} else {
			input.Content = value
		}
	case "sourceUrl":
		input.SourceURL = value
	case "metadata":
		if strings.TrimSpace(value) != "" {
			var metadata map[string]any
			if err := json.Unmarshal([]byte(value), &metadata); err != nil {
				return fmt.Errorf("decode metadata: %w", err)
			}
			input.Metadata = metadata
		}
	case "objectKey":
		input.ObjectKey = value
	case "objectUri":
		input.ObjectURI = value
	case "checksum":
		input.Checksum = value
	case "sizeBytes":
		if strings.TrimSpace(value) != "" {
			parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return fmt.Errorf("decode sizeBytes: %w", err)
			}
			input.SizeBytes = parsed
		}
	case "contentType":
		input.ContentType = value
	case "artifactId":
		if strings.TrimSpace(value) != "" {
			parsed, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return fmt.Errorf("decode artifactId: %w", err)
			}
			input.ArtifactID = &parsed
		}
	}
	return nil
}

func assertionInputs(items []assertionRequest) []suiteservice.AssertionInput {
	out := make([]suiteservice.AssertionInput, 0, len(items))
	for _, item := range items {
		out = append(out, suiteservice.AssertionInput{
			Kind:      item.Kind,
			Path:      item.Path,
			Expected:  item.Expected,
			Config:    item.Config,
			SortOrder: item.SortOrder,
		})
	}
	return out
}

func suiteCaseInputs(items []suiteCaseRequest) []suiteservice.SuiteCaseInput {
	out := make([]suiteservice.SuiteCaseInput, 0, len(items))
	for _, item := range items {
		out = append(out, suiteservice.SuiteCaseInput{
			TestCaseID:        item.TestCaseID,
			TestCaseVersionID: item.TestCaseVersionID,
			VersionBinding:    item.VersionBinding,
			SortOrder:         item.SortOrder,
		})
	}
	return out
}

func runTargetsFromPreview(preview suiteservice.ExpansionPreview, executionHints map[string]any, runtime map[string]any) []runservice.JobTarget {
	targets := make([]runservice.JobTarget, 0, len(preview.Jobs))
	for _, job := range preview.Jobs {
		hints := cloneMap(executionHints)
		for key, value := range runtime {
			hints[key] = value
		}
		profileSnapshot := job.ProfileSnapshot
		if len(profileSnapshot) == 0 {
			if raw, ok := hints["profileSnapshot"].(map[string]any); ok {
				profileSnapshot = raw
			}
		}
		snapshot, _ := routing.FromJSONMap(datatypes.JSONMap(profileSnapshot))
		targets = append(targets, runservice.JobTarget{
			TestCaseID:        job.TestCaseID,
			TestCaseVersionID: job.TestCaseVersionID,
			ProviderID:        job.ProviderID,
			ProviderKeyID:     job.ProviderKeyID,
			ModelID:           job.ModelID,
			Capability:        job.Capability,
			Queue:             queueForCapability(job.Capability),
			AdapterID:         firstNonEmpty(snapshot.AdapterID, job.AdapterID),
			EndpointFamily:    firstNonEmpty(snapshot.EndpointFamily, job.EndpointFamily),
			InvocationMode:    firstNonEmptyInvocationMode(snapshot.InvocationMode, job.InvocationMode),
			ProfileSource:     firstNonEmpty(snapshot.Source, job.ProfileSource),
			ProfileSnapshot:   firstNonEmptyMap(mapStringAnyFromSnapshot(snapshot), job.ProfileSnapshot),
			TargetCandidateID: job.TargetCandidateID,
			ExecutionHints:    hints,
		})
	}
	return targets
}

func (h APIHandlers) filterPreviewByRuntime(ctx context.Context, preview suiteservice.ExpansionPreview) (suiteservice.ExpansionPreview, []map[string]any) {
	if h.DB == nil || len(preview.Jobs) == 0 {
		return preview, nil
	}
	providerIDs := map[uint64]struct{}{}
	modelIDs := map[uint64]struct{}{}
	testCaseIDs := map[uint64]struct{}{}
	for _, job := range preview.Jobs {
		providerIDs[job.ProviderID] = struct{}{}
		modelIDs[job.ModelID] = struct{}{}
		testCaseIDs[job.TestCaseID] = struct{}{}
	}
	providers := map[uint64]domain.Provider{}
	var providerRows []domain.Provider
	if err := h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(providerIDs)).Find(&providerRows).Error; err != nil {
		return blockedPreview(preview, "runtime provider metadata unavailable: "+err.Error())
	}
	for _, provider := range providerRows {
		providers[provider.ID] = provider
	}
	models := map[uint64]domain.Model{}
	var modelRows []domain.Model
	if err := h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(modelIDs)).Find(&modelRows).Error; err != nil {
		return blockedPreview(preview, "runtime model metadata unavailable: "+err.Error())
	}
	for _, model := range modelRows {
		models[model.ID] = model
	}
	testCases := map[uint64]domain.TestCase{}
	var testCaseRows []domain.TestCase
	_ = h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(testCaseIDs)).Find(&testCaseRows).Error
	for _, testCase := range testCaseRows {
		testCases[testCase.ID] = testCase
	}
	profilePresets, err := h.loadModelCallProfiles(ctx, providerIDs, modelIDs)
	if err != nil {
		return blockedPreview(preview, "runtime profile metadata unavailable: "+err.Error())
	}

	filtered := preview
	filtered.Jobs = make([]suiteservice.JobPreview, 0, len(preview.Jobs))
	var blocked []map[string]any
	for _, job := range preview.Jobs {
		provider, providerOK := providers[job.ProviderID]
		model, modelOK := models[job.ModelID]
		profilePreset := selectModelCallProfile(profilePresets, job.ProviderID, job.ModelID, job.Capability)
		support := h.runtimeSupport(provider, model, job.Capability, providerOK && modelOK, profilePreset)
		if support.Supported {
			snapshot, err := routing.Resolve(routing.ResolveInput{
				Provider:      provider,
				Model:         model,
				Capability:    job.Capability,
				ProfilePreset: profilePreset,
			})
			if err == nil {
				job.AdapterID = snapshot.AdapterID
				job.EndpointFamily = snapshot.EndpointFamily
				job.InvocationMode = snapshot.InvocationMode
				job.ProfileSource = snapshot.Source
				job.ProfileSnapshot = mapStringAnyFromSnapshot(snapshot)
			}
			filtered.Jobs = append(filtered.Jobs, job)
			continue
		}
		blocked = append(blocked, map[string]any{
			"testCaseId":        fmt.Sprint(job.TestCaseID),
			"testCaseVersionId": fmt.Sprint(job.TestCaseVersionID),
			"caseName":          testCaseName(testCases[job.TestCaseID], job.TestCaseID),
			"providerId":        fmt.Sprint(job.ProviderID),
			"providerName":      providerName(provider, job.ProviderID),
			"providerProtocol":  provider.Protocol,
			"providerBaseUrl":   provider.BaseURL,
			"providerKeyId":     fmt.Sprint(job.ProviderKeyID),
			"modelRecordId":     fmt.Sprint(job.ModelID),
			"modelId":           modelExternalID(model, job.ModelID),
			"capability":        job.Capability,
			"invocationProfile": support.Profile,
			"adapterId":         support.AdapterID,
			"reason":            support.Reason,
		})
	}
	if len(blocked) > 0 {
		filtered.Warnings = append(compactStrings(filtered.Warnings), fmt.Sprintf("%d target jobs were excluded because no runtime adapter can execute them", len(blocked)))
	}
	recomputePreviewCounts(&filtered)
	return filtered, blocked
}

func blockedPreview(preview suiteservice.ExpansionPreview, reason string) (suiteservice.ExpansionPreview, []map[string]any) {
	filtered := preview
	filtered.Jobs = nil
	blocked := make([]map[string]any, 0, len(preview.Jobs))
	for _, job := range preview.Jobs {
		blocked = append(blocked, map[string]any{
			"testCaseId":        fmt.Sprint(job.TestCaseID),
			"testCaseVersionId": fmt.Sprint(job.TestCaseVersionID),
			"providerId":        fmt.Sprint(job.ProviderID),
			"providerName":      providerName(domain.Provider{}, job.ProviderID),
			"providerKeyId":     fmt.Sprint(job.ProviderKeyID),
			"modelRecordId":     fmt.Sprint(job.ModelID),
			"modelId":           fmt.Sprint(job.ModelID),
			"capability":        job.Capability,
			"reason":            reason,
		})
	}
	if len(blocked) > 0 {
		filtered.Warnings = append(compactStrings(filtered.Warnings), fmt.Sprintf("%d target jobs were excluded because no runtime adapter can execute them", len(blocked)))
	}
	recomputePreviewCounts(&filtered)
	return filtered, blocked
}

func (h APIHandlers) previewFromPersistedCandidates(ctx context.Context, previewID string, suiteID uint64, suiteVersionID uint64) (suiteservice.ExpansionPreview, bool, []map[string]any, error) {
	if h.DB == nil || previewID == "" {
		return suiteservice.ExpansionPreview{}, false, nil, nil
	}
	var rows []domain.SuiteTargetCandidate
	if err := h.DB.WithContext(ctx).
		Where("preview_id = ? AND suite_id = ? AND suite_version_id = ? AND deleted_at IS NULL", previewID, suiteID, suiteVersionID).
		Order("id asc").
		Find(&rows).Error; err != nil {
		return suiteservice.ExpansionPreview{}, false, nil, err
	}
	if len(rows) == 0 {
		return suiteservice.ExpansionPreview{}, false, nil, nil
	}
	if h.persistedCandidatesStale(ctx, suiteVersionID, rows) {
		return suiteservice.ExpansionPreview{}, false, nil, nil
	}
	preview := suiteservice.ExpansionPreview{
		SuiteID:        suiteID,
		SuiteVersionID: suiteVersionID,
		Currency:       "USD",
		Jobs:           []suiteservice.JobPreview{},
	}
	blocked := make([]map[string]any, 0)
	for _, row := range rows {
		if row.Status == domain.TargetCandidateIncluded {
			id := row.ID
			preview.Jobs = append(preview.Jobs, suiteservice.JobPreview{
				TestCaseID:        row.TestCaseID,
				TestCaseVersionID: row.TestCaseVersionID,
				ProviderID:        row.ProviderID,
				ProviderKeyID:     row.ProviderKeyID,
				ModelID:           row.ModelID,
				Capability:        row.Capability,
				TargetCandidateID: &id,
				AdapterID:         row.AdapterID,
				EndpointFamily:    row.EndpointFamily,
				InvocationMode:    row.InvocationMode,
				ProfileSource:     row.ProfileSource,
				ProfileSnapshot:   mapStringAny(row.ProfileSnapshot),
				EstimatedCost:     row.EstimatedCost,
				Currency:          row.Currency,
			})
			continue
		}
		blocked = append(blocked, map[string]any{
			"targetCandidateId": fmt.Sprint(row.ID),
			"testCaseId":        fmt.Sprint(row.TestCaseID),
			"testCaseVersionId": fmt.Sprint(row.TestCaseVersionID),
			"providerId":        fmt.Sprint(row.ProviderID),
			"providerKeyId":     fmt.Sprint(row.ProviderKeyID),
			"modelRecordId":     fmt.Sprint(row.ModelID),
			"capability":        row.Capability,
			"invocationProfile": row.Metadata["invocationProfile"],
			"adapterId":         row.AdapterID,
			"endpointFamily":    row.EndpointFamily,
			"invocationMode":    row.InvocationMode,
			"profileSource":     row.ProfileSource,
			"reason":            row.ExclusionReason,
			"caseName":          row.Metadata["caseName"],
			"providerName":      row.Metadata["providerName"],
			"providerProtocol":  row.Metadata["providerProtocol"],
			"providerBaseUrl":   row.Metadata["providerBaseUrl"],
			"modelId":           row.Metadata["modelId"],
		})
	}
	recomputePreviewCounts(&preview)
	if len(blocked) > 0 {
		preview.Warnings = append(preview.Warnings, fmt.Sprintf("%d target jobs were excluded because no runtime adapter can execute them", len(blocked)))
	}
	return preview, true, blocked, nil
}

func (h APIHandlers) persistedCandidatesStale(ctx context.Context, suiteVersionID uint64, rows []domain.SuiteTargetCandidate) bool {
	if h.DB == nil || suiteVersionID == 0 || len(rows) == 0 {
		return false
	}
	var suiteCases []domain.SuiteCase
	if err := h.DB.WithContext(ctx).Where("suite_version_id = ?", suiteVersionID).Find(&suiteCases).Error; err != nil {
		return false
	}
	followedCaseIDs := make([]uint64, 0, len(suiteCases))
	for _, suiteCase := range suiteCases {
		if suiteCase.VersionBinding == "" || suiteCase.VersionBinding == domain.SuiteCaseVersionFollowLatest {
			followedCaseIDs = append(followedCaseIDs, suiteCase.TestCaseID)
		}
	}
	if len(followedCaseIDs) == 0 {
		return false
	}
	var testCases []domain.TestCase
	if err := h.DB.WithContext(ctx).Where("id IN ? AND status <> ? AND deleted_at IS NULL", followedCaseIDs, domain.StatusDeleted).Find(&testCases).Error; err != nil {
		return false
	}
	currentVersions := map[uint64]uint64{}
	for _, testCase := range testCases {
		if testCase.CurrentVersionID != nil {
			currentVersions[testCase.ID] = *testCase.CurrentVersionID
		}
	}
	for _, row := range rows {
		currentVersionID, ok := currentVersions[row.TestCaseID]
		if ok && currentVersionID != 0 && row.TestCaseVersionID != currentVersionID {
			return true
		}
	}
	return false
}

func (h APIHandlers) persistSuiteTargetCandidates(ctx context.Context, previewID string, preview *suiteservice.ExpansionPreview, blocked []map[string]any, selectorSnapshot map[string]any) error {
	if h.DB == nil || preview == nil || previewID == "" {
		return nil
	}
	rows := make([]domain.SuiteTargetCandidate, 0, len(preview.Jobs)+len(blocked))
	for idx := range preview.Jobs {
		job := &preview.Jobs[idx]
		row := suiteTargetCandidateRow(previewID, preview.SuiteID, preview.SuiteVersionID, *job, domain.TargetCandidateIncluded, "", selectorSnapshot)
		rows = append(rows, row)
	}
	for _, blockedTarget := range blocked {
		row, ok := blockedTargetCandidateRow(previewID, preview.SuiteID, preview.SuiteVersionID, blockedTarget, selectorSnapshot)
		if ok {
			rows = append(rows, row)
		}
	}
	return h.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("preview_id = ?", previewID).Delete(&domain.SuiteTargetCandidate{}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
		includedIdx := 0
		for idx := range preview.Jobs {
			for includedIdx < len(rows) && rows[includedIdx].Status != domain.TargetCandidateIncluded {
				includedIdx++
			}
			if includedIdx >= len(rows) {
				break
			}
			id := rows[includedIdx].ID
			preview.Jobs[idx].TargetCandidateID = &id
			includedIdx++
		}
		return nil
	})
}

func suiteTargetCandidateRow(previewID string, suiteID uint64, suiteVersionID uint64, job suiteservice.JobPreview, status domain.TargetCandidateStatus, reason string, selectorSnapshot map[string]any) domain.SuiteTargetCandidate {
	queue := queueForCapability(job.Capability)
	mediaTasks := 0
	if queue == "media" {
		mediaTasks = 1
	}
	return domain.SuiteTargetCandidate{
		PreviewID:               previewID,
		SuiteID:                 suiteID,
		SuiteVersionID:          suiteVersionID,
		TestCaseID:              job.TestCaseID,
		TestCaseVersionID:       job.TestCaseVersionID,
		ProviderID:              job.ProviderID,
		ProviderKeyID:           job.ProviderKeyID,
		ModelID:                 job.ModelID,
		Capability:              job.Capability,
		Status:                  status,
		ExclusionReason:         reason,
		SelectorSnapshot:        datatypes.JSONMap(cloneMap(selectorSnapshot)),
		ProfileSnapshot:         datatypes.JSONMap(cloneMap(job.ProfileSnapshot)),
		ProfileSource:           job.ProfileSource,
		AdapterID:               job.AdapterID,
		EndpointFamily:          job.EndpointFamily,
		InvocationMode:          job.InvocationMode,
		EstimatedQueue:          queue,
		EstimatedMediaTaskCount: mediaTasks,
		EstimatedCost:           job.EstimatedCost,
		Currency:                firstNonEmpty(job.Currency, "USD"),
	}
}

func blockedTargetCandidateRow(previewID string, suiteID uint64, suiteVersionID uint64, blocked map[string]any, selectorSnapshot map[string]any) (domain.SuiteTargetCandidate, bool) {
	testCaseID := uint64FromAny(blocked["testCaseId"])
	testCaseVersionID := uint64FromAny(blocked["testCaseVersionId"])
	providerID := uint64FromAny(blocked["providerId"])
	providerKeyID := uint64FromAny(blocked["providerKeyId"])
	modelID := uint64FromAny(firstNonNil(blocked["modelRecordId"], blocked["modelId"]))
	capability := domain.Capability(strings.TrimSpace(fmt.Sprint(blocked["capability"])))
	if testCaseID == 0 || testCaseVersionID == 0 || providerID == 0 || modelID == 0 || capability == "" {
		return domain.SuiteTargetCandidate{}, false
	}
	profileSnapshot, _ := blocked["profileSnapshot"].(map[string]any)
	return domain.SuiteTargetCandidate{
		PreviewID:               previewID,
		SuiteID:                 suiteID,
		SuiteVersionID:          suiteVersionID,
		TestCaseID:              testCaseID,
		TestCaseVersionID:       testCaseVersionID,
		ProviderID:              providerID,
		ProviderKeyID:           providerKeyID,
		ModelID:                 modelID,
		Capability:              capability,
		Status:                  domain.TargetCandidateExcluded,
		ExclusionReason:         strings.TrimSpace(fmt.Sprint(blocked["reason"])),
		SelectorSnapshot:        datatypes.JSONMap(cloneMap(selectorSnapshot)),
		ProfileSnapshot:         datatypes.JSONMap(cloneMap(profileSnapshot)),
		ProfileSource:           strings.TrimSpace(fmt.Sprint(blocked["profileSource"])),
		AdapterID:               strings.TrimSpace(fmt.Sprint(blocked["adapterId"])),
		EndpointFamily:          strings.TrimSpace(fmt.Sprint(blocked["endpointFamily"])),
		InvocationMode:          domain.InvocationMode(strings.TrimSpace(fmt.Sprint(blocked["invocationMode"]))),
		EstimatedQueue:          queueForCapability(capability),
		EstimatedMediaTaskCount: boolToInt(queueForCapability(capability) == "media"),
		Currency:                "USD",
		Metadata: datatypes.JSONMap{
			"providerName":      blocked["providerName"],
			"providerProtocol":  blocked["providerProtocol"],
			"providerBaseUrl":   blocked["providerBaseUrl"],
			"modelId":           blocked["modelId"],
			"caseName":          blocked["caseName"],
			"invocationProfile": blocked["invocationProfile"],
		},
	}, true
}

func previewSelectorSnapshot(targetSelectors map[string]any, caseSelectors map[string]any) map[string]any {
	return map[string]any{
		"targetSelectors": cloneMap(targetSelectors),
		"caseSelectors":   cloneMap(caseSelectors),
	}
}

func cleanPreviewID(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 64 {
		return value[:64]
	}
	return value
}

func newPreviewID() string {
	return "preview_" + uuid.NewString()
}

func uint64FromAny(value any) uint64 {
	switch v := value.(type) {
	case uint64:
		return v
	case uint:
		return uint64(v)
	case int:
		if v > 0 {
			return uint64(v)
		}
	case int64:
		if v > 0 {
			return uint64(v)
		}
	case float64:
		if v > 0 {
			return uint64(v)
		}
	case string:
		parsed, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		return parsed
	}
	return 0
}

func firstNonNil(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func recomputePreviewCounts(preview *suiteservice.ExpansionPreview) {
	providers := map[uint64]struct{}{}
	keys := map[uint64]struct{}{}
	models := map[uint64]struct{}{}
	capabilities := map[domain.Capability]struct{}{}
	mediaTasks := 0
	knownCost := false
	var totalCost float64
	for _, job := range preview.Jobs {
		providers[job.ProviderID] = struct{}{}
		keys[job.ProviderKeyID] = struct{}{}
		models[job.ModelID] = struct{}{}
		capabilities[job.Capability] = struct{}{}
		if job.Capability == domain.CapabilityImage || job.Capability == domain.CapabilityAudio || job.Capability == domain.CapabilityVideo || job.Capability == domain.CapabilityAsyncTask {
			mediaTasks++
		}
		if job.EstimatedCost != nil {
			knownCost = true
			totalCost += *job.EstimatedCost
		}
	}
	preview.TotalJobs = len(preview.Jobs)
	preview.ProviderCount = len(providers)
	preview.KeyCount = len(keys)
	preview.ModelCount = len(models)
	preview.Capabilities = make([]domain.Capability, 0, len(capabilities))
	for capability := range capabilities {
		preview.Capabilities = append(preview.Capabilities, capability)
	}
	sortCapabilities(preview.Capabilities)
	preview.MediaTasks = mediaTasks
	if knownCost {
		preview.ApproxCost = &totalCost
	} else {
		preview.ApproxCost = nil
	}
	if preview.TotalJobs == 0 {
		preview.Warnings = append(compactStrings(preview.Warnings), "no runtime-supported targets matched suite cases and selectors")
	}
}

func (h APIHandlers) renderCaseVersion(ctx context.Context, versionID uint64, input renderTemplateRequest) (map[string]any, error) {
	var version domain.TestCaseVersion
	if err := h.DB.WithContext(ctx).First(&version, versionID).Error; err != nil {
		return nil, err
	}
	var testCase domain.TestCase
	if version.TestCaseID != 0 {
		if err := h.DB.WithContext(ctx).First(&testCase, version.TestCaseID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	var model domain.Model
	if input.ModelID != 0 {
		if err := h.DB.WithContext(ctx).First(&model, input.ModelID).Error; err != nil {
			return nil, err
		}
	}
	var provider domain.Provider
	if input.ProviderID != 0 {
		if err := h.DB.WithContext(ctx).First(&provider, input.ProviderID).Error; err != nil {
			return nil, err
		}
	} else if model.ProviderID != 0 {
		_ = h.DB.WithContext(ctx).First(&provider, model.ProviderID).Error
	}
	var key domain.ProviderKey
	if input.ProviderKeyID != 0 {
		if err := h.DB.WithContext(ctx).First(&key, input.ProviderKeyID).Error; err != nil {
			return nil, err
		}
	}
	var suite domain.Suite
	var suiteVersion domain.SuiteVersion
	if input.SuiteID != 0 {
		if err := h.DB.WithContext(ctx).First(&suite, input.SuiteID).Error; err != nil {
			return nil, err
		}
		if suite.CurrentVersionID != nil {
			_ = h.DB.WithContext(ctx).First(&suiteVersion, *suite.CurrentVersionID).Error
		}
	}
	return templateservice.NewService(httpFixtureLoader{db: h.DB}).Render(ctx, templateservice.RenderInput{
		Template:     version.RequestTemplate,
		Model:        model,
		Provider:     provider,
		ProviderKey:  key,
		FixtureRefs:  version.FixtureRefs,
		Fixtures:     input.Fixtures,
		Suite:        suite,
		SuiteVersion: suiteVersion,
		TestCase:     testCase,
		CaseVersion:  version,
		Runtime:      input.Runtime,
	})
}

type httpFixtureLoader struct {
	db *gorm.DB
}

func (l httpFixtureLoader) LoadFixture(ctx context.Context, ref templateservice.FixtureRef) (any, error) {
	if l.db == nil || ref.ID == 0 {
		return nil, templateservice.ErrFixtureNotFound
	}
	var fixture domain.Fixture
	if err := l.db.WithContext(ctx).Where("deleted_at IS NULL").First(&fixture, ref.ID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, templateservice.ErrFixtureNotFound
		}
		return nil, err
	}
	content, _ := jsonAny(fixture.Content)
	out := map[string]any{
		"id":        fixture.ID,
		"name":      fixture.Name,
		"kind":      fixture.Kind,
		"content":   content,
		"sourceUrl": fixture.SourceURL,
		"checksum":  fixture.Checksum,
		"metadata":  map[string]any(fixture.Metadata),
	}
	if text, ok := content.(string); ok {
		out["text"] = text
	}
	if fixture.ArtifactID != nil {
		out["artifactId"] = *fixture.ArtifactID
		var artifact domain.Artifact
		if err := l.db.WithContext(ctx).First(&artifact, *fixture.ArtifactID).Error; err == nil {
			out["objectUri"] = artifact.ObjectURI
			out["mimeType"] = artifact.MimeType
			out["sizeBytes"] = artifact.SizeBytes
		}
	}
	return out, nil
}

func writeDomainError(w http.ResponseWriter, r *http.Request, err error, code string, message string) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		WriteError(w, r, http.StatusNotFound, code, message, map[string]any{"reason": err.Error()})
	case errors.Is(err, suiteservice.ErrInvalidAssertion), errors.Is(err, suiteservice.ErrInvalidFixtureKind), errors.Is(err, suiteservice.ErrEmptySuiteCases), errors.Is(err, catalogservice.ErrMissingModelExternalID), errors.Is(err, catalogservice.ErrInvalidModelStatus), errors.Is(err, catalogservice.ErrInvalidContextWindow), errors.Is(err, catalogservice.ErrMissingCapability):
		WriteError(w, r, http.StatusBadRequest, code, message, map[string]any{"reason": err.Error()})
	default:
		WriteError(w, r, http.StatusInternalServerError, code, message, map[string]any{"reason": err.Error()})
	}
}

func jsonAny(raw datatypes.JSON) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	return value, nil
}

func optionalInt(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}

func optionalInt64(value int64) *int64 {
	if value <= 0 {
		return nil
	}
	return &value
}

func optionalFloat(value float64) *float64 {
	if value <= 0 {
		return nil
	}
	return &value
}

func optionalCapability(value domain.Capability) *domain.Capability {
	if value == "" {
		return nil
	}
	return &value
}

func firstPositive(values ...int) int {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func exportFilters(input createExportRequest) datatypes.JSONMap {
	filters := datatypes.JSONMap{"name": input.Name, "scope": input.Scope}
	scope := strings.TrimSpace(input.Scope)
	if runID, ok := parseScopeRunID(scope); ok {
		filters["run_id"] = runID
	}
	return filters
}

func parseScopeRunID(scope string) (uint64, bool) {
	for _, prefix := range []string{"run:", "run_id:", "runId:"} {
		if strings.HasPrefix(scope, prefix) {
			value, err := parseUintParam(strings.TrimPrefix(scope, prefix))
			return value, err == nil
		}
	}
	if value, err := parseUintParam(scope); err == nil {
		return value, true
	}
	return 0, false
}

func parseResultQuery(r *http.Request, page Page, sort Sort) (resultservice.Query, error) {
	values := r.URL.Query()
	query := resultservice.Query{
		Limit:  page.Limit,
		Offset: page.Offset,
		SortBy: sort.Field,
	}
	if sort.Desc {
		query.SortDir = "desc"
	} else {
		query.SortDir = "asc"
	}
	uintFields := map[string]func(uint64){
		"run_id":          func(value uint64) { query.RunID = &value },
		"runId":           func(value uint64) { query.RunID = &value },
		"provider_id":     func(value uint64) { query.ProviderID = &value },
		"providerId":      func(value uint64) { query.ProviderID = &value },
		"provider_key_id": func(value uint64) { query.ProviderKeyID = &value },
		"providerKeyId":   func(value uint64) { query.ProviderKeyID = &value },
		"model_id":        func(value uint64) { query.ModelID = &value },
		"modelId":         func(value uint64) { query.ModelID = &value },
		"test_case_id":    func(value uint64) { query.TestCaseID = &value },
		"testCaseId":      func(value uint64) { query.TestCaseID = &value },
	}
	for field, set := range uintFields {
		if raw := strings.TrimSpace(values.Get(field)); raw != "" {
			value, err := parseUintParam(raw)
			if err != nil {
				return query, fmt.Errorf("%s: %w", field, err)
			}
			set(value)
		}
	}
	if raw := strings.TrimSpace(values.Get("capability")); raw != "" {
		capability := domain.Capability(raw)
		query.Capability = &capability
	}
	if raw := strings.TrimSpace(values.Get("status")); raw != "" {
		status := domain.ResultStatus(raw)
		query.Status = &status
	}
	if raw := strings.TrimSpace(values.Get("error_class")); raw != "" {
		errorClass := domain.ErrorClass(raw)
		query.ErrorClass = &errorClass
	}
	if raw := strings.TrimSpace(values.Get("errorClass")); raw != "" {
		errorClass := domain.ErrorClass(raw)
		query.ErrorClass = &errorClass
	}
	if raw := strings.TrimSpace(values.Get("latency_min")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return query, fmt.Errorf("latency_min: %w", err)
		}
		query.LatencyMin = &value
	}
	if raw := strings.TrimSpace(values.Get("latency_max")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return query, fmt.Errorf("latency_max: %w", err)
		}
		query.LatencyMax = &value
	}
	timeFields := map[string]func(time.Time){
		"created_from":  func(value time.Time) { query.CreatedFrom = &value },
		"created_to":    func(value time.Time) { query.CreatedTo = &value },
		"finished_from": func(value time.Time) { query.FinishedFrom = &value },
		"finished_to":   func(value time.Time) { query.FinishedTo = &value },
	}
	for field, set := range timeFields {
		if raw := strings.TrimSpace(values.Get(field)); raw != "" {
			value, err := parseQueryTime(raw)
			if err != nil {
				return query, fmt.Errorf("%s: %w", field, err)
			}
			set(value)
		}
	}
	if raw := strings.TrimSpace(values.Get("has_artifacts")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return query, fmt.Errorf("has_artifacts: %w", err)
		}
		query.HasArtifacts = &value
	}
	if raw := strings.TrimSpace(values.Get("hasArtifacts")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return query, fmt.Errorf("hasArtifacts: %w", err)
		}
		query.HasArtifacts = &value
	}
	if err := applyResultFilters(&query, ParseFilters(r, allowedResultFilters())); err != nil {
		return query, err
	}
	return query, nil
}

func parseCapabilityMatrixQuery(r *http.Request) (catalogservice.MatrixQuery, error) {
	values := r.URL.Query()
	var query catalogservice.MatrixQuery
	for name, set := range map[string]func(uint64){
		"provider_id":     func(value uint64) { query.ProviderID = &value },
		"providerId":      func(value uint64) { query.ProviderID = &value },
		"provider_key_id": func(value uint64) { query.ProviderKeyID = &value },
		"providerKeyId":   func(value uint64) { query.ProviderKeyID = &value },
		"key_id":          func(value uint64) { query.ProviderKeyID = &value },
		"keyId":           func(value uint64) { query.ProviderKeyID = &value },
		"model_id":        func(value uint64) { query.ModelID = &value },
		"modelId":         func(value uint64) { query.ModelID = &value },
	} {
		if raw := strings.TrimSpace(values.Get(name)); raw != "" {
			value, err := parseUintParam(raw)
			if err != nil {
				return query, fmt.Errorf("%s: %w", name, err)
			}
			set(value)
		}
	}
	if raw := strings.TrimSpace(values.Get("capability")); raw != "" {
		value := domain.Capability(raw)
		query.Capability = &value
	}
	if raw := strings.TrimSpace(values.Get("source")); raw != "" {
		value := domain.CapabilitySource(raw)
		query.Source = &value
	}
	if raw := strings.TrimSpace(values.Get("confidence")); raw != "" {
		query.Confidence = &raw
	}
	if raw := strings.TrimSpace(firstNonEmpty(values.Get("probe_status"), values.Get("probeStatus"))); raw != "" {
		value := domain.ProbeStatus(raw)
		query.ProbeStatus = &value
	}
	return query, nil
}

func applyResultFilters(query *resultservice.Query, filters []Filter) error {
	for _, filter := range filters {
		switch filter.Field {
		case "run_id", "provider_id", "provider_key_id", "model_id", "test_case_id":
			value, err := parseUintParam(filter.Value)
			if err != nil {
				return fmt.Errorf("filter %s: %w", filter.Field, err)
			}
			switch filter.Field {
			case "run_id":
				query.RunID = &value
			case "provider_id":
				query.ProviderID = &value
			case "provider_key_id":
				query.ProviderKeyID = &value
			case "model_id":
				query.ModelID = &value
			case "test_case_id":
				query.TestCaseID = &value
			}
		case "capability":
			value := domain.Capability(filter.Value)
			query.Capability = &value
		case "status":
			value := domain.ResultStatus(filter.Value)
			query.Status = &value
		case "error_class":
			value := domain.ErrorClass(filter.Value)
			query.ErrorClass = &value
		case "latency":
			value, err := strconv.ParseInt(filter.Value, 10, 64)
			if err != nil {
				return fmt.Errorf("filter latency: %w", err)
			}
			switch filter.Op {
			case "gte", "min", ">=":
				query.LatencyMin = &value
			case "lte", "max", "<=":
				query.LatencyMax = &value
			default:
				return fmt.Errorf("filter latency unsupported op %q", filter.Op)
			}
		case "created_at", "finished_at":
			value, err := parseQueryTime(filter.Value)
			if err != nil {
				return fmt.Errorf("filter %s: %w", filter.Field, err)
			}
			switch {
			case filter.Field == "created_at" && (filter.Op == "gte" || filter.Op == "from" || filter.Op == ">="):
				query.CreatedFrom = &value
			case filter.Field == "created_at" && (filter.Op == "lte" || filter.Op == "to" || filter.Op == "<="):
				query.CreatedTo = &value
			case filter.Field == "finished_at" && (filter.Op == "gte" || filter.Op == "from" || filter.Op == ">="):
				query.FinishedFrom = &value
			case filter.Field == "finished_at" && (filter.Op == "lte" || filter.Op == "to" || filter.Op == "<="):
				query.FinishedTo = &value
			default:
				return fmt.Errorf("filter %s unsupported op %q", filter.Field, filter.Op)
			}
		case "has_artifacts":
			value, err := strconv.ParseBool(filter.Value)
			if err != nil {
				return fmt.Errorf("filter has_artifacts: %w", err)
			}
			query.HasArtifacts = &value
		}
	}
	return nil
}

func allowedResultFilters() map[string]bool {
	return map[string]bool{
		"run_id":          true,
		"provider_id":     true,
		"provider_key_id": true,
		"model_id":        true,
		"test_case_id":    true,
		"capability":      true,
		"status":          true,
		"error_class":     true,
		"latency":         true,
		"created_at":      true,
		"finished_at":     true,
		"has_artifacts":   true,
	}
}

func parseQueryTime(raw string) (time.Time, error) {
	if value, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return value, nil
	}
	return time.Parse("2006-01-02", raw)
}

func parseUintParam(raw string) (uint64, error) {
	value, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, err
	}
	return value, nil
}

type overviewDTO struct {
	ActiveProviders  int                 `json:"activeProviders"`
	ActiveKeys       int                 `json:"activeKeys"`
	AvailableModels  int                 `json:"availableModels"`
	RunningRuns      int                 `json:"runningRuns"`
	PassRate         float64             `json:"passRate"`
	FailureRate      float64             `json:"failureRate"`
	AvgLatencyMs     float64             `json:"avgLatencyMs"`
	EstimatedCostUSD float64             `json:"estimatedCostUsd"`
	ProviderHealth   []providerHealthDTO `json:"providerHealth"`
	FailureTrends    []failureTrendDTO   `json:"failureTrends"`
	LatestRuns       []runDTO            `json:"latestRuns"`
	KeyIssues        []keyDTO            `json:"keyIssues"`
}

type providerHealthDTO struct {
	Name      string              `json:"name"`
	Status    domain.HealthStatus `json:"status"`
	LatencyMs int                 `json:"latencyMs"`
}

type failureTrendDTO struct {
	Day        string            `json:"day"`
	Count      int               `json:"count"`
	ErrorClass domain.ErrorClass `json:"errorClass"`
}

type providerDTO struct {
	ID            string              `json:"id"`
	Name          string              `json:"name"`
	Kind          domain.ProtocolType `json:"kind"`
	BaseURL       string              `json:"baseUrl"`
	Status        domain.Status       `json:"status"`
	Health        domain.HealthStatus `json:"health"`
	TimeoutMs     int                 `json:"timeoutMs"`
	RatePolicy    string              `json:"ratePolicy"`
	Owner         string              `json:"owner"`
	ActiveKeys    int64               `json:"activeKeys"`
	Models        int64               `json:"models"`
	LastCheckedAt string              `json:"lastCheckedAt"`
	RequestP95Ms  int                 `json:"requestP95Ms"`
	Audit         []any               `json:"audit"`
	Metadata      map[string]any      `json:"metadata"`
}

type keyDTO struct {
	ID               string              `json:"id"`
	ProviderID       string              `json:"providerId"`
	Label            string              `json:"label"`
	KeyPreview       string              `json:"keyPreview"`
	Status           string              `json:"status"`
	Health           domain.HealthStatus `json:"health"`
	Owner            string              `json:"owner"`
	BalanceUSD       *float64            `json:"balanceUsd"`
	QuotaRemaining   string              `json:"quotaRemaining"`
	AccessibleModels int                 `json:"accessibleModels"`
	LastCheckAt      string              `json:"lastCheckAt"`
	RecentFailures   int                 `json:"recentFailures"`
	Audit            []any               `json:"audit"`
}

type modelDTO struct {
	ID                  string               `json:"id"`
	ProviderID          string               `json:"providerId"`
	ProviderName        string               `json:"providerName"`
	ProviderProtocol    domain.ProtocolType  `json:"providerProtocol"`
	ProviderBaseURL     string               `json:"providerBaseUrl"`
	ModelID             string               `json:"modelId"`
	DisplayName         string               `json:"displayName"`
	Owner               string               `json:"owner,omitempty"`
	Family              string               `json:"family,omitempty"`
	Brand               string               `json:"brand,omitempty"`
	Modality            string               `json:"modality,omitempty"`
	AdapterOverride     string               `json:"adapterOverride,omitempty"`
	InvocationProfile   string               `json:"invocationProfile"`
	RuntimeSupported    bool                 `json:"runtimeSupported"`
	RuntimeCapabilities []domain.Capability  `json:"runtimeCapabilities"`
	UnsupportedReasons  []string             `json:"unsupportedReasons,omitempty"`
	Status              string               `json:"status"`
	DiscoveredAt        string               `json:"discoveredAt"`
	KeyAvailability     string               `json:"keyAvailability"`
	Capabilities        []modelCapabilityDTO `json:"capabilities"`
}

type modelCapabilityDTO struct {
	Capability domain.Capability       `json:"capability"`
	Supported  bool                    `json:"supported"`
	Confidence string                  `json:"confidence"`
	Source     domain.CapabilitySource `json:"source"`
	LastRunAt  string                  `json:"lastRunAt"`
	Evidence   string                  `json:"evidence"`
}

type fixtureDTO struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	Content    any            `json:"content,omitempty"`
	ArtifactID string         `json:"artifactId,omitempty"`
	SourceURL  string         `json:"sourceUrl"`
	Checksum   string         `json:"checksum"`
	Metadata   map[string]any `json:"metadata"`
	CreatedAt  string         `json:"createdAt"`
	UpdatedAt  string         `json:"updatedAt"`
}

type testCaseDTO struct {
	ID               string            `json:"id"`
	CurrentVersionID string            `json:"currentVersionId,omitempty"`
	Version          int               `json:"version,omitempty"`
	VersionBinding   string            `json:"versionBinding,omitempty"`
	Name             string            `json:"name"`
	Description      string            `json:"description"`
	Capability       domain.Capability `json:"capability"`
	Status           domain.Status     `json:"status"`
	FixtureCount     int               `json:"fixtureCount"`
	AssertionCount   int               `json:"assertionCount"`
	TimeoutMs        int               `json:"timeoutMs"`
	Tags             []string          `json:"tags"`
	CostWeight       float64           `json:"costWeight"`
	RequestTemplate  any               `json:"requestTemplate,omitempty"`
	FixtureRefs      map[string]any    `json:"fixtureRefs,omitempty"`
	Assertions       []assertionDTO    `json:"assertions,omitempty"`
	UpdatedAt        string            `json:"updatedAt"`
}

type assertionDTO struct {
	ID        string         `json:"id,omitempty"`
	Kind      string         `json:"kind"`
	Path      string         `json:"path"`
	Expected  any            `json:"expected"`
	Config    map[string]any `json:"config"`
	SortOrder int            `json:"sortOrder"`
}

type suiteDTO struct {
	ID                string         `json:"id"`
	CurrentVersionID  string         `json:"currentVersionId,omitempty"`
	Version           int            `json:"version,omitempty"`
	Name              string         `json:"name"`
	Description       string         `json:"description"`
	Status            domain.Status  `json:"status"`
	Cases             []testCaseDTO  `json:"cases"`
	TargetProviders   []string       `json:"targetProviders"`
	TargetModels      []string       `json:"targetModels"`
	Concurrency       int            `json:"concurrency"`
	BudgetUSD         float64        `json:"budgetUsd"`
	Schedule          string         `json:"schedule"`
	Tags              map[string]any `json:"tags"`
	Metadata          map[string]any `json:"metadata"`
	CaseSelectors     map[string]any `json:"caseSelectors,omitempty"`
	TargetSelectors   map[string]any `json:"targetSelectors,omitempty"`
	ConcurrencyPolicy map[string]any `json:"concurrencyPolicy,omitempty"`
	BudgetPolicy      map[string]any `json:"budgetPolicy,omitempty"`
	UpdatedAt         string         `json:"updatedAt"`
}

type suitePreviewDTO struct {
	PreviewID        string              `json:"previewId,omitempty"`
	Jobs             int                 `json:"jobs"`
	RawJobs          int                 `json:"rawJobs"`
	BlockedJobs      int                 `json:"blockedJobs"`
	TargetProviders  int                 `json:"targetProviders"`
	TargetKeys       int                 `json:"targetKeys"`
	TargetModels     int                 `json:"targetModels"`
	Capabilities     []domain.Capability `json:"capabilities"`
	EstimatedCostUSD float64             `json:"estimatedCostUsd"`
	MediaTasks       int                 `json:"mediaTasks"`
	Warnings         []string            `json:"warnings,omitempty"`
	SampleJobs       []map[string]any    `json:"sampleJobs,omitempty"`
	BlockedTargets   []map[string]any    `json:"blockedTargets,omitempty"`
	TargetGroups     []map[string]any    `json:"targetGroups,omitempty"`
}

type adapterRuntimeDTO struct {
	ID           string                `json:"id"`
	Protocols    []domain.ProtocolType `json:"protocols"`
	Capabilities []domain.Capability   `json:"capabilities"`
}

type suiteTargetCandidatesDTO struct {
	Models   []suiteTargetCandidateDTO `json:"models"`
	Groups   []suiteTargetGroupDTO     `json:"groups"`
	Summary  map[string]int            `json:"summary"`
	Adapters []adapterRuntimeDTO       `json:"adapters"`
}

type suiteTargetCandidateDTO struct {
	ID                   string              `json:"id"`
	ProviderID           string              `json:"providerId"`
	ProviderName         string              `json:"providerName"`
	ProviderProtocol     domain.ProtocolType `json:"providerProtocol"`
	ProviderBaseURL      string              `json:"providerBaseUrl"`
	ModelID              string              `json:"modelId"`
	DisplayName          string              `json:"displayName"`
	Family               string              `json:"family,omitempty"`
	Brand                string              `json:"brand,omitempty"`
	Modality             string              `json:"modality,omitempty"`
	Status               string              `json:"status"`
	KeyCount             int                 `json:"keyCount"`
	Capabilities         []domain.Capability `json:"capabilities"`
	SelectedCapabilities []domain.Capability `json:"selectedCapabilities"`
	RuntimeCapabilities  []domain.Capability `json:"runtimeCapabilities"`
	InvocationProfile    string              `json:"invocationProfile"`
	AdapterID            string              `json:"adapterId"`
	Runnable             bool                `json:"runnable"`
	Reasons              []string            `json:"reasons,omitempty"`
}

type suiteTargetGroupDTO struct {
	Key      string   `json:"key"`
	Type     string   `json:"type"`
	Label    string   `json:"label"`
	Count    int      `json:"count"`
	Runnable int      `json:"runnable"`
	ModelIDs []string `json:"modelIds"`
}

type discoveryRunDTO struct {
	ID               string             `json:"id"`
	ProviderID       string             `json:"providerId"`
	ProviderKeyID    string             `json:"providerKeyId,omitempty"`
	ProviderName     string             `json:"providerName"`
	AdapterID        string             `json:"adapterId"`
	Status           string             `json:"status"`
	ErrorClass       *domain.ErrorClass `json:"errorClass,omitempty"`
	ErrorMessage     string             `json:"errorMessage,omitempty"`
	Discovered       int                `json:"discovered"`
	Added            int                `json:"added"`
	Changed          int                `json:"changed"`
	Removed          int                `json:"removed"`
	Stale            int                `json:"stale"`
	StartedAt        string             `json:"startedAt"`
	FinishedAt       string             `json:"finishedAt,omitempty"`
	DurationMs       int64              `json:"durationMs"`
	EvidenceArtifact string             `json:"evidenceArtifact,omitempty"`
}

type capabilityMatrixDTO struct {
	ProviderID      string                  `json:"providerId"`
	ProviderName    string                  `json:"providerName"`
	ModelID         string                  `json:"modelId"`
	ExternalModelID string                  `json:"externalModelId"`
	DisplayName     string                  `json:"displayName"`
	ModelStatus     string                  `json:"modelStatus"`
	Capability      domain.Capability       `json:"capability"`
	Supported       bool                    `json:"supported"`
	Source          domain.CapabilitySource `json:"source"`
	Confidence      string                  `json:"confidence"`
	ProbeStatus     domain.ProbeStatus      `json:"probeStatus"`
	LastProbedAt    string                  `json:"lastProbedAt"`
	KeyAvailability map[string]int64        `json:"keyAvailability"`
	Evidence        string                  `json:"evidence"`
	Details         map[string]any          `json:"details"`
}

type runDTO struct {
	ID               string           `json:"id"`
	SuiteName        string           `json:"suiteName"`
	Status           domain.RunStatus `json:"status"`
	Progress         int              `json:"progress"`
	TotalJobs        int              `json:"totalJobs"`
	Passed           int              `json:"passed"`
	Failed           int              `json:"failed"`
	Errored          int              `json:"errored"`
	Queued           int              `json:"queued"`
	StartedAt        string           `json:"startedAt"`
	FinishedAt       string           `json:"finishedAt,omitempty"`
	EstimatedCostUSD float64          `json:"estimatedCostUsd"`
	InitiatedBy      string           `json:"initiatedBy"`
	Jobs             []jobDTO         `json:"jobs"`
}

type runProgressDTO struct {
	RunID         string           `json:"runId"`
	Status        domain.RunStatus `json:"status"`
	TotalJobs     int              `json:"totalJobs"`
	QueuedJobs    int              `json:"queuedJobs"`
	RunningJobs   int              `json:"runningJobs"`
	PollingJobs   int              `json:"pollingJobs"`
	PassedJobs    int              `json:"passedJobs"`
	FailedJobs    int              `json:"failedJobs"`
	SkippedJobs   int              `json:"skippedJobs"`
	CanceledJobs  int              `json:"canceledJobs"`
	TimedOutJobs  int              `json:"timedOutJobs"`
	CompletedJobs int              `json:"completedJobs"`
	ProgressPct   int              `json:"progressPct"`
	StartedAt     string           `json:"startedAt"`
	FinishedAt    string           `json:"finishedAt,omitempty"`
}

type jobDTO struct {
	ID                string                `json:"id"`
	CaseName          string                `json:"caseName"`
	TargetCandidateID string                `json:"targetCandidateId,omitempty"`
	ProviderID        string                `json:"providerId"`
	ProviderKeyID     string                `json:"providerKeyId"`
	ProviderName      string                `json:"providerName"`
	ProviderBaseURL   string                `json:"providerBaseUrl"`
	ModelRecordID     string                `json:"modelRecordId"`
	ModelID           string                `json:"modelId"`
	Capability        domain.Capability     `json:"capability"`
	AdapterID         string                `json:"adapterId,omitempty"`
	EndpointFamily    string                `json:"endpointFamily,omitempty"`
	InvocationMode    domain.InvocationMode `json:"invocationMode,omitempty"`
	InvocationProfile string                `json:"invocationProfile,omitempty"`
	ProfileSource     string                `json:"profileSource,omitempty"`
	Status            domain.JobStatus      `json:"status"`
	Attempts          int                   `json:"attempts"`
	Queue             string                `json:"queue"`
	LatencyMs         *int64                `json:"latencyMs"`
	ErrorClass        *domain.ErrorClass    `json:"errorClass,omitempty"`
	ErrorMessage      string                `json:"errorMessage,omitempty"`
}

type resultDTO struct {
	ID                 string                `json:"id"`
	RunID              string                `json:"runId"`
	SuiteName          string                `json:"suiteName"`
	CaseName           string                `json:"caseName"`
	ProviderID         string                `json:"providerId"`
	ProviderKeyID      string                `json:"providerKeyId"`
	ProviderName       string                `json:"providerName"`
	ProviderBaseURL    string                `json:"providerBaseUrl"`
	ProviderProtocol   domain.ProtocolType   `json:"providerProtocol"`
	ModelRecordID      string                `json:"modelRecordId"`
	ModelID            string                `json:"modelId"`
	ModelDisplayName   string                `json:"modelDisplayName,omitempty"`
	ModelBrand         string                `json:"modelBrand,omitempty"`
	ModelFamily        string                `json:"modelFamily,omitempty"`
	ModelModality      string                `json:"modelModality,omitempty"`
	TestCaseID         string                `json:"testCaseId"`
	Capability         domain.Capability     `json:"capability"`
	TargetCandidateID  string                `json:"targetCandidateId,omitempty"`
	AdapterID          string                `json:"adapterId,omitempty"`
	EndpointFamily     string                `json:"endpointFamily,omitempty"`
	InvocationMode     domain.InvocationMode `json:"invocationMode,omitempty"`
	InvocationProfile  string                `json:"invocationProfile,omitempty"`
	ProfileSource      string                `json:"profileSource,omitempty"`
	ProfileSnapshot    map[string]any        `json:"profileSnapshot,omitempty"`
	Status             domain.ResultStatus   `json:"status"`
	LatencyMs          int64                 `json:"latencyMs"`
	TTFBMs             *int64                `json:"ttfbMs"`
	Usage              map[string]any        `json:"usage"`
	CostUSD            *float64              `json:"costUsd"`
	AssertionsPassed   int                   `json:"assertionsPassed"`
	AssertionsTotal    int                   `json:"assertionsTotal"`
	ErrorClass         *domain.ErrorClass    `json:"errorClass,omitempty"`
	ErrorMessage       string                `json:"errorMessage,omitempty"`
	ProviderStatusCode *int                  `json:"providerStatusCode,omitempty"`
	StreamEvents       int                   `json:"streamEvents"`
	Artifacts          []any                 `json:"artifacts"`
	Attempts           []attemptDTO          `json:"attempts"`
	NormalizedRequest  map[string]any        `json:"normalizedRequest"`
	NormalizedResponse map[string]any        `json:"normalizedResponse"`
	RawRequest         map[string]any        `json:"rawRequest"`
	RawResponse        map[string]any        `json:"rawResponse"`
	OutputSummary      map[string]any        `json:"outputSummary"`
	AssertionSummary   map[string]any        `json:"assertionSummary"`
	StreamMetrics      map[string]any        `json:"streamMetrics"`
	CreatedAt          string                `json:"createdAt"`
	FinishedAt         string                `json:"finishedAt,omitempty"`
}

type attemptDTO struct {
	ID                string                `json:"id"`
	AttemptNo         int                   `json:"attemptNo"`
	AdapterID         string                `json:"adapterId,omitempty"`
	EndpointFamily    string                `json:"endpointFamily,omitempty"`
	InvocationMode    domain.InvocationMode `json:"invocationMode,omitempty"`
	InvocationProfile string                `json:"invocationProfile,omitempty"`
	ProfileSource     string                `json:"profileSource,omitempty"`
	Status            domain.ResultStatus   `json:"status"`
	StartedAt         string                `json:"startedAt"`
	FinishedAt        string                `json:"finishedAt,omitempty"`
	DurationMs        int64                 `json:"durationMs"`
	RetryReason       string                `json:"retryReason,omitempty"`
	TraceID           string                `json:"traceId"`
	ErrorClass        *domain.ErrorClass    `json:"errorClass,omitempty"`
	ErrorMessage      string                `json:"errorMessage,omitempty"`
	LatencyMs         *int64                `json:"latencyMs"`
	TTFBMs            *int64                `json:"ttfbMs"`
	StreamEventCount  int                   `json:"streamEventCount"`
	RequestMetadata   map[string]any        `json:"requestMetadata"`
	ResponseMetadata  map[string]any        `json:"responseMetadata"`
}

type exportDTO struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Format      domain.ExportType   `json:"format"`
	Status      domain.ExportStatus `json:"status"`
	CreatedAt   string              `json:"createdAt"`
	RequestedBy string              `json:"requestedBy"`
	Scope       string              `json:"scope"`
	Artifact    any                 `json:"artifact,omitempty"`
}

func providerDTOs(db *gorm.DB, providers []domain.Provider) []providerDTO {
	out := make([]providerDTO, 0, len(providers))
	for _, provider := range providers {
		out = append(out, toProviderDTO(db, provider))
	}
	return out
}

func toProviderDTO(db *gorm.DB, provider domain.Provider) providerDTO {
	var activeKeys, models int64
	if db != nil {
		_ = db.Model(&domain.ProviderKey{}).Where("provider_id = ? AND status = ?", provider.ID, domain.StatusActive).Count(&activeKeys).Error
		_ = db.Model(&domain.Model{}).Where("provider_id = ?", provider.ID).Count(&models).Error
	}
	return providerDTO{
		ID:            fmt.Sprint(provider.ID),
		Name:          displayProviderName(provider),
		Kind:          provider.Protocol,
		BaseURL:       provider.BaseURL,
		Status:        provider.Status,
		Health:        provider.HealthStatus,
		TimeoutMs:     provider.TimeoutMillis,
		RatePolicy:    displayJSONPolicy(provider.RatePolicy),
		Owner:         stringFromJSON(provider.Metadata, "owner", "system"),
		ActiveKeys:    activeKeys,
		Models:        models,
		LastCheckedAt: formatTime(provider.LastCheckedAt),
		RequestP95Ms:  0,
		Audit:         []any{},
		Metadata:      mapStringAny(provider.Metadata),
	}
}

func keyDTOs(keys []domain.ProviderKey) []keyDTO {
	out := make([]keyDTO, 0, len(keys))
	for _, key := range keys {
		out = append(out, toKeyDTO(key))
	}
	return out
}

func toKeyDTO(key domain.ProviderKey) keyDTO {
	return keyDTO{
		ID:               fmt.Sprint(key.ID),
		ProviderID:       fmt.Sprint(key.ProviderID),
		Label:            key.Name,
		KeyPreview:       redactedKey(key.KeyPrefix, key.KeySuffix),
		Status:           string(key.Status),
		Health:           key.HealthStatus,
		Owner:            key.Owner,
		BalanceUSD:       nil,
		QuotaRemaining:   "unknown",
		AccessibleModels: 0,
		LastCheckAt:      formatTime(key.LastCheckedAt),
		RecentFailures:   0,
		Audit:            []any{},
	}
}

func providerNamesFromMap(providers map[uint64]domain.Provider) map[uint64]string {
	out := map[uint64]string{}
	for id, provider := range providers {
		out[id] = displayProviderName(provider)
	}
	return out
}

func (h APIHandlers) modelDTOs(models []domain.Model, providers map[uint64]domain.Provider, capabilities map[uint64][]domain.ModelCapability, profilePresets []domain.ModelCallProfile) []modelDTO {
	out := make([]modelDTO, 0, len(models))
	for _, model := range models {
		out = append(out, h.toModelDTO(model, providers[model.ProviderID], capabilities[model.ID], profilePresets))
	}
	return out
}

func (h APIHandlers) toModelDTO(model domain.Model, provider domain.Provider, capabilities []domain.ModelCapability, profilePresets []domain.ModelCallProfile) modelDTO {
	providerName := providerName(provider, model.ProviderID)
	capabilityDTOs := capabilityDTOs(capabilities)
	runtimeCapabilities, reasons := h.runtimeCapabilities(provider, model, capabilities, profilePresets)
	capForProfile := dominantCapability(runtimeCapabilities, capabilities)
	profilePreset := selectModelCallProfile(profilePresets, provider.ID, model.ID, capForProfile)
	snapshot, _ := routing.Resolve(routing.ResolveInput{
		Provider:      provider,
		Model:         model,
		Capability:    capForProfile,
		ProfilePreset: profilePreset,
	})
	profile := routing.ProfileName(snapshot)
	if profile == "" && capForProfile != "" {
		profile = invocationProfileFor(provider.Protocol, model, capForProfile)
	}
	return modelDTO{
		ID:                  fmt.Sprint(model.ID),
		ProviderID:          fmt.Sprint(model.ProviderID),
		ProviderName:        providerName,
		ProviderProtocol:    provider.Protocol,
		ProviderBaseURL:     provider.BaseURL,
		ModelID:             model.ExternalID,
		DisplayName:         model.DisplayName,
		Owner:               model.Owner,
		Family:              model.Family,
		Brand:               modelBrand(model),
		Modality:            modelModality(model, capabilities),
		AdapterOverride:     model.AdapterOverride,
		InvocationProfile:   profile,
		RuntimeSupported:    len(runtimeCapabilities) > 0,
		RuntimeCapabilities: runtimeCapabilities,
		UnsupportedReasons:  reasons,
		Status:              modelStatus(model.Status),
		DiscoveredAt:        formatTime(model.DiscoveredAt),
		KeyAvailability:     "unknown",
		Capabilities:        capabilityDTOs,
	}
}

func capabilityDTOs(capabilities []domain.ModelCapability) []modelCapabilityDTO {
	out := make([]modelCapabilityDTO, 0, len(capabilities))
	for _, capability := range capabilities {
		out = append(out, modelCapabilityDTO{
			Capability: capability.Capability,
			Supported:  capability.ProbeStatus != domain.ProbeFailed && capability.ProbeStatus != domain.ProbeUnsupported,
			Confidence: string(capability.Source),
			Source:     capability.Source,
			LastRunAt:  formatTime(capability.LastProbedAt),
			Evidence:   stringFromJSON(capability.Details, "evidence", string(capability.ProbeStatus)),
		})
	}
	return out
}

func (h APIHandlers) runtimeCapabilities(provider domain.Provider, model domain.Model, capabilities []domain.ModelCapability, profilePresets []domain.ModelCallProfile) ([]domain.Capability, []string) {
	supported := make([]domain.Capability, 0, len(capabilities))
	var reasons []string
	for _, capability := range capabilities {
		if capability.ProbeStatus == domain.ProbeFailed || capability.ProbeStatus == domain.ProbeUnsupported {
			continue
		}
		support := h.runtimeSupport(provider, model, capability.Capability, true, selectModelCallProfile(profilePresets, provider.ID, model.ID, capability.Capability))
		if support.Supported {
			supported = append(supported, capability.Capability)
			continue
		}
		reasons = append(reasons, support.Reason)
	}
	sortCapabilities(supported)
	return supported, compactStrings(reasons)
}

type runtimeSupportDecision struct {
	Supported bool
	AdapterID string
	Profile   string
	Reason    string
}

func (h APIHandlers) runtimeSupport(provider domain.Provider, model domain.Model, capability domain.Capability, metadataAvailable bool, profilePreset *domain.ModelCallProfile) runtimeSupportDecision {
	snapshot, _ := routing.Resolve(routing.ResolveInput{
		Provider:      provider,
		Model:         model,
		Capability:    capability,
		ProfilePreset: profilePreset,
	})
	decision := runtimeSupportDecision{
		AdapterID: snapshot.AdapterID,
		Profile:   routing.ProfileName(snapshot),
	}
	if !metadataAvailable || provider.ID == 0 || model.ID == 0 || capability == "" {
		decision.Reason = "runtime metadata unavailable"
		return decision
	}
	if h.Adapters == nil {
		decision.Reason = "adapter registry is not configured"
		return decision
	}
	if adapter, ok := h.Adapters.Get(snapshot.AdapterID); ok {
		if adapterSupportsProtocolCapability(adapter, snapshot.ProviderProtocol, capability) {
			if profilePreset == nil && !profileSupportedForRuntime(provider.Protocol, capability, decision.Profile) {
				decision.Reason = fmt.Sprintf("invocation profile %s is not supported for %s/%s", decision.Profile, provider.Protocol, capability)
				return decision
			}
			decision.Supported = true
			return decision
		}
		decision.Reason = fmt.Sprintf("adapter %s does not support %s/%s", snapshot.AdapterID, snapshot.ProviderProtocol, capability)
		return decision
	}
	if h.Adapters.Supports(provider.Protocol, capability, model.AdapterOverride) && profileSupportedForRuntime(provider.Protocol, capability, decision.Profile) {
		decision.Supported = true
		return decision
	}
	decision.Reason = fmt.Sprintf("%s/%s has no registered adapter", provider.Protocol, capability)
	if model.AdapterOverride != "" {
		decision.Reason = fmt.Sprintf("%s override does not support %s/%s", model.AdapterOverride, provider.Protocol, capability)
	}
	return decision
}

func profileSupportedForRuntime(protocol domain.ProtocolType, capability domain.Capability, profile string) bool {
	switch protocol {
	case domain.ProtocolOpenAICompatible, domain.ProtocolNewAPICompatible, domain.ProtocolTuziCompatible:
		switch capability {
		case domain.CapabilityChat, domain.CapabilityVision, domain.CapabilityFunctionTools:
			return profile == "openai.chat_completions"
		case domain.CapabilityChatStream:
			return profile == "openai.chat_completions.stream"
		case domain.CapabilityEmbedding:
			return profile == "openai.embeddings"
		case domain.CapabilityImage:
			return profile == "openai.images_generations"
		default:
			return false
		}
	case domain.ProtocolGeminiNative:
		switch capability {
		case domain.CapabilityChat, domain.CapabilityVision, domain.CapabilityAudio, domain.CapabilityVideo:
			return profile == "gemini.generate_content"
		case domain.CapabilityChatStream:
			return profile == "gemini.stream_generate_content"
		default:
			return false
		}
	case domain.ProtocolAsyncMedia:
		switch capability {
		case domain.CapabilityImage, domain.CapabilityVideo, domain.CapabilityAudio, domain.CapabilityAsyncTask:
			return profile == "generic.async_media"
		default:
			return false
		}
	default:
		return false
	}
}

func adapterSupportsProtocolCapability(adapter adapters.ProviderAdapter, protocol domain.ProtocolType, capability domain.Capability) bool {
	protocolOK := false
	for _, supported := range adapter.Protocols() {
		if supported == protocol {
			protocolOK = true
			break
		}
	}
	if !protocolOK {
		return false
	}
	for _, supported := range adapter.Capabilities() {
		if supported == capability {
			return true
		}
	}
	return false
}

func dominantCapability(runtime []domain.Capability, capabilities []domain.ModelCapability) domain.Capability {
	if len(runtime) > 0 {
		return runtime[0]
	}
	for _, capability := range capabilities {
		if capability.ProbeStatus != domain.ProbeFailed && capability.ProbeStatus != domain.ProbeUnsupported {
			return capability.Capability
		}
	}
	return ""
}

func sortCapabilities(values []domain.Capability) {
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
}

func compactStrings(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func adapterRuntimeDTOsFromRegistry(registry *adapters.Registry) []adapterRuntimeDTO {
	if registry == nil {
		return []adapterRuntimeDTO{}
	}
	return adapterRuntimeDTOs(registry.SupportMatrix())
}

func adapterRuntimeDTOs(values []adapters.AdapterSupport) []adapterRuntimeDTO {
	out := make([]adapterRuntimeDTO, 0, len(values))
	for _, value := range values {
		out = append(out, adapterRuntimeDTO{
			ID:           value.ID,
			Protocols:    value.Protocols,
			Capabilities: value.Capabilities,
		})
	}
	return out
}

func (h APIHandlers) suiteTargetCandidate(provider domain.Provider, model domain.Model, capabilities []domain.ModelCapability, keyCount int, requested map[domain.Capability]struct{}, profilePresets []domain.ModelCallProfile) suiteTargetCandidateDTO {
	catalogCaps := supportedCatalogCapabilities(capabilities)
	selected := filterCapabilities(catalogCaps, requested)
	runtimeCaps, runtimeReasons := h.runtimeCapabilities(provider, model, capabilities, profilePresets)
	selectedRuntime := filterCapabilities(runtimeCaps, requested)
	reasons := append([]string{}, runtimeReasons...)
	if provider.Status != domain.StatusActive {
		reasons = append(reasons, fmt.Sprintf("provider status is %s", provider.Status))
	}
	if provider.HealthStatus == domain.HealthUnhealthy {
		reasons = append(reasons, "provider health is unhealthy")
	}
	if model.Status != domain.StatusActive {
		reasons = append(reasons, fmt.Sprintf("model status is %s", model.Status))
	}
	if keyCount == 0 {
		reasons = append(reasons, "no active healthy key matched this provider")
	}
	if len(requested) > 0 && len(selected) == 0 {
		reasons = append(reasons, "model has no selected capability")
	}
	if len(selected) > 0 && len(selectedRuntime) == 0 {
		reasons = append(reasons, "selected capabilities are not supported by the current adapter runtime")
	}
	capForProfile := dominantCandidateCapability(selectedRuntime, selected, catalogCaps)
	profilePreset := selectModelCallProfile(profilePresets, provider.ID, model.ID, capForProfile)
	support := h.runtimeSupport(provider, model, capForProfile, capForProfile != "", profilePreset)
	if capForProfile != "" && !support.Supported && support.Reason != "" {
		reasons = append(reasons, support.Reason)
	}
	return suiteTargetCandidateDTO{
		ID:                   fmt.Sprint(model.ID),
		ProviderID:           fmt.Sprint(model.ProviderID),
		ProviderName:         providerName(provider, model.ProviderID),
		ProviderProtocol:     provider.Protocol,
		ProviderBaseURL:      provider.BaseURL,
		ModelID:              model.ExternalID,
		DisplayName:          model.DisplayName,
		Family:               model.Family,
		Brand:                modelBrand(model),
		Modality:             modelModality(model, capabilities),
		Status:               modelStatus(model.Status),
		KeyCount:             keyCount,
		Capabilities:         catalogCaps,
		SelectedCapabilities: selected,
		RuntimeCapabilities:  runtimeCaps,
		InvocationProfile:    firstNonEmpty(support.Profile, invocationProfileFor(provider.Protocol, model, capForProfile)),
		AdapterID:            firstNonEmpty(support.AdapterID, adapterIDFor(provider.Protocol, model)),
		Runnable:             provider.Status == domain.StatusActive && provider.HealthStatus != domain.HealthUnhealthy && model.Status == domain.StatusActive && keyCount > 0 && len(selectedRuntime) > 0 && support.Supported,
		Reasons:              compactStrings(reasons),
	}
}

func supportedCatalogCapabilities(capabilities []domain.ModelCapability) []domain.Capability {
	out := make([]domain.Capability, 0, len(capabilities))
	for _, capability := range capabilities {
		if capability.ProbeStatus == domain.ProbeFailed || capability.ProbeStatus == domain.ProbeUnsupported {
			continue
		}
		out = append(out, capability.Capability)
	}
	sortCapabilities(out)
	return out
}

func filterCapabilities(values []domain.Capability, allowed map[domain.Capability]struct{}) []domain.Capability {
	if len(allowed) == 0 {
		return append([]domain.Capability(nil), values...)
	}
	out := make([]domain.Capability, 0, len(values))
	for _, value := range values {
		if _, ok := allowed[value]; ok {
			out = append(out, value)
		}
	}
	sortCapabilities(out)
	return out
}

func dominantCandidateCapability(groups ...[]domain.Capability) domain.Capability {
	for _, group := range groups {
		if len(group) > 0 {
			return group[0]
		}
	}
	return ""
}

func modelBrand(model domain.Model) string {
	if raw, ok := model.Metadata["brand"].(string); ok && strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	for _, value := range []string{model.Owner, model.Family, model.ExternalID} {
		parts := strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
			return r == '-' || r == '_' || r == ':' || r == '/' || r == '.'
		})
		if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
			return parts[0]
		}
	}
	return "unknown"
}

func modelModality(model domain.Model, capabilities []domain.ModelCapability) string {
	if values, ok := stringSliceFromAny(model.Metadata["modalities"]); ok && len(values) > 0 {
		return strings.Join(values, ", ")
	}
	caps := supportedCatalogCapabilities(capabilities)
	if len(caps) == 0 {
		return "unknown"
	}
	modalities := map[string]struct{}{}
	for _, capability := range caps {
		switch capability {
		case domain.CapabilityChat, domain.CapabilityChatStream, domain.CapabilityFunctionTools:
			modalities["text"] = struct{}{}
		case domain.CapabilityEmbedding:
			modalities["embedding"] = struct{}{}
		case domain.CapabilityVision, domain.CapabilityImage:
			modalities["image"] = struct{}{}
		case domain.CapabilityAudio:
			modalities["audio"] = struct{}{}
		case domain.CapabilityVideo:
			modalities["video"] = struct{}{}
		case domain.CapabilityAsyncTask:
			modalities["async"] = struct{}{}
		}
	}
	out := make([]string, 0, len(modalities))
	for modality := range modalities {
		out = append(out, modality)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

func stringSliceFromAny(value any) ([]string, bool) {
	switch typed := value.(type) {
	case []string:
		return compactStrings(typed), true
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return compactStrings(out), true
	default:
		return nil, false
	}
}

func adapterIDFor(protocol domain.ProtocolType, model domain.Model) string {
	if strings.TrimSpace(model.AdapterOverride) != "" {
		return strings.TrimSpace(model.AdapterOverride)
	}
	switch protocol {
	case domain.ProtocolOpenAICompatible:
		return adapters.OpenAICompatibleAdapterID
	case domain.ProtocolNewAPICompatible:
		return adapters.NewAPICompatibleAdapterID
	case domain.ProtocolTuziCompatible:
		return adapters.TuziCompatibleAdapterID
	case domain.ProtocolGeminiNative:
		return adapters.GeminiNativeAdapterID
	case domain.ProtocolAsyncMedia:
		return adapters.GenericAsyncMediaAdapterID
	default:
		return string(protocol)
	}
}

func invocationProfileFor(protocol domain.ProtocolType, model domain.Model, capability domain.Capability) string {
	if raw, ok := model.Metadata["invocation_profile"].(string); ok && strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	switch protocol {
	case domain.ProtocolGeminiNative:
		if capability == domain.CapabilityChatStream {
			return "gemini.stream_generate_content"
		}
		return "gemini.generate_content"
	case domain.ProtocolAnthropicNative:
		if capability == domain.CapabilityChatStream {
			return "anthropic.messages_stream"
		}
		return "anthropic.messages"
	case domain.ProtocolAsyncMedia:
		return "generic.async_media"
	case domain.ProtocolOpenAICompatible, domain.ProtocolNewAPICompatible, domain.ProtocolTuziCompatible:
		switch capability {
		case domain.CapabilityChatStream:
			return "openai.chat_completions.stream"
		case domain.CapabilityEmbedding:
			return "openai.embeddings"
		case domain.CapabilityImage:
			return "openai.images_generations"
		case domain.CapabilityAudio:
			return "openai.audio"
		case domain.CapabilityVideo, domain.CapabilityAsyncTask:
			if protocol == domain.ProtocolTuziCompatible {
				return "tuzi.async_media"
			}
			return "generic.async_media"
		default:
			return "openai.chat_completions"
		}
	default:
		if capability == "" {
			return "unknown"
		}
		return string(protocol) + "." + string(capability)
	}
}

func selectorsFromQuery(r *http.Request) map[string]any {
	values := r.URL.Query()
	selectors := map[string]any{}
	addQuerySelector(selectors, values, "provider_ids", "providerId", "provider_id", "providerIds")
	addQuerySelector(selectors, values, "provider_names", "providerName", "provider_name", "providerNames")
	addQuerySelector(selectors, values, "protocols", "protocol", "provider_protocol", "providerProtocol")
	addQuerySelector(selectors, values, "provider_key_ids", "providerKeyId", "provider_key_id", "providerKeyIds", "key_ids")
	addQuerySelector(selectors, values, "model_ids", "modelId", "model_id", "modelIds")
	addQuerySelector(selectors, values, "external_model_ids", "externalModelId", "external_model_id", "externalModelIds", "model")
	addQuerySelector(selectors, values, "families", "family", "families")
	addQuerySelector(selectors, values, "capabilities", "capability", "capabilities")
	return selectors
}

func addQuerySelector(selectors map[string]any, values map[string][]string, canonical string, keys ...string) {
	var out []string
	for _, key := range keys {
		for _, raw := range values[key] {
			for _, part := range strings.Split(raw, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
	}
	if len(out) > 0 {
		selectors[canonical] = out
	}
}

func queryCapabilities(r *http.Request) map[domain.Capability]struct{} {
	out := map[domain.Capability]struct{}{}
	for _, raw := range r.URL.Query()["capability"] {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out[domain.Capability(trimmed)] = struct{}{}
			}
		}
	}
	for _, raw := range r.URL.Query()["capabilities"] {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out[domain.Capability(trimmed)] = struct{}{}
			}
		}
	}
	return out
}

func queryRunnableAllowed(r *http.Request, runnable bool) bool {
	raw := strings.ToLower(strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("runnable"), r.URL.Query().Get("runtimeSupported"))))
	switch raw {
	case "true", "1", "yes":
		return runnable
	case "false", "0", "no":
		return !runnable
	default:
		return true
	}
}

func selectorAllowsProvider(provider domain.Provider, selectors map[string]any) bool {
	return selectorAllowsUint(provider.ID, selectors, "provider_ids", "providerIds", "providers") &&
		selectorAllowsAnyString([]string{provider.Name, displayProviderName(provider)}, selectors, "provider_names", "providerNames") &&
		selectorAllowsString(string(provider.Protocol), selectors, "protocols", "provider_protocols")
}

func selectorAllowsKey(key domain.ProviderKey, selectors map[string]any) bool {
	return selectorAllowsUint(key.ID, selectors, "provider_key_ids", "providerKeyIds", "key_ids", "keys")
}

func selectorAllowsModel(model domain.Model, selectors map[string]any) bool {
	return selectorAllowsUint(model.ID, selectors, "model_ids", "modelIds", "models") &&
		selectorAllowsString(model.ExternalID, selectors, "external_model_ids", "externalModelIds", "model_external_ids") &&
		selectorAllowsString(model.Family, selectors, "families", "model_families")
}

func selectorAllowsUint(value uint64, selectors map[string]any, keys ...string) bool {
	ids := selectorIDs(selectors, keys...)
	if len(ids) == 0 {
		return true
	}
	for _, id := range ids {
		if id == value {
			return true
		}
	}
	return false
}

func selectorAllowsString(value string, selectors map[string]any, keys ...string) bool {
	values := selectorStringValues(selectors, keys...)
	if len(values) == 0 {
		return true
	}
	value = strings.ToLower(strings.TrimSpace(value))
	for _, item := range values {
		if strings.ToLower(strings.TrimSpace(item)) == value {
			return true
		}
	}
	return false
}

func selectorAllowsAnyString(candidates []string, selectors map[string]any, keys ...string) bool {
	values := selectorStringValues(selectors, keys...)
	if len(values) == 0 {
		return true
	}
	for _, candidate := range candidates {
		candidate = strings.ToLower(strings.TrimSpace(candidate))
		for _, value := range values {
			if strings.ToLower(strings.TrimSpace(value)) == candidate {
				return true
			}
		}
	}
	return false
}

func selectorStringValues(selectors map[string]any, keys ...string) []string {
	var out []string
	for _, key := range keys {
		switch values := selectors[key].(type) {
		case []string:
			out = append(out, values...)
		case []any:
			for _, value := range values {
				if text, ok := value.(string); ok {
					out = append(out, text)
				}
			}
		case string:
			out = append(out, values)
		}
	}
	return compactStrings(out)
}

func suiteTargetSummary(candidates []suiteTargetCandidateDTO) map[string]int {
	summary := map[string]int{"models": len(candidates), "runnable": 0, "blocked": 0}
	for _, candidate := range candidates {
		if candidate.Runnable {
			summary["runnable"]++
		} else {
			summary["blocked"]++
		}
	}
	return summary
}

func suiteTargetGroups(candidates []suiteTargetCandidateDTO) []suiteTargetGroupDTO {
	groups := map[string]*suiteTargetGroupDTO{}
	add := func(groupType, label string, candidate suiteTargetCandidateDTO) {
		label = strings.TrimSpace(label)
		if label == "" {
			label = "unknown"
		}
		key := groupType + ":" + strings.ToLower(label)
		group, ok := groups[key]
		if !ok {
			group = &suiteTargetGroupDTO{Key: key, Type: groupType, Label: label}
			groups[key] = group
		}
		group.Count++
		if candidate.Runnable {
			group.Runnable++
		}
		group.ModelIDs = append(group.ModelIDs, candidate.ID)
	}
	for _, candidate := range candidates {
		add("provider", candidate.ProviderName, candidate)
		add("brand", candidate.Brand, candidate)
		add("family", candidate.Family, candidate)
		add("modality", candidate.Modality, candidate)
		for _, capability := range candidate.Capabilities {
			add("capability", string(capability), candidate)
		}
		add("profile", candidate.InvocationProfile, candidate)
	}
	out := make([]suiteTargetGroupDTO, 0, len(groups))
	for _, group := range groups {
		group.ModelIDs = compactStrings(group.ModelIDs)
		out = append(out, *group)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Label < out[j].Label
	})
	return out
}

func fixtureDTOs(fixtures []domain.Fixture) []fixtureDTO {
	out := make([]fixtureDTO, 0, len(fixtures))
	for _, fixture := range fixtures {
		out = append(out, toFixtureDTO(fixture))
	}
	return out
}

func toFixtureDTO(fixture domain.Fixture) fixtureDTO {
	artifactID := ""
	if fixture.ArtifactID != nil {
		artifactID = fmt.Sprint(*fixture.ArtifactID)
	}
	content, _ := jsonAny(fixture.Content)
	return fixtureDTO{
		ID:         fmt.Sprint(fixture.ID),
		Name:       fixture.Name,
		Kind:       fixture.Kind,
		Content:    content,
		ArtifactID: artifactID,
		SourceURL:  fixture.SourceURL,
		Checksum:   fixture.Checksum,
		Metadata:   map[string]any(fixture.Metadata),
		CreatedAt:  fixture.CreatedAt.Format(time.RFC3339),
		UpdatedAt:  fixture.UpdatedAt.Format(time.RFC3339),
	}
}

func (h APIHandlers) testCaseDTOs(ctx context.Context, cases []domain.TestCase) []testCaseDTO {
	out := make([]testCaseDTO, 0, len(cases))
	for _, testCase := range cases {
		if record, err := suiteservice.NewService(h.DB, h.ArtifactStore).GetTestCase(ctx, testCase.ID); err == nil {
			out = append(out, toTestCaseRecordDTO(*record))
			continue
		}
		out = append(out, testCaseDTOFromCase(testCase))
	}
	return out
}

func testCaseDTOFromCase(testCase domain.TestCase) testCaseDTO {
	current := ""
	if testCase.CurrentVersionID != nil {
		current = fmt.Sprint(*testCase.CurrentVersionID)
	}
	return testCaseDTO{
		ID:               fmt.Sprint(testCase.ID),
		CurrentVersionID: current,
		Name:             testCase.Name,
		Description:      testCase.Description,
		Capability:       testCase.Capability,
		Status:           testCase.Status,
		TimeoutMs:        testCase.TimeoutMillis,
		Tags:             tagList(testCase.Tags),
		CostWeight:       testCase.CostWeight,
		UpdatedAt:        testCase.UpdatedAt.Format(time.RFC3339),
	}
}

func toTestCaseRecordDTO(record suiteservice.TestCaseRecord) testCaseDTO {
	dto := testCaseDTOFromCase(record.Case)
	dto.Version = record.Version.Version
	dto.CurrentVersionID = fmt.Sprint(record.Version.ID)
	dto.RequestTemplate, _ = jsonAny(record.Version.RequestTemplate)
	dto.FixtureRefs = map[string]any(record.Version.FixtureRefs)
	dto.Assertions = assertionDTOs(record.Assertions)
	dto.AssertionCount = len(record.Assertions)
	dto.FixtureCount = countFixtureRefs(record.Version.FixtureRefs)
	dto.TimeoutMs = record.Version.TimeoutMillis
	dto.Tags = tagList(record.Version.Tags)
	dto.CostWeight = record.Version.CostWeight
	return dto
}

func assertionDTOs(assertions []domain.Assertion) []assertionDTO {
	out := make([]assertionDTO, 0, len(assertions))
	for _, assertion := range assertions {
		expected, _ := jsonAny(assertion.Expected)
		out = append(out, assertionDTO{
			ID:        fmt.Sprint(assertion.ID),
			Kind:      assertion.Kind,
			Path:      assertion.Path,
			Expected:  expected,
			Config:    map[string]any(assertion.Config),
			SortOrder: assertion.SortOrder,
		})
	}
	return out
}

func (h APIHandlers) suiteDTOs(ctx context.Context, suites []domain.Suite) []suiteDTO {
	out := make([]suiteDTO, 0, len(suites))
	for _, suite := range suites {
		if record, err := suiteservice.NewService(h.DB, h.ArtifactStore).GetSuite(ctx, suite.ID); err == nil {
			out = append(out, h.suiteRecordDTO(ctx, *record))
		}
	}
	return out
}

func (h APIHandlers) suiteRecordDTO(ctx context.Context, record suiteservice.SuiteRecord) suiteDTO {
	caseDTOs := make([]testCaseDTO, 0, len(record.Cases))
	providerNames := h.providerNames(ctx, mapStringAny(record.Version.TargetSelectors))
	modelNames := h.modelNames(ctx, mapStringAny(record.Version.TargetSelectors))
	for _, suiteCase := range record.Cases {
		if caseRecord, err := suiteservice.NewService(h.DB, h.ArtifactStore).GetTestCase(ctx, suiteCase.TestCaseID); err == nil {
			dto := toTestCaseRecordDTO(*caseRecord)
			if suiteCase.TestCaseVersionID != 0 && suiteCase.TestCaseVersionID != caseRecord.Version.ID {
				var version domain.TestCaseVersion
				if err := h.DB.WithContext(ctx).First(&version, suiteCase.TestCaseVersionID).Error; err == nil {
					dto.Version = version.Version
					dto.CurrentVersionID = fmt.Sprint(version.ID)
					dto.Capability = version.Capability
					dto.TimeoutMs = version.TimeoutMillis
					dto.CostWeight = version.CostWeight
					dto.FixtureRefs = map[string]any(version.FixtureRefs)
					dto.FixtureCount = countFixtureRefs(version.FixtureRefs)
				}
			}
			if suiteCase.VersionBinding != "" {
				dto.VersionBinding = string(suiteCase.VersionBinding)
			}
			caseDTOs = append(caseDTOs, dto)
		}
	}
	current := ""
	if record.Suite.CurrentVersionID != nil {
		current = fmt.Sprint(*record.Suite.CurrentVersionID)
	}
	return suiteDTO{
		ID:                fmt.Sprint(record.Suite.ID),
		CurrentVersionID:  current,
		Version:           record.Version.Version,
		Name:              record.Suite.Name,
		Description:       record.Suite.Description,
		Status:            record.Suite.Status,
		Cases:             caseDTOs,
		TargetProviders:   providerNames,
		TargetModels:      modelNames,
		Concurrency:       intFromJSON(record.Version.ConcurrencyPolicy, "maxConcurrency"),
		BudgetUSD:         floatFromJSON(record.Version.BudgetPolicy, "maxCost"),
		Schedule:          displaySchedule(record.Version.Schedule),
		Tags:              map[string]any(record.Suite.Tags),
		Metadata:          map[string]any(record.Suite.Metadata),
		CaseSelectors:     map[string]any(record.Version.CaseSelectors),
		TargetSelectors:   map[string]any(record.Version.TargetSelectors),
		ConcurrencyPolicy: map[string]any(record.Version.ConcurrencyPolicy),
		BudgetPolicy:      map[string]any(record.Version.BudgetPolicy),
		UpdatedAt:         record.Suite.UpdatedAt.Format(time.RFC3339),
	}
}

func (h APIHandlers) toSuitePreviewDTO(ctx context.Context, previewID string, preview suiteservice.ExpansionPreview, blocked []map[string]any, rawJobs int) suitePreviewDTO {
	enrichment := h.suitePreviewEnrichment(ctx, preview.Jobs)
	sample := make([]map[string]any, 0, minInt(len(preview.Jobs), 20))
	for idx, job := range preview.Jobs {
		if idx >= 20 {
			break
		}
		provider := enrichment.providers[job.ProviderID]
		model := enrichment.models[job.ModelID]
		testCase := enrichment.testCases[job.TestCaseID]
		sample = append(sample, map[string]any{
			"targetCandidateId": optionalUintString(job.TargetCandidateID),
			"testCaseId":        fmt.Sprint(job.TestCaseID),
			"testCaseVersionId": fmt.Sprint(job.TestCaseVersionID),
			"caseName":          testCaseName(testCase, job.TestCaseID),
			"providerId":        fmt.Sprint(job.ProviderID),
			"providerName":      providerName(provider, job.ProviderID),
			"providerProtocol":  provider.Protocol,
			"providerBaseUrl":   provider.BaseURL,
			"providerKeyId":     fmt.Sprint(job.ProviderKeyID),
			"modelRecordId":     fmt.Sprint(job.ModelID),
			"modelId":           modelExternalID(model, job.ModelID),
			"capability":        job.Capability,
			"invocationProfile": profileNameFromJob(job),
			"adapterId":         firstNonEmpty(job.AdapterID, adapterIDFor(provider.Protocol, model)),
			"endpointFamily":    job.EndpointFamily,
			"invocationMode":    job.InvocationMode,
			"profileSource":     job.ProfileSource,
			"estimatedCost":     floatPtrValue(job.EstimatedCost),
			"currency":          job.Currency,
		})
	}
	return suitePreviewDTO{
		PreviewID:        previewID,
		Jobs:             preview.TotalJobs,
		RawJobs:          rawJobs,
		BlockedJobs:      len(blocked),
		TargetProviders:  preview.ProviderCount,
		TargetKeys:       preview.KeyCount,
		TargetModels:     preview.ModelCount,
		Capabilities:     preview.Capabilities,
		EstimatedCostUSD: floatPtrValue(preview.ApproxCost),
		MediaTasks:       preview.MediaTasks,
		Warnings:         preview.Warnings,
		SampleJobs:       sample,
		BlockedTargets:   blocked,
		TargetGroups:     h.suitePreviewTargetGroups(ctx, preview.Jobs),
	}
}

type suitePreviewEnrichment struct {
	providers map[uint64]domain.Provider
	models    map[uint64]domain.Model
	testCases map[uint64]domain.TestCase
}

func (h APIHandlers) suitePreviewEnrichment(ctx context.Context, jobs []suiteservice.JobPreview) suitePreviewEnrichment {
	enrichment := suitePreviewEnrichment{
		providers: map[uint64]domain.Provider{},
		models:    map[uint64]domain.Model{},
		testCases: map[uint64]domain.TestCase{},
	}
	if h.DB == nil || len(jobs) == 0 {
		return enrichment
	}
	providerIDs := map[uint64]struct{}{}
	modelIDs := map[uint64]struct{}{}
	testCaseIDs := map[uint64]struct{}{}
	for _, job := range jobs {
		providerIDs[job.ProviderID] = struct{}{}
		modelIDs[job.ModelID] = struct{}{}
		testCaseIDs[job.TestCaseID] = struct{}{}
	}
	var providers []domain.Provider
	_ = h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(providerIDs)).Find(&providers).Error
	for _, provider := range providers {
		enrichment.providers[provider.ID] = provider
	}
	var models []domain.Model
	_ = h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(modelIDs)).Find(&models).Error
	for _, model := range models {
		enrichment.models[model.ID] = model
	}
	var testCases []domain.TestCase
	_ = h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(testCaseIDs)).Find(&testCases).Error
	for _, testCase := range testCases {
		enrichment.testCases[testCase.ID] = testCase
	}
	return enrichment
}

func (h APIHandlers) suitePreviewTargetGroups(ctx context.Context, jobs []suiteservice.JobPreview) []map[string]any {
	if h.DB == nil || len(jobs) == 0 {
		return nil
	}
	providerIDs := map[uint64]struct{}{}
	modelIDs := map[uint64]struct{}{}
	for _, job := range jobs {
		providerIDs[job.ProviderID] = struct{}{}
		modelIDs[job.ModelID] = struct{}{}
	}
	providers := map[uint64]domain.Provider{}
	var providerRows []domain.Provider
	_ = h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(providerIDs)).Find(&providerRows).Error
	for _, provider := range providerRows {
		providers[provider.ID] = provider
	}
	models := map[uint64]domain.Model{}
	var modelRows []domain.Model
	_ = h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(modelIDs)).Find(&modelRows).Error
	for _, model := range modelRows {
		models[model.ID] = model
	}

	type modelSummary struct {
		id           uint64
		externalID   string
		displayName  string
		brand        string
		family       string
		modality     string
		profile      string
		adapterID    string
		endpoint     string
		mode         domain.InvocationMode
		source       string
		capabilities map[domain.Capability]int
		jobs         int
		cost         float64
	}
	type providerSummary struct {
		id       uint64
		name     string
		protocol domain.ProtocolType
		baseURL  string
		models   map[uint64]*modelSummary
		jobs     int
		cost     float64
	}

	groupMap := map[uint64]*providerSummary{}
	for _, job := range jobs {
		provider := providers[job.ProviderID]
		group := groupMap[job.ProviderID]
		if group == nil {
			group = &providerSummary{
				id:       job.ProviderID,
				name:     providerName(provider, job.ProviderID),
				protocol: provider.Protocol,
				baseURL:  provider.BaseURL,
				models:   map[uint64]*modelSummary{},
			}
			groupMap[job.ProviderID] = group
		}
		model := models[job.ModelID]
		modelGroup := group.models[job.ModelID]
		if modelGroup == nil {
			modelGroup = &modelSummary{
				id:           job.ModelID,
				externalID:   modelExternalID(model, job.ModelID),
				displayName:  model.DisplayName,
				brand:        modelBrand(model),
				family:       model.Family,
				modality:     modelModality(model, nil),
				profile:      profileNameFromJob(job),
				adapterID:    firstNonEmpty(job.AdapterID, adapterIDFor(provider.Protocol, model)),
				endpoint:     job.EndpointFamily,
				mode:         job.InvocationMode,
				source:       job.ProfileSource,
				capabilities: map[domain.Capability]int{},
			}
			group.models[job.ModelID] = modelGroup
		}
		group.jobs++
		modelGroup.jobs++
		modelGroup.capabilities[job.Capability]++
		if job.EstimatedCost != nil {
			group.cost += *job.EstimatedCost
			modelGroup.cost += *job.EstimatedCost
		}
	}

	providerIDsOrdered := make([]uint64, 0, len(groupMap))
	for providerID := range groupMap {
		providerIDsOrdered = append(providerIDsOrdered, providerID)
	}
	sort.Slice(providerIDsOrdered, func(i, j int) bool {
		left := groupMap[providerIDsOrdered[i]]
		right := groupMap[providerIDsOrdered[j]]
		if left.name != right.name {
			return left.name < right.name
		}
		return left.id < right.id
	})

	out := make([]map[string]any, 0, len(providerIDsOrdered))
	for _, providerID := range providerIDsOrdered {
		group := groupMap[providerID]
		modelIDsOrdered := make([]uint64, 0, len(group.models))
		for modelID := range group.models {
			modelIDsOrdered = append(modelIDsOrdered, modelID)
		}
		sort.Slice(modelIDsOrdered, func(i, j int) bool {
			left := group.models[modelIDsOrdered[i]]
			right := group.models[modelIDsOrdered[j]]
			if left.externalID != right.externalID {
				return left.externalID < right.externalID
			}
			return left.id < right.id
		})

		modelItems := make([]map[string]any, 0, len(modelIDsOrdered))
		for _, modelID := range modelIDsOrdered {
			modelGroup := group.models[modelID]
			capabilities := make([]map[string]any, 0, len(modelGroup.capabilities))
			for capability, count := range modelGroup.capabilities {
				capabilities = append(capabilities, map[string]any{
					"capability": capability,
					"jobs":       count,
				})
			}
			sort.Slice(capabilities, func(i, j int) bool {
				return fmt.Sprint(capabilities[i]["capability"]) < fmt.Sprint(capabilities[j]["capability"])
			})
			modelItems = append(modelItems, map[string]any{
				"modelRecordId":     fmt.Sprint(modelGroup.id),
				"modelId":           modelGroup.externalID,
				"displayName":       modelGroup.displayName,
				"brand":             modelGroup.brand,
				"family":            modelGroup.family,
				"modality":          modelGroup.modality,
				"invocationProfile": modelGroup.profile,
				"adapterId":         modelGroup.adapterID,
				"endpointFamily":    modelGroup.endpoint,
				"invocationMode":    modelGroup.mode,
				"profileSource":     modelGroup.source,
				"jobs":              modelGroup.jobs,
				"estimatedCost":     modelGroup.cost,
				"capabilities":      capabilities,
			})
		}
		out = append(out, map[string]any{
			"providerId":       fmt.Sprint(group.id),
			"providerName":     group.name,
			"providerProtocol": group.protocol,
			"providerBaseUrl":  group.baseURL,
			"jobs":             group.jobs,
			"models":           modelItems,
			"estimatedCost":    group.cost,
		})
	}
	return out
}

func discoveryRunDTOs(runs []domain.DiscoveryRun, providerNames map[uint64]string) []discoveryRunDTO {
	out := make([]discoveryRunDTO, 0, len(runs))
	for _, run := range runs {
		duration := int64(0)
		if run.FinishedAt != nil {
			duration = run.FinishedAt.Sub(run.StartedAt).Milliseconds()
		}
		providerKeyID := ""
		if run.ProviderKeyID != nil {
			providerKeyID = fmt.Sprint(*run.ProviderKeyID)
		}
		evidence := ""
		if run.EvidenceArtifactID != nil {
			evidence = fmt.Sprint(*run.EvidenceArtifactID)
		}
		out = append(out, discoveryRunDTO{
			ID:               fmt.Sprint(run.ID),
			ProviderID:       fmt.Sprint(run.ProviderID),
			ProviderKeyID:    providerKeyID,
			ProviderName:     providerNames[run.ProviderID],
			AdapterID:        run.AdapterID,
			Status:           run.Status,
			ErrorClass:       run.ErrorClass,
			ErrorMessage:     run.ErrorMessage,
			Discovered:       run.DiscoveredCount,
			Added:            run.AddedCount,
			Changed:          run.ChangedCount,
			Removed:          run.RemovedCount,
			Stale:            run.StaleCount,
			StartedAt:        run.StartedAt.Format(time.RFC3339),
			FinishedAt:       formatTime(run.FinishedAt),
			DurationMs:       duration,
			EvidenceArtifact: evidence,
		})
	}
	return out
}

func capabilityMatrixDTOs(rows []catalogservice.MatrixRow) []capabilityMatrixDTO {
	out := make([]capabilityMatrixDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, capabilityMatrixDTO{
			ProviderID:      fmt.Sprint(row.ProviderID),
			ProviderName:    row.ProviderName,
			ModelID:         fmt.Sprint(row.ModelID),
			ExternalModelID: row.ExternalModelID,
			DisplayName:     row.DisplayName,
			ModelStatus:     modelStatus(row.ModelStatus),
			Capability:      row.Capability,
			Supported:       row.Supported,
			Source:          row.Source,
			Confidence:      row.Confidence,
			ProbeStatus:     row.ProbeStatus,
			LastProbedAt:    formatTime(row.LastProbedAt),
			KeyAvailability: map[string]int64{
				"available":   row.KeyAvailable,
				"unavailable": row.KeyUnavailable,
				"unknown":     row.KeyUnknown,
			},
			Evidence: stringFromJSON(row.Details, "reason", string(row.ProbeStatus)),
			Details:  map[string]any(row.Details),
		})
	}
	return out
}

func runDTOs(runs []domain.Run, jobs map[uint64][]domain.Job, enrichment resultEnrichment) []runDTO {
	out := make([]runDTO, 0, len(runs))
	for _, run := range runs {
		out = append(out, toRunDTO(run, jobs[run.ID], enrichment))
	}
	return out
}

func toRunDTO(run domain.Run, jobs []domain.Job, enrichment resultEnrichment) runDTO {
	progress := 0
	if run.TotalJobs > 0 {
		done := run.PassedJobs + run.FailedJobs + run.SkippedJobs + run.CanceledJobs + run.TimedOutJobs
		progress = done * 100 / run.TotalJobs
	}
	started := formatTime(run.StartedAt)
	if started == "" {
		started = run.CreatedAt.Format(time.RFC3339)
	}
	return runDTO{
		ID:               fmt.Sprint(run.ID),
		SuiteName:        fmt.Sprintf("Suite %d", run.SuiteID),
		Status:           run.Status,
		Progress:         progress,
		TotalJobs:        run.TotalJobs,
		Passed:           run.PassedJobs,
		Failed:           run.FailedJobs,
		Errored:          0,
		Queued:           run.QueuedJobs,
		StartedAt:        started,
		FinishedAt:       formatTime(run.FinishedAt),
		EstimatedCostUSD: floatPtrValue(run.EstimatedCost),
		InitiatedBy:      run.InitiatedBy,
		Jobs:             jobDTOs(jobs, enrichment),
	}
}

func toRunProgressDTO(progress runservice.Progress) runProgressDTO {
	return runProgressDTO{
		RunID:         fmt.Sprint(progress.Run.ID),
		Status:        progress.Run.Status,
		TotalJobs:     progress.TotalJobs,
		QueuedJobs:    progress.QueuedJobs,
		RunningJobs:   progress.RunningJobs,
		PollingJobs:   progress.PollingJobs,
		PassedJobs:    progress.PassedJobs,
		FailedJobs:    progress.FailedJobs,
		SkippedJobs:   progress.SkippedJobs,
		CanceledJobs:  progress.CanceledJobs,
		TimedOutJobs:  progress.TimedOutJobs,
		CompletedJobs: progress.CompletedJobs,
		ProgressPct:   progress.ProgressPct,
		StartedAt:     formatTime(progress.Run.StartedAt),
		FinishedAt:    formatTime(progress.Run.FinishedAt),
	}
}

type resultEnrichment struct {
	providers     map[uint64]domain.Provider
	models        map[uint64]domain.Model
	testCases     map[uint64]domain.TestCase
	resultsByJob  map[uint64]domain.Result
	attemptsByJob map[uint64][]domain.Attempt
}

func (h APIHandlers) loadResultEnrichment(ctx context.Context, jobs []domain.Job, results []domain.Result) resultEnrichment {
	enrichment := resultEnrichment{
		providers:     map[uint64]domain.Provider{},
		models:        map[uint64]domain.Model{},
		testCases:     map[uint64]domain.TestCase{},
		resultsByJob:  map[uint64]domain.Result{},
		attemptsByJob: map[uint64][]domain.Attempt{},
	}
	if h.DB == nil {
		return enrichment
	}
	providerIDs := map[uint64]struct{}{}
	modelIDs := map[uint64]struct{}{}
	testCaseIDs := map[uint64]struct{}{}
	jobIDs := map[uint64]struct{}{}
	for _, job := range jobs {
		providerIDs[job.ProviderID] = struct{}{}
		modelIDs[job.ModelID] = struct{}{}
		testCaseIDs[job.TestCaseID] = struct{}{}
		jobIDs[job.ID] = struct{}{}
	}
	for _, result := range results {
		providerIDs[result.ProviderID] = struct{}{}
		modelIDs[result.ModelID] = struct{}{}
		testCaseIDs[result.TestCaseID] = struct{}{}
		jobIDs[result.JobID] = struct{}{}
		enrichment.resultsByJob[result.JobID] = result
	}
	if len(jobs) > 0 && len(jobIDs) > 0 {
		var jobResults []domain.Result
		if err := h.DB.WithContext(ctx).Where("job_id IN ?", uintSetValues(jobIDs)).Find(&jobResults).Error; err == nil {
			for _, result := range jobResults {
				enrichment.resultsByJob[result.JobID] = result
				providerIDs[result.ProviderID] = struct{}{}
				modelIDs[result.ModelID] = struct{}{}
				testCaseIDs[result.TestCaseID] = struct{}{}
			}
		}
	}
	if len(providerIDs) > 0 {
		var providers []domain.Provider
		if err := h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(providerIDs)).Find(&providers).Error; err == nil {
			for _, provider := range providers {
				enrichment.providers[provider.ID] = provider
			}
		}
	}
	if len(modelIDs) > 0 {
		var models []domain.Model
		if err := h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(modelIDs)).Find(&models).Error; err == nil {
			for _, model := range models {
				enrichment.models[model.ID] = model
			}
		}
	}
	if len(testCaseIDs) > 0 {
		var testCases []domain.TestCase
		if err := h.DB.WithContext(ctx).Where("id IN ?", uintSetValues(testCaseIDs)).Find(&testCases).Error; err == nil {
			for _, testCase := range testCases {
				enrichment.testCases[testCase.ID] = testCase
			}
		}
	}
	if len(jobIDs) > 0 {
		var attempts []domain.Attempt
		if err := h.DB.WithContext(ctx).Where("job_id IN ?", uintSetValues(jobIDs)).Order("attempt_no asc").Find(&attempts).Error; err == nil {
			for _, attempt := range attempts {
				enrichment.attemptsByJob[attempt.JobID] = append(enrichment.attemptsByJob[attempt.JobID], attempt)
			}
		}
	}
	return enrichment
}

func uintSetValues(values map[uint64]struct{}) []uint64 {
	out := make([]uint64, 0, len(values))
	for value := range values {
		if value > 0 {
			out = append(out, value)
		}
	}
	return out
}

func providerIDSetFromModels(models []domain.Model) map[uint64]struct{} {
	out := map[uint64]struct{}{}
	for _, model := range models {
		if model.ProviderID > 0 {
			out[model.ProviderID] = struct{}{}
		}
	}
	return out
}

func modelIDSetFromModels(models []domain.Model) map[uint64]struct{} {
	out := map[uint64]struct{}{}
	for _, model := range models {
		if model.ID > 0 {
			out[model.ID] = struct{}{}
		}
	}
	return out
}

func (h APIHandlers) loadModelCallProfile(ctx context.Context, providerID uint64, modelID uint64, capability domain.Capability) *domain.ModelCallProfile {
	if h.DB == nil || providerID == 0 || capability == "" {
		return nil
	}
	providerIDs := map[uint64]struct{}{providerID: {}}
	modelIDs := map[uint64]struct{}{}
	if modelID > 0 {
		modelIDs[modelID] = struct{}{}
	}
	profiles, err := h.loadModelCallProfiles(ctx, providerIDs, modelIDs)
	if err != nil {
		return nil
	}
	return selectModelCallProfile(profiles, providerID, modelID, capability)
}

func (h APIHandlers) loadModelCallProfiles(ctx context.Context, providerIDs map[uint64]struct{}, modelIDs map[uint64]struct{}) ([]domain.ModelCallProfile, error) {
	if h.DB == nil || len(providerIDs) == 0 {
		return nil, nil
	}
	query := h.DB.WithContext(ctx).
		Where("provider_id IN ? AND deleted_at IS NULL", uintSetValues(providerIDs)).
		Where("model_id IS NULL OR model_id IN ?", uintSetValues(modelIDs)).
		Order("CASE WHEN model_id IS NULL THEN 1 ELSE 0 END ASC").
		Order("updated_at DESC")
	var profiles []domain.ModelCallProfile
	if err := query.Find(&profiles).Error; err != nil {
		return nil, err
	}
	return profiles, nil
}

func selectModelCallProfile(profiles []domain.ModelCallProfile, providerID uint64, modelID uint64, capability domain.Capability) *domain.ModelCallProfile {
	for idx := range profiles {
		profile := &profiles[idx]
		if profile.ProviderID != providerID || profile.Capability != capability {
			continue
		}
		if profile.ModelID != nil && *profile.ModelID == modelID {
			return profile
		}
	}
	for idx := range profiles {
		profile := &profiles[idx]
		if profile.ProviderID == providerID && profile.Capability == capability && profile.ModelID == nil {
			return profile
		}
	}
	return nil
}

func jobDTOs(jobs []domain.Job, enrichment resultEnrichment) []jobDTO {
	out := make([]jobDTO, 0, len(jobs))
	for _, job := range jobs {
		provider := enrichment.providers[job.ProviderID]
		model := enrichment.models[job.ModelID]
		testCase := enrichment.testCases[job.TestCaseID]
		result := enrichment.resultsByJob[job.ID]
		out = append(out, jobDTO{
			ID:                fmt.Sprint(job.ID),
			CaseName:          testCaseName(testCase, job.TestCaseID),
			TargetCandidateID: optionalUintString(job.TargetCandidateID),
			ProviderID:        fmt.Sprint(job.ProviderID),
			ProviderKeyID:     fmt.Sprint(job.ProviderKeyID),
			ProviderName:      providerName(provider, job.ProviderID),
			ProviderBaseURL:   provider.BaseURL,
			ModelRecordID:     fmt.Sprint(job.ModelID),
			ModelID:           modelExternalID(model, job.ModelID),
			Capability:        job.Capability,
			AdapterID:         job.AdapterID,
			EndpointFamily:    job.EndpointFamily,
			InvocationMode:    job.InvocationMode,
			InvocationProfile: profileNameFromSnapshotMap(job.ProfileSnapshot),
			ProfileSource:     job.ProfileSource,
			Status:            job.Status,
			Attempts:          job.AttemptCount,
			Queue:             job.Queue,
			LatencyMs:         result.LatencyMillis,
			ErrorClass:        result.ErrorClass,
			ErrorMessage:      result.ErrorMessage,
		})
	}
	return out
}

func resultDTOs(results []domain.Result, usageByResult map[uint64]domain.UsageRecord, costByResult map[uint64]domain.CostEstimate, enrichment resultEnrichment) []resultDTO {
	out := make([]resultDTO, 0, len(results))
	for _, result := range results {
		latency := int64(0)
		if result.LatencyMillis != nil {
			latency = *result.LatencyMillis
		}
		assertionsPassed, assertionsTotal := assertionCounts(result.AssertionSummary)
		provider := enrichment.providers[result.ProviderID]
		model := enrichment.models[result.ModelID]
		testCase := enrichment.testCases[result.TestCaseID]
		attempts := attemptDTOs(enrichment.attemptsByJob[result.JobID])
		request := latestRequestMetadata(attempts)
		response := latestResponseMetadata(attempts)
		profileName := profileNameFromSnapshotMap(result.ProfileSnapshot)
		out = append(out, resultDTO{
			ID:                 fmt.Sprint(result.ID),
			RunID:              fmt.Sprint(result.RunID),
			SuiteName:          "",
			CaseName:           testCaseName(testCase, result.TestCaseID),
			ProviderID:         fmt.Sprint(result.ProviderID),
			ProviderKeyID:      fmt.Sprint(result.ProviderKeyID),
			ProviderName:       providerName(provider, result.ProviderID),
			ProviderBaseURL:    provider.BaseURL,
			ProviderProtocol:   provider.Protocol,
			ModelRecordID:      fmt.Sprint(result.ModelID),
			ModelID:            modelExternalID(model, result.ModelID),
			ModelDisplayName:   model.DisplayName,
			ModelBrand:         modelBrand(model),
			ModelFamily:        model.Family,
			ModelModality:      modelModality(model, nil),
			TestCaseID:         fmt.Sprint(result.TestCaseID),
			Capability:         result.Capability,
			TargetCandidateID:  optionalUintString(result.TargetCandidateID),
			AdapterID:          result.AdapterID,
			EndpointFamily:     result.EndpointFamily,
			InvocationMode:     result.InvocationMode,
			InvocationProfile:  profileName,
			ProfileSource:      result.ProfileSource,
			ProfileSnapshot:    mapStringAny(result.ProfileSnapshot),
			Status:             result.Status,
			LatencyMs:          latency,
			TTFBMs:             result.TTFBMillis,
			Usage:              usageDTO(usageByResult[result.ID]),
			CostUSD:            costAmountUSD(costByResult[result.ID]),
			AssertionsPassed:   assertionsPassed,
			AssertionsTotal:    assertionsTotal,
			ErrorClass:         result.ErrorClass,
			ErrorMessage:       result.ErrorMessage,
			ProviderStatusCode: result.ProviderStatusCode,
			StreamEvents:       intFromJSON(result.StreamMetrics, "event_count"),
			Artifacts:          artifactsDTO(result.ArtifactRefs),
			Attempts:           attempts,
			NormalizedRequest:  request,
			NormalizedResponse: map[string]any(result.OutputSummary),
			RawRequest:         request,
			RawResponse:        response,
			OutputSummary:      map[string]any(result.OutputSummary),
			AssertionSummary:   map[string]any(result.AssertionSummary),
			StreamMetrics:      map[string]any(result.StreamMetrics),
			CreatedAt:          result.CreatedAt.Format(time.RFC3339),
			FinishedAt:         formatTime(result.FinishedAt),
		})
	}
	return out
}

func attemptDTOs(attempts []domain.Attempt) []attemptDTO {
	out := make([]attemptDTO, 0, len(attempts))
	for _, attempt := range attempts {
		out = append(out, attemptDTO{
			ID:                fmt.Sprint(attempt.ID),
			AttemptNo:         attempt.AttemptNo,
			AdapterID:         attempt.AdapterID,
			EndpointFamily:    attempt.EndpointFamily,
			InvocationMode:    attempt.InvocationMode,
			InvocationProfile: profileNameFromSnapshotMap(attempt.ProfileSnapshot),
			ProfileSource:     attempt.ProfileSource,
			Status:            attempt.Status,
			StartedAt:         attempt.StartedAt.Format(time.RFC3339),
			FinishedAt:        formatTime(attempt.FinishedAt),
			DurationMs:        attemptDurationMillis(attempt),
			RetryReason:       attempt.RetryReason,
			TraceID:           attempt.TraceID,
			ErrorClass:        attempt.ErrorClass,
			ErrorMessage:      attempt.ErrorMessage,
			LatencyMs:         attempt.LatencyMillis,
			TTFBMs:            attempt.TTFBMillis,
			StreamEventCount:  attempt.StreamEventCount,
			RequestMetadata:   map[string]any(attempt.RequestMetadata),
			ResponseMetadata:  map[string]any(attempt.ResponseMetadata),
		})
	}
	return out
}

func attemptDurationMillis(attempt domain.Attempt) int64 {
	if attempt.FinishedAt == nil {
		return 0
	}
	return attempt.FinishedAt.Sub(attempt.StartedAt).Milliseconds()
}

func profileNameFromSnapshotMap(value datatypes.JSONMap) string {
	if snapshot, ok := routing.FromJSONMap(value); ok {
		return routing.ProfileName(snapshot)
	}
	return ""
}

func optionalUintString(value *uint64) string {
	if value == nil || *value == 0 {
		return ""
	}
	return fmt.Sprint(*value)
}

func latestRequestMetadata(attempts []attemptDTO) map[string]any {
	if len(attempts) == 0 {
		return map[string]any{}
	}
	for idx := len(attempts) - 1; idx >= 0; idx-- {
		if hasUpstreamResponseMetadata(attempts[idx].ResponseMetadata) {
			return attempts[idx].RequestMetadata
		}
	}
	return attempts[len(attempts)-1].RequestMetadata
}

func latestResponseMetadata(attempts []attemptDTO) map[string]any {
	if len(attempts) == 0 {
		return map[string]any{}
	}
	for idx := len(attempts) - 1; idx >= 0; idx-- {
		if hasUpstreamResponseMetadata(attempts[idx].ResponseMetadata) {
			return attempts[idx].ResponseMetadata
		}
	}
	return attempts[len(attempts)-1].ResponseMetadata
}

func hasUpstreamResponseMetadata(metadata map[string]any) bool {
	if len(metadata) == 0 {
		return false
	}
	if _, ok := metadata["status_code"]; ok {
		return true
	}
	if _, ok := metadata["body"]; ok {
		return true
	}
	if _, ok := metadata["headers"]; ok {
		return true
	}
	return false
}

func providerName(provider domain.Provider, fallbackID uint64) string {
	if provider.ID != 0 {
		return displayProviderName(provider)
	}
	return fmt.Sprintf("Provider %d", fallbackID)
}

func modelExternalID(model domain.Model, fallbackID uint64) string {
	if model.ExternalID != "" {
		return model.ExternalID
	}
	return fmt.Sprint(fallbackID)
}

func testCaseName(testCase domain.TestCase, fallbackID uint64) string {
	if testCase.Name != "" {
		return testCase.Name
	}
	return fmt.Sprintf("Case %d", fallbackID)
}

func costAmountUSD(cost domain.CostEstimate) *float64 {
	if cost.ID == 0 || cost.Unavailable || cost.Amount == nil || cost.Currency != "USD" {
		return nil
	}
	return cost.Amount
}

func assertionCounts(summary datatypes.JSONMap) (int, int) {
	return intFromJSON(summary, "passed"), intFromJSON(summary, "total")
}

func usageDTO(usage domain.UsageRecord) map[string]any {
	if usage.ID == 0 {
		return map[string]any{}
	}
	return map[string]any{
		"promptTokens":     int64PtrValue(usage.PromptTokens),
		"completionTokens": int64PtrValue(usage.CompletionTokens),
		"totalTokens":      int64PtrValue(usage.TotalTokens),
		"mediaUnits":       map[string]any(usage.MediaUnits),
		"durationMillis":   int64PtrValue(usage.DurationMillis),
		"unavailable":      usage.Unavailable,
		"providerDetails":  map[string]any(usage.ProviderDetails),
	}
}

func artifactsDTO(refs datatypes.JSONMap) []any {
	if len(refs) == 0 {
		return []any{}
	}
	if values, ok := refs["artifacts"].([]any); ok {
		return publicArtifactRefs(values)
	}
	if values, ok := refs["items"].([]any); ok {
		return publicArtifactRefs(values)
	}
	return []any{}
}

func publicArtifactRefs(values []any) []any {
	out := make([]any, 0, len(values))
	for _, value := range values {
		item, ok := publicArtifactRef(value)
		if ok {
			out = append(out, item)
		}
	}
	return out
}

func publicArtifactRef(value any) (map[string]any, bool) {
	raw, ok := value.(map[string]any)
	if !ok {
		if typed, ok := value.(datatypes.JSONMap); ok {
			raw = map[string]any(typed)
		} else {
			return nil, false
		}
	}
	out := map[string]any{}
	copyArtifactField(out, raw, "id")
	copyArtifactField(out, raw, "kind")
	copyArtifactField(out, raw, "mime_type")
	copyArtifactField(out, raw, "mimeType")
	copyArtifactField(out, raw, "size_bytes")
	copyArtifactField(out, raw, "sizeBytes")
	copyArtifactField(out, raw, "checksum")
	copyArtifactField(out, raw, "source_url")
	copyArtifactField(out, raw, "sourceUrl")
	copyArtifactField(out, raw, "metadata")
	if id, ok := artifactPublicID(out); ok && !artifactRefDownloadDegraded(out) {
		out["downloadUrl"] = "/api/v1/artifacts/" + id
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func copyArtifactField(out map[string]any, raw map[string]any, key string) {
	value, ok := raw[key]
	if !ok || value == nil {
		return
	}
	switch key {
	case "mimeType":
		out["mimeType"] = value
	case "mime_type":
		out["mimeType"] = value
	case "sizeBytes":
		out["sizeBytes"] = value
	case "size_bytes":
		out["sizeBytes"] = value
	case "source_url":
		out["sourceUrl"] = value
	default:
		out[key] = value
	}
}

func artifactPublicID(raw map[string]any) (string, bool) {
	value, ok := raw["id"]
	if !ok || value == nil {
		return "", false
	}
	id := strings.TrimSpace(fmt.Sprint(value))
	if id == "" {
		return "", false
	}
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return "", false
	}
	return id, true
}

func artifactRefDownloadDegraded(raw map[string]any) bool {
	metadata, ok := raw["metadata"].(map[string]any)
	if !ok {
		if typed, ok := raw["metadata"].(datatypes.JSONMap); ok {
			metadata = map[string]any(typed)
		}
	}
	if metadata == nil {
		return false
	}
	value, ok := metadata["download_degraded"]
	if !ok {
		value, ok = metadata["downloadDegraded"]
	}
	if !ok {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(strings.TrimSpace(typed), "true")
	default:
		return false
	}
}

func artifactContentDisposition(artifact domain.Artifact) string {
	disposition := "attachment"
	if isPreviewableArtifact(artifact.MimeType) {
		disposition = "inline"
	}
	return disposition + `; filename="` + artifactDownloadFilename(artifact) + `"`
}

func isPreviewableArtifact(mimeType string) bool {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	return strings.HasPrefix(mimeType, "image/") || strings.HasPrefix(mimeType, "audio/") || strings.HasPrefix(mimeType, "video/") || mimeType == "application/pdf" || strings.HasPrefix(mimeType, "text/")
}

func artifactDownloadFilename(artifact domain.Artifact) string {
	extension := extensionForMimeType(artifact.MimeType)
	return fmt.Sprintf("artifact-%d%s", artifact.ID, extension)
}

func extensionForMimeType(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/svg+xml":
		return ".svg"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/wav", "audio/wave", "audio/x-wav":
		return ".wav"
	case "text/csv":
		return ".csv"
	case "application/json":
		return ".json"
	case "text/html":
		return ".html"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		return ".xlsx"
	default:
		return ""
	}
}

func exportDTOs(exports []domain.Export, artifacts map[uint64]domain.Artifact) []exportDTO {
	out := make([]exportDTO, 0, len(exports))
	for _, export := range exports {
		var artifact *domain.Artifact
		if export.ArtifactID != nil {
			if value, ok := artifacts[*export.ArtifactID]; ok {
				copy := value
				artifact = &copy
			}
		}
		out = append(out, toExportDTO(export, artifact))
	}
	return out
}

func toExportDTO(export domain.Export, artifact *domain.Artifact) exportDTO {
	name := stringFromJSON(export.Filters, "name", fmt.Sprintf("Export %d", export.ID))
	scope := stringFromJSON(export.Filters, "scope", "runs")
	dto := exportDTO{
		ID:          fmt.Sprint(export.ID),
		Name:        name,
		Format:      export.Type,
		Status:      export.Status,
		CreatedAt:   export.CreatedAt.Format(time.RFC3339),
		RequestedBy: export.RequestedBy,
		Scope:       scope,
	}
	if artifact != nil {
		dto.Artifact = map[string]any{
			"id":             fmt.Sprint(artifact.ID),
			"kind":           "report",
			"name":           name + "." + string(export.Type),
			"mimeType":       artifact.MimeType,
			"sizeBytes":      artifact.SizeBytes,
			"redactionState": artifact.RedactionState,
			"downloadUrl":    "/api/v1/artifacts/" + fmt.Sprint(artifact.ID),
		}
	}
	return dto
}

func providerHealthDTOs(providers []domain.Provider) []providerHealthDTO {
	out := make([]providerHealthDTO, 0, len(providers))
	for _, provider := range providers {
		out = append(out, providerHealthDTO{Name: displayProviderName(provider), Status: provider.HealthStatus, LatencyMs: 0})
	}
	return out
}

func emptyComparisonDTO() map[string]any {
	return map[string]any{
		"baseRunId":       "",
		"compareRunId":    "",
		"newlyFailing":    0,
		"newlyPassing":    0,
		"latencyDriftPct": 0,
		"costDriftPct":    0,
		"capabilityDrift": []string{},
	}
}

func toComparisonDTO(comparison reportservice.RunComparison) map[string]any {
	return map[string]any{
		"baseRunId":       fmt.Sprint(comparison.BaseRunID),
		"compareRunId":    fmt.Sprint(comparison.CandidateRunID),
		"newlyFailing":    len(comparison.NewlyFailing),
		"newlyPassing":    len(comparison.NewlyPassing),
		"latencyDriftPct": maxAbsolutePercentChange(comparison.LatencyDrifts),
		"costDriftPct":    maxAbsolutePercentChange(comparison.CostDrifts),
		"capabilityDrift": capabilityDriftDTOs(comparison.CapabilityDrifts),
	}
}

func maxAbsolutePercentChange(drifts []reportservice.MetricDrift) float64 {
	maximum := 0.0
	for _, drift := range drifts {
		if drift.PercentChange == nil {
			continue
		}
		value := *drift.PercentChange
		if value < 0 {
			value = -value
		}
		if value > maximum {
			maximum = value
		}
	}
	return maximum
}

func capabilityDriftDTOs(groups []reportservice.CapabilityDriftGroup) []string {
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		out = append(out, fmt.Sprintf("provider=%d key=%d model=%d capability=%s %.1f%%→%.1f%%",
			group.ProviderID,
			group.ProviderKeyID,
			group.ModelID,
			group.Capability,
			group.BasePassRate*100,
			group.CandidatePassRate*100,
		))
	}
	return out
}

func runIDs(runs []domain.Run) []uint64 {
	ids := make([]uint64, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	if len(ids) == 0 {
		return []uint64{0}
	}
	return ids
}

func displayProviderName(provider domain.Provider) string {
	if provider.DisplayName != "" {
		return provider.DisplayName
	}
	return provider.Name
}

func displayJSONPolicy(value datatypes.JSONMap) string {
	if display, ok := value["display"].(string); ok && display != "" {
		return display
	}
	if len(value) == 0 {
		return "not configured"
	}
	return "configured"
}

func displayPolicyMap(display string, config map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range config {
		out[key] = value
	}
	if strings.TrimSpace(display) != "" {
		out["display"] = strings.TrimSpace(display)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func stringFromJSON(value datatypes.JSONMap, key string, fallback string) string {
	if raw, ok := value[key].(string); ok && raw != "" {
		return raw
	}
	return fallback
}

func intFromJSON(value datatypes.JSONMap, key string) int {
	switch raw := value[key].(type) {
	case int:
		return raw
	case int64:
		return int(raw)
	case float64:
		return int(raw)
	default:
		return 0
	}
}

func floatFromJSON(value datatypes.JSONMap, key string) float64 {
	switch raw := value[key].(type) {
	case int:
		return float64(raw)
	case int64:
		return float64(raw)
	case float64:
		return raw
	case json.Number:
		parsed, _ := strconv.ParseFloat(string(raw), 64)
		return parsed
	default:
		return 0
	}
}

func tagList(tags datatypes.JSONMap) []string {
	out := make([]string, 0, len(tags))
	for key, value := range tags {
		switch typed := value.(type) {
		case bool:
			if typed {
				out = append(out, key)
			}
		case string:
			if typed != "" {
				out = append(out, typed)
			}
		default:
			out = append(out, key)
		}
	}
	return out
}

func countFixtureRefs(refs datatypes.JSONMap) int {
	seen := map[string]struct{}{}
	var walk func(any)
	walk = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				if key == "id" || key == "fixture_id" || key == "fixtureId" {
					seen[fmt.Sprint(child)] = struct{}{}
					continue
				}
				walk(child)
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		case []uint64:
			for _, id := range typed {
				seen[fmt.Sprint(id)] = struct{}{}
			}
		case []int:
			for _, id := range typed {
				seen[fmt.Sprint(id)] = struct{}{}
			}
		case string, float64, int, int64, uint64:
			if fmt.Sprint(typed) != "" {
				seen[fmt.Sprint(typed)] = struct{}{}
			}
		}
	}
	for _, value := range refs {
		walk(value)
	}
	return len(seen)
}

func (h APIHandlers) providerNames(ctx context.Context, selectors map[string]any) []string {
	ids := selectorIDs(selectors, "provider_ids", "providerIds", "providers")
	if len(ids) == 0 {
		return nil
	}
	var providers []domain.Provider
	query := h.DB.WithContext(ctx).Where("deleted_at IS NULL")
	query = query.Where("id IN ?", ids)
	_ = query.Order("display_name asc").Find(&providers).Error
	out := make([]string, 0, len(providers))
	for _, provider := range providers {
		out = append(out, displayProviderName(provider))
	}
	return out
}

func (h APIHandlers) modelNames(ctx context.Context, selectors map[string]any) []string {
	ids := selectorIDs(selectors, "model_ids", "modelIds", "models")
	if len(ids) == 0 {
		return nil
	}
	var models []domain.Model
	query := h.DB.WithContext(ctx).Where("deleted_at IS NULL")
	query = query.Where("id IN ?", ids)
	_ = query.Order("external_id asc").Find(&models).Error
	out := make([]string, 0, len(models))
	for _, model := range models {
		out = append(out, model.ExternalID)
	}
	return out
}

func selectorIDs(selectors map[string]any, keys ...string) []uint64 {
	seen := map[uint64]struct{}{}
	for _, key := range keys {
		switch values := selectors[key].(type) {
		case []any:
			for _, value := range values {
				if id, ok := parseAnyUint(value); ok {
					seen[id] = struct{}{}
				}
			}
		case []string:
			for _, value := range values {
				if id, ok := parseAnyUint(value); ok {
					seen[id] = struct{}{}
				}
			}
		case string:
			if id, ok := parseAnyUint(values); ok {
				seen[id] = struct{}{}
			}
		case []uint64:
			for _, id := range values {
				if id > 0 {
					seen[id] = struct{}{}
				}
			}
		default:
			if id, ok := parseAnyUint(values); ok {
				seen[id] = struct{}{}
			}
		}
	}
	out := make([]uint64, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	return out
}

func parseAnyUint(value any) (uint64, bool) {
	switch typed := value.(type) {
	case uint64:
		return typed, typed > 0
	case int:
		return uint64(typed), typed > 0
	case float64:
		if typed > 0 && typed == float64(uint64(typed)) {
			return uint64(typed), true
		}
	case string:
		parsed, err := strconv.ParseUint(strings.TrimSpace(typed), 10, 64)
		return parsed, err == nil && parsed > 0
	}
	return 0, false
}

func displaySchedule(schedule datatypes.JSONMap) string {
	if cron := stringFromJSON(schedule, "cron", ""); cron != "" {
		return cron
	}
	if expression := stringFromJSON(schedule, "cronExpression", ""); expression != "" {
		return expression
	}
	if enabled, ok := schedule["enabled"].(bool); ok && !enabled {
		return "Paused"
	}
	return "Manual"
}

func mapStringAny(value datatypes.JSONMap) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(value))
	for key, item := range value {
		out[key] = item
	}
	return out
}

func firstMap(primary map[string]any, fallback map[string]any) map[string]any {
	if primary != nil {
		return primary
	}
	return fallback
}

func firstNonEmptyMap(primary map[string]any, fallback map[string]any) map[string]any {
	if len(primary) > 0 {
		return primary
	}
	return fallback
}

func firstNonEmptyInvocationMode(values ...domain.InvocationMode) domain.InvocationMode {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func mapStringAnyFromSnapshot(snapshot routing.Snapshot) map[string]any {
	if snapshot.Version == "" && snapshot.AdapterID == "" && snapshot.EndpointFamily == "" {
		return nil
	}
	return mapStringAny(routing.ToJSONMap(snapshot))
}

func profileNameFromJob(job suiteservice.JobPreview) string {
	if snapshot, ok := routing.FromJSONMap(datatypes.JSONMap(job.ProfileSnapshot)); ok {
		return routing.ProfileName(snapshot)
	}
	if job.EndpointFamily == "" {
		return ""
	}
	return routing.ProfileName(routing.Snapshot{
		ProviderProtocol: "",
		EndpointFamily:   job.EndpointFamily,
		InvocationMode:   job.InvocationMode,
		AdapterID:        job.AdapterID,
		Source:           job.ProfileSource,
	})
}

func cloneMap(input map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range input {
		out[key] = value
	}
	return out
}

func queueForCapability(capability domain.Capability) string {
	switch capability {
	case domain.CapabilityImage, domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask:
		return "media"
	default:
		return "default"
	}
}

func minInt(a int, b int) int {
	if a < b {
		return a
	}
	return b
}

func modelStatus(status domain.Status) string {
	switch status {
	case domain.StatusActive:
		return "available"
	case domain.StatusDeleted:
		return "removed"
	case domain.StatusPending:
		return "manual"
	default:
		return "stale"
	}
}

func formatTime(value *time.Time) string {
	if value == nil || value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func floatPtrValue(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func int64PtrValue(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func redactedKey(prefix, suffix string) string {
	switch {
	case prefix == "" && suffix == "":
		return "[REDACTED]"
	case prefix == "":
		return "[REDACTED]..." + suffix
	case suffix == "":
		return prefix + "...[REDACTED]"
	default:
		return prefix + "...[REDACTED]..." + suffix
	}
}

func slug(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, value)
	value = strings.Trim(value, "-")
	for strings.Contains(value, "--") {
		value = strings.ReplaceAll(value, "--", "-")
	}
	return value
}

func fallbackSlug(value string) string {
	slugged := slug(value)
	if slugged == "" {
		return fmt.Sprintf("provider-%d", time.Now().Unix())
	}
	return slugged
}

func optionalString(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func stringPtr(value string) *string {
	value = strings.TrimSpace(value)
	return &value
}

func providerErrorStatus(err error) int {
	switch {
	case errors.Is(err, providerservice.ErrInvalidProtocol), errors.Is(err, providerservice.ErrInvalidBaseURL), errors.Is(err, providerservice.ErrInvalidProxyURL):
		return http.StatusBadRequest
	case strings.Contains(err.Error(), "invalid status"):
		return http.StatusBadRequest
	case errors.Is(err, gorm.ErrRecordNotFound):
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}
