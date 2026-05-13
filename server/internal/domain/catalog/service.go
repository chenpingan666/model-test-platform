package catalog

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"model-test-platform/server/internal/adapters"
	"model-test-platform/server/internal/domain"
)

type SecretResolver interface {
	ResolveProviderKey(ctx context.Context, providerKeyID uint64) (string, error)
}

type Service struct {
	db       *gorm.DB
	adapters *adapters.Registry
	secrets  SecretResolver
	now      func() time.Time
}

var (
	ErrMissingModelExternalID = errors.New("model external ID is required")
	ErrInvalidModelStatus     = errors.New("invalid model status")
	ErrInvalidContextWindow   = errors.New("context window must be positive")
	ErrMissingCapability      = errors.New("model capability is required")
)

func NewService(db *gorm.DB, registry *adapters.Registry, secrets SecretResolver) *Service {
	return &Service{
		db:       db,
		adapters: registry,
		secrets:  secrets,
		now:      func() time.Time { return time.Now().UTC() },
	}
}

type DiscoverInput struct {
	ProviderID    uint64
	ProviderKeyID *uint64
}

type CreateManualModelInput struct {
	ProviderID      uint64
	ExternalID      string
	DisplayName     string
	Owner           string
	Family          string
	Status          domain.Status
	AdapterOverride string
	ContextWindow   *int
	Modalities      []string
	Metadata        map[string]any
	Capabilities    []domain.Capability
	Pricing         *ManualPricingInput
}

type UpdateManualModelInput struct {
	ID              uint64
	ExternalID      *string
	DisplayName     *string
	Owner           *string
	Family          *string
	Status          *domain.Status
	AdapterOverride *string
	ContextWindow   *int
	Modalities      []string
	Metadata        map[string]any
	Capabilities    []domain.Capability
	Pricing         *ManualPricingInput
}

type ManualPricingInput struct {
	Currency             string
	InputTokenUnitPrice  *float64
	OutputTokenUnitPrice *float64
	ImageUnitPrice       *float64
	AudioSecondUnitPrice *float64
	VideoSecondUnitPrice *float64
	Details              map[string]any
	EffectiveFrom        *time.Time
	EffectiveTo          *time.Time
}

type MatrixQuery struct {
	ProviderID    *uint64
	ProviderKeyID *uint64
	ModelID       *uint64
	Capability    *domain.Capability
	Source        *domain.CapabilitySource
	Confidence    *string
	ProbeStatus   *domain.ProbeStatus
}

type MatrixRow struct {
	ProviderID       uint64
	ProviderName     string
	ModelID          uint64
	ExternalModelID  string
	DisplayName      string
	ModelStatus      domain.Status
	Capability       domain.Capability
	Supported        bool
	Source           domain.CapabilitySource
	Confidence       string
	ProbeStatus      domain.ProbeStatus
	LastProbedAt     *time.Time
	KeyAvailable     int64
	KeyUnavailable   int64
	KeyUnknown       int64
	EvidenceArtifact *uint64
	Details          datatypes.JSONMap
}

func (s *Service) CreateManualModel(ctx context.Context, input CreateManualModelInput) (*domain.Model, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is required")
	}
	externalID := strings.TrimSpace(input.ExternalID)
	if externalID == "" {
		return nil, ErrMissingModelExternalID
	}
	status := input.Status
	if status == "" {
		status = domain.StatusActive
	}
	if err := validateModelStatus(status); err != nil {
		return nil, err
	}
	if input.ContextWindow != nil && *input.ContextWindow <= 0 {
		return nil, ErrInvalidContextWindow
	}

	var provider domain.Provider
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&provider, input.ProviderID).Error; err != nil {
		return nil, err
	}

	now := s.now()
	metadata := manualModelMetadata(input.Metadata, input.ContextWindow, manualModalities(input.Modalities, input.Capabilities, provider.Protocol, externalID))
	model := &domain.Model{
		ProviderID:      provider.ID,
		ExternalID:      externalID,
		DisplayName:     firstNonEmpty(input.DisplayName, externalID),
		Owner:           strings.TrimSpace(input.Owner),
		Family:          firstNonEmpty(input.Family, modelFamily(externalID)),
		DiscoverySource: "manual",
		Status:          status,
		AdapterOverride: strings.TrimSpace(input.AdapterOverride),
		Metadata:        metadata,
		DiscoveredAt:    &now,
		LastSeenAt:      &now,
	}

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(model).Error; err != nil {
			return err
		}
		if err := seedManualCapabilities(tx, provider, *model, input.Capabilities, now); err != nil {
			return err
		}
		if input.Pricing != nil {
			return upsertManualPricing(tx, provider.ID, model.ID, input.Pricing, now)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return model, nil
}

func (s *Service) UpdateManualModel(ctx context.Context, input UpdateManualModelInput) (*domain.Model, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is required")
	}
	if input.ID == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	if input.ContextWindow != nil && *input.ContextWindow <= 0 {
		return nil, ErrInvalidContextWindow
	}

	now := s.now()
	var model domain.Model
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("deleted_at IS NULL").First(&model, input.ID).Error; err != nil {
			return err
		}
		var provider domain.Provider
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&provider, model.ProviderID).Error; err != nil {
			return err
		}

		externalID := model.ExternalID
		if input.ExternalID != nil {
			externalID = strings.TrimSpace(*input.ExternalID)
			if externalID == "" {
				return ErrMissingModelExternalID
			}
		}
		status := model.Status
		if input.Status != nil {
			status = *input.Status
			if err := validateModelStatus(status); err != nil {
				return err
			}
		}
		displayName := model.DisplayName
		if input.DisplayName != nil {
			displayName = firstNonEmpty(*input.DisplayName, externalID)
		}
		owner := model.Owner
		if input.Owner != nil {
			owner = strings.TrimSpace(*input.Owner)
		}
		family := model.Family
		if input.Family != nil {
			family = firstNonEmpty(*input.Family, modelFamily(externalID))
		}
		adapterOverride := model.AdapterOverride
		if input.AdapterOverride != nil {
			adapterOverride = strings.TrimSpace(*input.AdapterOverride)
		}

		metadata := datatypes.JSONMap(model.Metadata)
		if input.Metadata != nil || input.ContextWindow != nil || input.Modalities != nil || input.Capabilities != nil {
			metadata = mergeManualModelMetadata(model.Metadata, input.Metadata, input.ContextWindow, input.Modalities, input.Capabilities, provider.Protocol, externalID)
		}

		updates := map[string]any{
			"external_id":      externalID,
			"display_name":     displayName,
			"owner":            owner,
			"family":           family,
			"discovery_source": "manual",
			"status":           status,
			"adapter_override": adapterOverride,
			"metadata":         metadata,
			"last_seen_at":     &now,
			"stale_at":         nil,
		}
		if model.DiscoveredAt == nil {
			updates["discovered_at"] = &now
		}
		if err := tx.Model(&domain.Model{}).Where("id = ?", model.ID).Updates(updates).Error; err != nil {
			return err
		}
		if len(input.Capabilities) > 0 {
			seedModel := domain.Model{ID: model.ID, ProviderID: provider.ID, ExternalID: externalID}
			if err := seedManualCapabilities(tx, provider, seedModel, input.Capabilities, now); err != nil {
				return err
			}
		}
		if input.Pricing != nil {
			if err := upsertManualPricing(tx, provider.ID, model.ID, input.Pricing, now); err != nil {
				return err
			}
		}
		var reloaded domain.Model
		if err := tx.First(&reloaded, model.ID).Error; err != nil {
			return err
		}
		model = reloaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &model, nil
}

func (s *Service) DiscoverModels(ctx context.Context, input DiscoverInput) (*domain.DiscoveryRun, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is required")
	}
	if s.adapters == nil {
		return nil, errors.New("adapter registry is required")
	}
	if s.secrets == nil {
		return nil, errors.New("secret resolver is required")
	}

	var provider domain.Provider
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&provider, input.ProviderID).Error; err != nil {
		return nil, err
	}
	key, err := s.discoveryKey(ctx, provider.ID, input.ProviderKeyID)
	if err != nil {
		return nil, err
	}
	adapter, err := s.adapters.Select(provider.Protocol, domain.CapabilityChat, "")
	if err != nil {
		return nil, err
	}

	startedAt := s.now()
	run := &domain.DiscoveryRun{
		ProviderID:      provider.ID,
		ProviderKeyID:   &key.ID,
		AdapterID:       adapter.ID(),
		Status:          "running",
		StartedAt:       startedAt,
		DiscoveredCount: 0,
	}
	if err := s.db.WithContext(ctx).Create(run).Error; err != nil {
		return nil, err
	}

	secret, err := s.secrets.ResolveProviderKey(ctx, key.ID)
	if err != nil {
		failed, finishErr := s.finishDiscovery(ctx, run, "failed", domain.ErrorConfigAuth, err.Error(), nil, startedAt)
		return failed, errors.Join(err, finishErr)
	}
	result, listErr := adapter.ListModels(ctx, adapters.ListModelsRequest{
		Config: adapters.ProviderConfig{
			ProviderID:    provider.ID,
			ProviderKeyID: key.ID,
			BaseURL:       provider.BaseURL,
			APIKey:        secret,
			Timeout:       time.Duration(provider.TimeoutMillis) * time.Millisecond,
			ProxyURL:      stringPtrValue(provider.ProxyURL),
			Metadata:      map[string]any(provider.Metadata),
		},
	})
	if listErr != nil {
		errorClass := classifyDiscoveryError(listErr)
		failed, finishErr := s.finishDiscovery(ctx, run, "failed", errorClass, listErr.Error(), nil, startedAt)
		return failed, errors.Join(listErr, finishErr)
	}

	stats, err := s.persistDiscoveredModels(ctx, provider, key, result.Models, startedAt)
	if err != nil {
		failed, finishErr := s.finishDiscovery(ctx, run, "failed", domain.ErrorUnknown, err.Error(), nil, startedAt)
		return failed, errors.Join(err, finishErr)
	}
	return s.finishDiscovery(ctx, run, "success", "", "", &stats, startedAt)
}

func (s *Service) CapabilityMatrix(ctx context.Context, query MatrixQuery) ([]MatrixRow, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is required")
	}
	db := s.db.WithContext(ctx).
		Table("model_capabilities").
		Select(`model_capabilities.provider_id,
providers.display_name AS provider_name,
models.id AS model_id,
models.external_id AS external_model_id,
models.display_name,
models.status AS model_status,
model_capabilities.capability,
model_capabilities.source,
model_capabilities.confidence,
model_capabilities.probe_status,
model_capabilities.last_probed_at,
model_capabilities.evidence_artifact_id AS evidence_artifact,
model_capabilities.details`).
		Joins("JOIN models ON models.id = model_capabilities.model_id").
		Joins("JOIN providers ON providers.id = model_capabilities.provider_id").
		Where("model_capabilities.deleted_at IS NULL AND models.deleted_at IS NULL AND providers.deleted_at IS NULL")
	if query.ProviderID != nil {
		db = db.Where("model_capabilities.provider_id = ?", *query.ProviderID)
	}
	if query.ModelID != nil {
		db = db.Where("model_capabilities.model_id = ?", *query.ModelID)
	}
	if query.ProviderKeyID != nil {
		db = db.Joins("JOIN key_model_availabilities kma_filter ON kma_filter.model_id = model_capabilities.model_id AND kma_filter.provider_key_id = ? AND kma_filter.deleted_at IS NULL", *query.ProviderKeyID)
	}
	if query.Capability != nil {
		db = db.Where("model_capabilities.capability = ?", *query.Capability)
	}
	if query.Source != nil {
		db = db.Where("model_capabilities.source = ?", *query.Source)
	}
	if query.Confidence != nil {
		db = db.Where("model_capabilities.confidence = ?", *query.Confidence)
	}
	if query.ProbeStatus != nil {
		db = db.Where("model_capabilities.probe_status = ?", *query.ProbeStatus)
	}
	var rows []MatrixRow
	if err := db.Order("providers.display_name asc, models.external_id asc, model_capabilities.capability asc").Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []MatrixRow{}, nil
	}
	if err := s.loadAvailabilityCounts(ctx, rows, query.ProviderKeyID); err != nil {
		return nil, err
	}
	for idx := range rows {
		rows[idx].Supported = rows[idx].ProbeStatus != domain.ProbeFailed && rows[idx].ProbeStatus != domain.ProbeUnsupported
	}
	return rows, nil
}

type discoveryStats struct {
	discovered int
	added      int
	changed    int
	stale      int
}

func (s *Service) discoveryKey(ctx context.Context, providerID uint64, providerKeyID *uint64) (domain.ProviderKey, error) {
	var key domain.ProviderKey
	query := s.db.WithContext(ctx).Where("provider_id = ? AND status <> ? AND deleted_at IS NULL", providerID, domain.StatusDeleted)
	if providerKeyID != nil {
		query = query.Where("id = ?", *providerKeyID)
	} else {
		query = query.Where("status IN ?", []domain.Status{domain.StatusActive, domain.StatusPending}).Order("status = 'active' desc")
	}
	if err := query.Order("created_at asc").First(&key).Error; err != nil {
		return domain.ProviderKey{}, err
	}
	return key, nil
}

func (s *Service) persistDiscoveredModels(ctx context.Context, provider domain.Provider, key domain.ProviderKey, listed []adapters.ListedModel, now time.Time) (discoveryStats, error) {
	stats := discoveryStats{discovered: len(listed)}
	seen := map[string]struct{}{}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, item := range listed {
			externalID := strings.TrimSpace(item.ExternalID)
			if externalID == "" {
				continue
			}
			seen[externalID] = struct{}{}
			var existing domain.Model
			err := tx.Where("provider_id = ? AND external_id = ?", provider.ID, externalID).First(&existing).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				model := domain.Model{
					ProviderID:      provider.ID,
					ExternalID:      externalID,
					DisplayName:     firstNonEmpty(item.DisplayName, externalID),
					Owner:           item.Owner,
					Family:          modelFamily(externalID),
					DiscoverySource: "adapter",
					Status:          domain.StatusActive,
					Metadata:        datatypes.JSONMap(item.Metadata),
					DiscoveredAt:    &now,
					LastSeenAt:      &now,
				}
				if err := tx.Create(&model).Error; err != nil {
					return err
				}
				stats.added++
				if err := seedCapabilities(tx, provider, model, now); err != nil {
					return err
				}
				if err := upsertKeyAvailability(tx, provider.ID, key.ID, model.ID, externalID, true, domain.ProbePassed, nil, now); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			displayName := firstNonEmpty(item.DisplayName, existing.DisplayName, externalID)
			family := firstNonEmpty(existing.Family, modelFamily(externalID))
			metadata := datatypes.JSONMap(item.Metadata)
			changed := modelChanged(existing, displayName, item.Owner, family, metadata)
			updates := map[string]any{
				"display_name":     displayName,
				"owner":            item.Owner,
				"family":           family,
				"discovery_source": "adapter",
				"status":           domain.StatusActive,
				"metadata":         metadata,
				"last_seen_at":     &now,
				"stale_at":         nil,
			}
			if existing.DiscoveredAt == nil {
				updates["discovered_at"] = &now
				changed = true
			}
			if err := tx.Model(&domain.Model{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
				return err
			}
			if changed {
				stats.changed++
			}
			existing.ExternalID = externalID
			existing.DisplayName = displayName
			existing.Status = domain.StatusActive
			if err := seedCapabilities(tx, provider, existing, now); err != nil {
				return err
			}
			if err := upsertKeyAvailability(tx, provider.ID, key.ID, existing.ID, externalID, true, domain.ProbePassed, nil, now); err != nil {
				return err
			}
		}
		var existingModels []domain.Model
		if err := tx.Where("provider_id = ? AND discovery_source = ? AND status = ?", provider.ID, "adapter", domain.StatusActive).Find(&existingModels).Error; err != nil {
			return err
		}
		for _, model := range existingModels {
			if _, ok := seen[model.ExternalID]; ok {
				continue
			}
			if err := tx.Model(&domain.Model{}).Where("id = ?", model.ID).Updates(map[string]any{
				"status":   domain.StatusPending,
				"stale_at": &now,
			}).Error; err != nil {
				return err
			}
			stats.stale++
		}
		return nil
	})
	return stats, err
}

func (s *Service) finishDiscovery(ctx context.Context, run *domain.DiscoveryRun, status string, errorClass domain.ErrorClass, message string, stats *discoveryStats, startedAt time.Time) (*domain.DiscoveryRun, error) {
	finishedAt := s.now()
	updates := map[string]any{
		"status":      status,
		"finished_at": &finishedAt,
	}
	if errorClass != "" {
		updates["error_class"] = &errorClass
	}
	if message != "" {
		updates["error_message"] = message
	}
	if stats != nil {
		updates["discovered_count"] = stats.discovered
		updates["added_count"] = stats.added
		updates["changed_count"] = stats.changed
		updates["stale_count"] = stats.stale
	}
	if err := s.db.WithContext(ctx).Model(&domain.DiscoveryRun{}).Where("id = ?", run.ID).Updates(updates).Error; err != nil {
		return nil, err
	}
	if status == "success" {
		_ = s.db.WithContext(ctx).Model(&domain.Provider{}).Where("id = ?", run.ProviderID).Updates(map[string]any{
			"last_checked_at":    &finishedAt,
			"last_check_message": fmt.Sprintf("discovered %d models", valueOrZero(stats)),
		}).Error
	}
	if err := s.db.WithContext(ctx).First(run, run.ID).Error; err != nil {
		return nil, err
	}
	_ = startedAt
	return run, nil
}

func (s *Service) loadAvailabilityCounts(ctx context.Context, rows []MatrixRow, providerKeyID *uint64) error {
	modelIDs := make([]uint64, 0, len(rows))
	providerIDs := make([]uint64, 0, len(rows))
	seenModels := map[uint64]struct{}{}
	seenProviders := map[uint64]struct{}{}
	for _, row := range rows {
		if _, ok := seenModels[row.ModelID]; !ok {
			modelIDs = append(modelIDs, row.ModelID)
			seenModels[row.ModelID] = struct{}{}
		}
		if _, ok := seenProviders[row.ProviderID]; !ok {
			providerIDs = append(providerIDs, row.ProviderID)
			seenProviders[row.ProviderID] = struct{}{}
		}
	}
	type availabilityRow struct {
		ProviderID uint64
		ModelID    uint64
		Available  bool
		Count      int64
	}
	var counts []availabilityRow
	countQuery := s.db.WithContext(ctx).
		Model(&domain.KeyModelAvailability{}).
		Select("provider_id, model_id, available, COUNT(*) AS count").
		Where("model_id IN ?", modelIDs).
		Where("deleted_at IS NULL")
	if providerKeyID != nil {
		countQuery = countQuery.Where("provider_key_id = ?", *providerKeyID)
	}
	if err := countQuery.Group("provider_id, model_id, available").Scan(&counts).Error; err != nil {
		return err
	}
	availability := map[uint64]map[bool]int64{}
	for _, count := range counts {
		if availability[count.ModelID] == nil {
			availability[count.ModelID] = map[bool]int64{}
		}
		availability[count.ModelID][count.Available] += count.Count
	}
	totalKeys := map[uint64]int64{}
	if providerKeyID != nil {
		var scopedKey domain.ProviderKey
		if err := s.db.WithContext(ctx).
			Where("id = ? AND status <> ? AND deleted_at IS NULL", *providerKeyID, domain.StatusDeleted).
			First(&scopedKey).Error; err == nil {
			totalKeys[scopedKey.ProviderID] = 1
		}
	} else {
		type keyCount struct {
			ProviderID uint64
			Count      int64
		}
		var keyCounts []keyCount
		if err := s.db.WithContext(ctx).
			Model(&domain.ProviderKey{}).
			Select("provider_id, COUNT(*) AS count").
			Where("provider_id IN ? AND status <> ? AND deleted_at IS NULL", providerIDs, domain.StatusDeleted).
			Group("provider_id").
			Scan(&keyCounts).Error; err != nil {
			return err
		}
		for _, count := range keyCounts {
			totalKeys[count.ProviderID] = count.Count
		}
	}
	for idx := range rows {
		rows[idx].KeyAvailable = availability[rows[idx].ModelID][true]
		rows[idx].KeyUnavailable = availability[rows[idx].ModelID][false]
		known := rows[idx].KeyAvailable + rows[idx].KeyUnavailable
		if unknown := totalKeys[rows[idx].ProviderID] - known; unknown > 0 {
			rows[idx].KeyUnknown = unknown
		}
	}
	return nil
}

func seedManualCapabilities(tx *gorm.DB, provider domain.Provider, model domain.Model, capabilities []domain.Capability, now time.Time) error {
	normalized, err := normalizeCapabilities(capabilities)
	if err != nil {
		return err
	}
	if len(normalized) == 0 {
		return seedCapabilities(tx, provider, model, now)
	}
	for _, capability := range normalized {
		record := domain.ModelCapability{
			ProviderID:  provider.ID,
			ModelID:     model.ID,
			Capability:  capability,
			Source:      domain.CapabilitySourceManual,
			Confidence:  string(domain.CapabilitySourceManual),
			ProbeStatus: domain.ProbeUnknown,
			Details: datatypes.JSONMap{
				"reason": "manual_definition",
				"model":  model.ExternalID,
			},
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "model_id"}, {Name: "capability"}},
			DoUpdates: clause.Assignments(map[string]any{
				"provider_id":  record.ProviderID,
				"source":       record.Source,
				"confidence":   record.Confidence,
				"probe_status": record.ProbeStatus,
				"details":      record.Details,
				"updated_at":   now,
				"deleted_at":   nil,
			}),
		}).Create(&record).Error; err != nil {
			return err
		}
	}
	return nil
}

func upsertManualPricing(tx *gorm.DB, providerID uint64, modelID uint64, input *ManualPricingInput, now time.Time) error {
	if input == nil {
		return nil
	}
	currency := strings.TrimSpace(input.Currency)
	if currency == "" {
		currency = "USD"
	}
	effectiveFrom := input.EffectiveFrom
	if effectiveFrom == nil {
		effectiveFrom = &now
	}
	record := domain.ModelPricing{
		ProviderID:           providerID,
		ModelID:              modelID,
		Currency:             currency,
		InputTokenUnitPrice:  input.InputTokenUnitPrice,
		OutputTokenUnitPrice: input.OutputTokenUnitPrice,
		ImageUnitPrice:       input.ImageUnitPrice,
		AudioSecondUnitPrice: input.AudioSecondUnitPrice,
		VideoSecondUnitPrice: input.VideoSecondUnitPrice,
		Details:              datatypes.JSONMap(input.Details),
		EffectiveFrom:        effectiveFrom,
		EffectiveTo:          input.EffectiveTo,
	}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "model_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"provider_id":             providerID,
			"currency":                record.Currency,
			"input_token_unit_price":  record.InputTokenUnitPrice,
			"output_token_unit_price": record.OutputTokenUnitPrice,
			"image_unit_price":        record.ImageUnitPrice,
			"audio_second_unit_price": record.AudioSecondUnitPrice,
			"video_second_unit_price": record.VideoSecondUnitPrice,
			"details":                 record.Details,
			"effective_from":          record.EffectiveFrom,
			"effective_to":            record.EffectiveTo,
			"updated_at":              now,
			"deleted_at":              nil,
		}),
	}).Create(&record).Error
}

func manualModelMetadata(input map[string]any, contextWindow *int, modalities []string) datatypes.JSONMap {
	metadata := datatypes.JSONMap{}
	for key, value := range input {
		metadata[key] = value
	}
	metadata["definition_source"] = "manual"
	if contextWindow != nil {
		metadata["context_window"] = *contextWindow
	}
	if len(modalities) > 0 {
		metadata["modalities"] = modalities
	}
	return metadata
}

func mergeManualModelMetadata(existing datatypes.JSONMap, input map[string]any, contextWindow *int, modalities []string, capabilities []domain.Capability, protocol domain.ProtocolType, externalID string) datatypes.JSONMap {
	metadata := datatypes.JSONMap{}
	for key, value := range existing {
		metadata[key] = value
	}
	for key, value := range input {
		metadata[key] = value
	}
	if _, ok := metadata["definition_source"]; !ok {
		metadata["definition_source"] = "manual"
	}
	if contextWindow != nil {
		metadata["context_window"] = *contextWindow
	}
	if modalities != nil {
		normalized := normalizeModalities(modalities)
		if len(normalized) > 0 {
			metadata["modalities"] = normalized
		} else {
			delete(metadata, "modalities")
		}
	} else if capabilities != nil {
		normalized := manualModalities(nil, capabilities, protocol, externalID)
		if len(normalized) > 0 {
			metadata["modalities"] = normalized
		}
	}
	return metadata
}

func manualModalities(input []string, capabilities []domain.Capability, protocol domain.ProtocolType, modelID string) []string {
	modalities := normalizeModalities(input)
	if len(modalities) > 0 {
		return modalities
	}
	caps := capabilities
	if len(caps) == 0 {
		seeds := capabilitySeeds(protocol, modelID)
		caps = make([]domain.Capability, 0, len(seeds))
		for _, seed := range seeds {
			caps = append(caps, seed.capability)
		}
	}
	set := map[string]struct{}{}
	for _, capability := range caps {
		switch capability {
		case domain.CapabilityChat, domain.CapabilityChatStream, domain.CapabilityEmbedding, domain.CapabilityFunctionTools:
			set["text"] = struct{}{}
		case domain.CapabilityVision:
			set["image"] = struct{}{}
			set["text"] = struct{}{}
		case domain.CapabilityImage:
			set["image"] = struct{}{}
		case domain.CapabilityAudio:
			set["audio"] = struct{}{}
		case domain.CapabilityVideo:
			set["video"] = struct{}{}
		case domain.CapabilityAsyncTask:
			set["async"] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for modality := range set {
		out = append(out, modality)
	}
	sort.Strings(out)
	return out
}

func normalizeModalities(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		normalized := strings.ToLower(strings.TrimSpace(value))
		if normalized == "" {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	sort.Strings(out)
	return out
}

func normalizeCapabilities(values []domain.Capability) ([]domain.Capability, error) {
	seen := map[domain.Capability]struct{}{}
	out := make([]domain.Capability, 0, len(values))
	for _, value := range values {
		if value == "" {
			return nil, ErrMissingCapability
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func validateModelStatus(status domain.Status) error {
	switch status {
	case domain.StatusActive, domain.StatusPending, domain.StatusDisabled, domain.StatusUnhealthy:
		return nil
	default:
		return ErrInvalidModelStatus
	}
}

func modelChanged(existing domain.Model, displayName string, owner string, family string, metadata datatypes.JSONMap) bool {
	if existing.DisplayName != displayName || existing.Owner != owner || existing.Family != family || existing.Status != domain.StatusActive || existing.StaleAt != nil {
		return true
	}
	return !reflect.DeepEqual(map[string]any(existing.Metadata), map[string]any(metadata))
}

func seedCapabilities(tx *gorm.DB, provider domain.Provider, model domain.Model, now time.Time) error {
	seeds := capabilitySeeds(provider.Protocol, model.ExternalID)
	for _, seed := range seeds {
		record := domain.ModelCapability{
			ProviderID:   provider.ID,
			ModelID:      model.ID,
			Capability:   seed.capability,
			Source:       seed.source,
			Confidence:   string(seed.source),
			ProbeStatus:  domain.ProbeUnknown,
			Details:      datatypes.JSONMap{"reason": seed.reason, "model": model.ExternalID},
			LastProbedAt: nil,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "model_id"}, {Name: "capability"}},
			DoUpdates: clause.Assignments(map[string]any{
				"provider_id":  record.ProviderID,
				"source":       record.Source,
				"confidence":   record.Confidence,
				"probe_status": record.ProbeStatus,
				"details":      record.Details,
				"updated_at":   now,
				"deleted_at":   nil,
			}),
		}).Create(&record).Error; err != nil {
			return err
		}
	}
	return nil
}

type capabilitySeed struct {
	capability domain.Capability
	source     domain.CapabilitySource
	reason     string
}

func capabilitySeeds(protocol domain.ProtocolType, modelID string) []capabilitySeed {
	byCapability := map[domain.Capability]capabilitySeed{}
	for _, capability := range presetCapabilities(protocol, modelID) {
		byCapability[capability] = capabilitySeed{
			capability: capability,
			source:     domain.CapabilitySourceDeclared,
			reason:     "provider_preset",
		}
	}
	for _, capability := range inferCapabilities(protocol, modelID) {
		if _, exists := byCapability[capability]; exists {
			continue
		}
		byCapability[capability] = capabilitySeed{
			capability: capability,
			source:     domain.CapabilitySourceHeuristic,
			reason:     "model_name_heuristic",
		}
	}
	out := make([]capabilitySeed, 0, len(byCapability))
	for _, seed := range byCapability {
		out = append(out, seed)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].capability < out[j].capability })
	return out
}

func presetCapabilities(protocol domain.ProtocolType, modelID string) []domain.Capability {
	normalized := strings.ToLower(modelID)
	switch {
	case strings.Contains(normalized, "embed"):
		return []domain.Capability{domain.CapabilityEmbedding}
	case strings.Contains(normalized, "image") || strings.Contains(normalized, "dall"):
		return []domain.Capability{domain.CapabilityImage}
	case strings.Contains(normalized, "audio") || strings.Contains(normalized, "tts") || strings.Contains(normalized, "whisper"):
		return []domain.Capability{domain.CapabilityAudio}
	case strings.Contains(normalized, "video"):
		return []domain.Capability{domain.CapabilityVideo}
	}
	switch protocol {
	case domain.ProtocolOpenAICompatible, domain.ProtocolNewAPICompatible, domain.ProtocolTuziCompatible, domain.ProtocolGeminiNative, domain.ProtocolAnthropicNative:
		return []domain.Capability{domain.CapabilityChat, domain.CapabilityChatStream}
	case domain.ProtocolAsyncMedia:
		return []domain.Capability{domain.CapabilityAsyncTask}
	default:
		return nil
	}
}

func upsertKeyAvailability(tx *gorm.DB, providerID uint64, keyID uint64, modelID uint64, externalID string, available bool, status domain.ProbeStatus, errorClass *domain.ErrorClass, checkedAt time.Time) error {
	record := domain.KeyModelAvailability{
		ProviderID:      providerID,
		ProviderKeyID:   keyID,
		ModelID:         modelID,
		ExternalModelID: externalID,
		Available:       available,
		Status:          status,
		ErrorClass:      errorClass,
		LastCheckedAt:   &checkedAt,
		Metadata:        datatypes.JSONMap{"source": "discovery"},
	}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "provider_key_id"}, {Name: "model_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"provider_id":       providerID,
			"external_model_id": externalID,
			"available":         available,
			"status":            status,
			"error_class":       errorClass,
			"last_checked_at":   &checkedAt,
			"metadata":          record.Metadata,
			"deleted_at":        nil,
		}),
	}).Create(&record).Error
}

func inferCapabilities(protocol domain.ProtocolType, modelID string) []domain.Capability {
	normalized := strings.ToLower(modelID)
	set := map[domain.Capability]struct{}{
		domain.CapabilityChat:       {},
		domain.CapabilityChatStream: {},
	}
	if strings.Contains(normalized, "embed") {
		set[domain.CapabilityEmbedding] = struct{}{}
		delete(set, domain.CapabilityChat)
		delete(set, domain.CapabilityChatStream)
	}
	if strings.Contains(normalized, "image") || strings.Contains(normalized, "dall") || strings.Contains(normalized, "audio") || strings.Contains(normalized, "tts") || strings.Contains(normalized, "whisper") || strings.Contains(normalized, "video") {
		delete(set, domain.CapabilityChat)
		delete(set, domain.CapabilityChatStream)
	}
	if strings.Contains(normalized, "vision") || strings.Contains(normalized, "vl") || strings.Contains(normalized, "gpt-4o") {
		set[domain.CapabilityVision] = struct{}{}
	}
	if strings.Contains(normalized, "image") || strings.Contains(normalized, "dall") {
		set[domain.CapabilityImage] = struct{}{}
	}
	if strings.Contains(normalized, "audio") || strings.Contains(normalized, "tts") || strings.Contains(normalized, "whisper") {
		set[domain.CapabilityAudio] = struct{}{}
	}
	if strings.Contains(normalized, "video") {
		set[domain.CapabilityVideo] = struct{}{}
	}
	if protocol == domain.ProtocolAsyncMedia {
		set[domain.CapabilityAsyncTask] = struct{}{}
	}
	out := make([]domain.Capability, 0, len(set))
	for capability := range set {
		out = append(out, capability)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func classifyDiscoveryError(err error) domain.ErrorClass {
	var statusErr *adapters.HTTPStatusError
	if errors.As(err, &statusErr) && statusErr.ErrorClass != "" {
		return statusErr.ErrorClass
	}
	if errors.Is(err, adapters.ErrUnsupportedCapability) {
		return domain.ErrorCapabilityUnsupported
	}
	return domain.ErrorUnknown
}

func stringPtrValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func modelFamily(modelID string) string {
	parts := strings.FieldsFunc(strings.ToLower(modelID), func(r rune) bool {
		return r == '-' || r == '_' || r == ':' || r == '/'
	})
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

func valueOrZero(stats *discoveryStats) int {
	if stats == nil {
		return 0
	}
	return stats.discovered
}
