package probes

import (
	"context"
	"errors"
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

func NewService(db *gorm.DB, registry *adapters.Registry, secrets SecretResolver) *Service {
	return &Service{
		db:       db,
		adapters: registry,
		secrets:  secrets,
		now:      func() time.Time { return time.Now().UTC() },
	}
}

type TriggerInput struct {
	ModelID       uint64
	ProviderKeyID *uint64
	Capability    domain.Capability
	Payload       map[string]any
	Actor         string
	Reason        string
}

type Result struct {
	Model        domain.Model
	Provider     domain.Provider
	ProviderKey  domain.ProviderKey
	Capability   domain.ModelCapability
	Availability domain.KeyModelAvailability
	Probe        adapters.ProbeResult
}

func (s *Service) Trigger(ctx context.Context, input TriggerInput) (Result, error) {
	if s == nil || s.db == nil {
		return Result{}, errors.New("database is required")
	}
	if s.adapters == nil {
		return Result{}, errors.New("adapter registry is required")
	}
	if s.secrets == nil {
		return Result{}, errors.New("secret resolver is required")
	}
	if input.Capability == "" {
		input.Capability = domain.CapabilityChat
	}
	var model domain.Model
	if err := s.db.WithContext(ctx).Where("deleted_at IS NULL").First(&model, input.ModelID).Error; err != nil {
		return Result{}, err
	}
	var provider domain.Provider
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&provider, model.ProviderID).Error; err != nil {
		return Result{}, err
	}
	key, err := s.probeKey(ctx, provider.ID, input.ProviderKeyID)
	if err != nil {
		return Result{}, err
	}
	adapter, err := s.adapters.Select(provider.Protocol, input.Capability, model.AdapterOverride)
	if err != nil {
		unsupported := adapters.ProbeResult{
			Supported:  false,
			Status:     domain.ProbeUnsupported,
			ErrorClass: domain.ErrorCapabilityUnsupported,
			Message:    err.Error(),
		}
		result, recordErr := s.record(ctx, provider, key, model, input, unsupported)
		if recordErr != nil {
			return result, errors.Join(err, recordErr)
		}
		return result, nil
	}
	secret, err := s.secrets.ResolveProviderKey(ctx, key.ID)
	if err != nil {
		return Result{}, err
	}
	probeResult, probeErr := adapter.Probe(ctx, adapters.ProbeRequest{
		Config: adapters.ProviderConfig{
			ProviderID:    provider.ID,
			ProviderKeyID: key.ID,
			BaseURL:       provider.BaseURL,
			APIKey:        secret,
			Timeout:       time.Duration(provider.TimeoutMillis) * time.Millisecond,
			ProxyURL:      stringPtrValue(provider.ProxyURL),
			Metadata:      map[string]any(provider.Metadata),
		},
		Model:      model.ExternalID,
		Capability: input.Capability,
		Payload:    input.Payload,
	})
	recorded, recordErr := s.record(ctx, provider, key, model, input, probeResult)
	if recordErr != nil {
		return recorded, errors.Join(probeErr, recordErr)
	}
	return recorded, nil
}

func (s *Service) probeKey(ctx context.Context, providerID uint64, providerKeyID *uint64) (domain.ProviderKey, error) {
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

func (s *Service) record(ctx context.Context, provider domain.Provider, key domain.ProviderKey, model domain.Model, input TriggerInput, probe adapters.ProbeResult) (Result, error) {
	now := s.now()
	status := probe.Status
	if status == "" {
		if probe.Supported {
			status = domain.ProbePassed
		} else {
			status = domain.ProbeFailed
		}
	}
	source := domain.CapabilitySourceProbed
	if status == domain.ProbeFailed || status == domain.ProbeUnsupported {
		source = domain.CapabilitySourceFailed
	}
	preserveModelCapability := shouldPreserveModelCapability(probe)
	details := datatypes.JSONMap{
		"reason":      firstNonEmpty(input.Reason, "active_probe"),
		"message":     probe.Message,
		"error_class": string(probe.ErrorClass),
		"evidence":    probe.RawEvidence,
	}
	if preserveModelCapability {
		details["preserved_model_capability"] = true
	}
	var capability domain.ModelCapability
	var availability domain.KeyModelAvailability
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing domain.ModelCapability
		err := tx.Where("model_id = ? AND capability = ?", model.ID, input.Capability).First(&existing).Error
		recordSource := source
		recordStatus := status
		recordConfidence := string(domain.CapabilitySourceProbed)
		if preserveModelCapability {
			recordSource = domain.CapabilitySourceHeuristic
			recordStatus = domain.ProbeUnknown
			recordConfidence = string(domain.CapabilitySourceHeuristic)
			if err == nil {
				recordSource = existing.Source
				recordStatus = existing.ProbeStatus
				recordConfidence = existing.Confidence
			}
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			capability = domain.ModelCapability{
				ProviderID:   provider.ID,
				ModelID:      model.ID,
				Capability:   input.Capability,
				Source:       recordSource,
				Confidence:   recordConfidence,
				ProbeStatus:  recordStatus,
				Details:      details,
				LastProbedAt: &now,
				Timestamped:  domain.Timestamped{CreatedAt: now, UpdatedAt: now},
			}
			if err := tx.Create(&capability).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			capability = existing
			history := domain.CapabilityHistory{
				ProviderID:        provider.ID,
				ModelID:           model.ID,
				ModelCapabilityID: existing.ID,
				Capability:        input.Capability,
				PreviousSource:    existing.Source,
				NewSource:         recordSource,
				PreviousStatus:    existing.ProbeStatus,
				NewStatus:         recordStatus,
				ErrorClass:        errorClassPtr(probe.ErrorClass),
				ChangedBy:         firstNonEmpty(input.Actor, "system"),
				ChangeReason:      firstNonEmpty(input.Reason, "active_probe"),
				CreatedAt:         now,
			}
			if err := tx.Create(&history).Error; err != nil {
				return err
			}
			if err := tx.Model(&domain.ModelCapability{}).Where("id = ?", existing.ID).Updates(map[string]any{
				"source":         recordSource,
				"confidence":     recordConfidence,
				"probe_status":   recordStatus,
				"details":        details,
				"last_probed_at": &now,
				"updated_at":     now,
				"deleted_at":     nil,
			}).Error; err != nil {
				return err
			}
			if err := tx.First(&capability, existing.ID).Error; err != nil {
				return err
			}
		}

		available := status == domain.ProbePassed
		availability = domain.KeyModelAvailability{
			ProviderID:      provider.ID,
			ProviderKeyID:   key.ID,
			ModelID:         model.ID,
			ExternalModelID: model.ExternalID,
			Available:       available,
			Status:          status,
			ErrorClass:      errorClassPtr(probe.ErrorClass),
			LastCheckedAt:   &now,
			Metadata: datatypes.JSONMap{
				"source":  "active_probe",
				"message": probe.Message,
			},
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "provider_key_id"}, {Name: "model_id"}},
			DoUpdates: clause.Assignments(map[string]any{
				"provider_id":       provider.ID,
				"external_model_id": model.ExternalID,
				"available":         available,
				"status":            status,
				"error_class":       errorClassPtr(probe.ErrorClass),
				"last_checked_at":   &now,
				"metadata":          availability.Metadata,
				"deleted_at":        nil,
			}),
		}).Select("ProviderID", "ProviderKeyID", "ModelID", "ExternalModelID", "Available", "Status", "ErrorClass", "LastCheckedAt", "Metadata").Create(&availability).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.KeyModelAvailability{}).
			Where("provider_key_id = ? AND model_id = ?", key.ID, model.ID).
			Update("available", available).Error; err != nil {
			return err
		}
		return tx.Where("provider_key_id = ? AND model_id = ?", key.ID, model.ID).First(&availability).Error
	})
	return Result{Model: model, Provider: provider, ProviderKey: key, Capability: capability, Availability: availability, Probe: probe}, err
}

func errorClassPtr(value domain.ErrorClass) *domain.ErrorClass {
	if value == "" {
		return nil
	}
	return &value
}

func shouldPreserveModelCapability(probe adapters.ProbeResult) bool {
	switch probe.ErrorClass {
	case "", domain.ErrorCapabilityUnsupported:
		return false
	case domain.ErrorModelUnavailable, domain.ErrorConfigAuth, domain.ErrorQuotaExhausted, domain.ErrorRateLimit, domain.ErrorTransientNetwork, domain.ErrorUpstream5xx:
		return true
	default:
		return false
	}
}

func stringPtrValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
