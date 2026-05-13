package providers

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"model-test-platform/server/internal/domain"
	"model-test-platform/server/internal/security"
)

var (
	ErrInvalidProtocol = errors.New("invalid provider protocol")
	ErrInvalidBaseURL  = errors.New("invalid provider base URL")
	ErrInvalidProxyURL = errors.New("invalid provider proxy URL")
	ErrMissingSecret   = errors.New("provider key secret is required")
)

type KeyCheckEnqueuer interface {
	EnqueueKeyCheck(ctx context.Context, providerID uint64, providerKeyID uint64) error
}

type Service struct {
	db       *gorm.DB
	cipher   *security.SecretCipher
	enqueuer KeyCheckEnqueuer
	now      func() time.Time
}

func NewService(db *gorm.DB, cipher *security.SecretCipher, enqueuer KeyCheckEnqueuer) *Service {
	return &Service{
		db:       db,
		cipher:   cipher,
		enqueuer: enqueuer,
		now:      time.Now,
	}
}

type CreateProviderInput struct {
	Name          string
	DisplayName   string
	Protocol      domain.ProtocolType
	BaseURL       string
	ProxyURL      *string
	TimeoutMillis int
	RatePolicy    map[string]any
	BudgetPolicy  map[string]any
	Metadata      map[string]any
	Actor         string
	RequestID     string
}

type UpdateProviderInput struct {
	ID            uint64
	Name          *string
	DisplayName   *string
	Protocol      *domain.ProtocolType
	BaseURL       *string
	ProxyURL      *string
	TimeoutMillis *int
	RatePolicy    map[string]any
	BudgetPolicy  map[string]any
	Metadata      map[string]any
	Status        *domain.Status
	Actor         string
	RequestID     string
}

func (s *Service) CreateProvider(ctx context.Context, input CreateProviderInput) (*domain.Provider, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is required")
	}
	if err := validateProvider(input.Protocol, input.BaseURL); err != nil {
		return nil, err
	}
	if input.ProxyURL != nil {
		if err := validateProxyURL(*input.ProxyURL); err != nil {
			return nil, err
		}
	}
	timeout := input.TimeoutMillis
	if timeout <= 0 {
		timeout = 30000
	}
	provider := &domain.Provider{
		Name:          input.Name,
		DisplayName:   input.DisplayName,
		Protocol:      input.Protocol,
		BaseURL:       input.BaseURL,
		ProxyURL:      input.ProxyURL,
		TimeoutMillis: timeout,
		Status:        domain.StatusPending,
		HealthStatus:  domain.HealthUnknown,
		RatePolicy:    datatypes.JSONMap(input.RatePolicy),
		BudgetPolicy:  datatypes.JSONMap(input.BudgetPolicy),
		Metadata:      datatypes.JSONMap(input.Metadata),
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(provider).Error; err != nil {
			return err
		}
		return createAudit(ctx, tx, input.Actor, "provider.create", "provider", provider.ID, input.RequestID, nil, provider)
	})
	if err != nil {
		return nil, err
	}
	return provider, nil
}

func (s *Service) UpdateProvider(ctx context.Context, input UpdateProviderInput) (*domain.Provider, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is required")
	}
	var provider domain.Provider
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&provider, input.ID).Error; err != nil {
			return err
		}
		before := provider
		protocol := provider.Protocol
		baseURL := provider.BaseURL
		if input.Protocol != nil {
			protocol = *input.Protocol
		}
		if input.BaseURL != nil {
			baseURL = *input.BaseURL
		}
		if err := validateProvider(protocol, baseURL); err != nil {
			return err
		}
		if input.Name != nil {
			provider.Name = *input.Name
		}
		if input.DisplayName != nil {
			provider.DisplayName = *input.DisplayName
		}
		provider.Protocol = protocol
		provider.BaseURL = baseURL
		if input.ProxyURL != nil {
			if *input.ProxyURL == "" {
				provider.ProxyURL = nil
			} else {
				if err := validateProxyURL(*input.ProxyURL); err != nil {
					return err
				}
				provider.ProxyURL = input.ProxyURL
			}
		}
		if input.TimeoutMillis != nil {
			if *input.TimeoutMillis <= 0 {
				provider.TimeoutMillis = 30000
			} else {
				provider.TimeoutMillis = *input.TimeoutMillis
			}
		}
		if input.RatePolicy != nil {
			provider.RatePolicy = datatypes.JSONMap(input.RatePolicy)
		}
		if input.BudgetPolicy != nil {
			provider.BudgetPolicy = datatypes.JSONMap(input.BudgetPolicy)
		}
		if input.Metadata != nil {
			provider.Metadata = datatypes.JSONMap(input.Metadata)
		}
		if input.Status != nil {
			if err := validateStatus(*input.Status); err != nil {
				return err
			}
			provider.Status = *input.Status
		}
		if err := tx.Save(&provider).Error; err != nil {
			return err
		}
		return createAudit(ctx, tx, input.Actor, "provider.update", "provider", provider.ID, input.RequestID, before, provider)
	})
	if err != nil {
		return nil, err
	}
	return &provider, nil
}

func (s *Service) DisableProvider(ctx context.Context, providerID uint64, actor string, requestID string) (*domain.Provider, error) {
	status := domain.StatusDisabled
	return s.UpdateProvider(ctx, UpdateProviderInput{ID: providerID, Status: &status, Actor: actor, RequestID: requestID})
}

func (s *Service) DeleteProvider(ctx context.Context, providerID uint64, actor string, requestID string) error {
	if s == nil || s.db == nil {
		return errors.New("database is required")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var provider domain.Provider
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&provider, providerID).Error; err != nil {
			return err
		}
		before := provider
		provider.Status = domain.StatusDeleted
		now := s.now().UTC()
		provider.DeletedAt = &now
		if err := tx.Save(&provider).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.ProviderKey{}).
			Where("provider_id = ? AND deleted_at IS NULL", provider.ID).
			Updates(map[string]any{"status": domain.StatusDeleted, "deleted_at": &now}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Model{}).
			Where("provider_id = ? AND deleted_at IS NULL", provider.ID).
			Updates(map[string]any{"status": domain.StatusDeleted, "deleted_at": &now}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.ModelCapability{}).
			Where("provider_id = ? AND deleted_at IS NULL", provider.ID).
			Update("deleted_at", &now).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.KeyModelAvailability{}).
			Where("provider_id = ? AND deleted_at IS NULL", provider.ID).
			Update("deleted_at", &now).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.ModelPricing{}).
			Where("provider_id = ? AND deleted_at IS NULL", provider.ID).
			Update("deleted_at", &now).Error; err != nil {
			return err
		}
		return createAudit(ctx, tx, actor, "provider.delete", "provider", provider.ID, requestID, before, provider)
	})
}

type AddKeyInput struct {
	ProviderID   uint64
	Name         string
	Secret       string
	Owner        string
	Labels       map[string]any
	RatePolicy   map[string]any
	BudgetPolicy map[string]any
	Metadata     map[string]any
	Actor        string
	RequestID    string
}

type UpdateKeyInput struct {
	ID           uint64
	Name         *string
	Owner        *string
	Labels       map[string]any
	RatePolicy   map[string]any
	BudgetPolicy map[string]any
	Metadata     map[string]any
	Status       *domain.Status
	Actor        string
	RequestID    string
}

func (s *Service) AddKey(ctx context.Context, input AddKeyInput) (*domain.ProviderKey, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is required")
	}
	if input.Secret == "" {
		return nil, ErrMissingSecret
	}
	if s.cipher == nil {
		return nil, errors.New("secret cipher is required")
	}
	aad := []byte(fmt.Sprintf("provider:%d", input.ProviderID))
	encrypted, err := s.cipher.Encrypt(input.Secret, aad)
	if err != nil {
		return nil, err
	}
	prefix, suffix := security.DisplayParts(input.Secret)
	key := &domain.ProviderKey{
		ProviderID:     input.ProviderID,
		Name:           input.Name,
		KeyCiphertext:  encrypted.Ciphertext,
		KeyNonce:       encrypted.Nonce,
		KeyFingerprint: security.Fingerprint(input.Secret),
		KeyPrefix:      prefix,
		KeySuffix:      suffix,
		Owner:          input.Owner,
		Labels:         datatypes.JSONMap(input.Labels),
		Status:         domain.StatusPending,
		HealthStatus:   domain.HealthUnknown,
		RatePolicy:     datatypes.JSONMap(input.RatePolicy),
		BudgetPolicy:   datatypes.JSONMap(input.BudgetPolicy),
		Metadata:       datatypes.JSONMap(input.Metadata),
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var provider domain.Provider
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&provider, input.ProviderID).Error; err != nil {
			return err
		}
		if err := tx.Create(key).Error; err != nil {
			return err
		}
		if err := createAudit(ctx, tx, input.Actor, "provider_key.create", "provider_key", key.ID, input.RequestID, nil, safeKeyAudit(key)); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if s.enqueuer != nil {
		if err := s.enqueuer.EnqueueKeyCheck(ctx, input.ProviderID, key.ID); err != nil {
			return nil, err
		}
	}
	return key, nil
}

func (s *Service) DecryptKey(ctx context.Context, key *domain.ProviderKey) (string, error) {
	if key == nil {
		return "", errors.New("provider key is nil")
	}
	if s.cipher == nil {
		return "", errors.New("secret cipher is required")
	}
	aad := []byte(fmt.Sprintf("provider:%d", key.ProviderID))
	return s.cipher.Decrypt(security.EncryptedSecret{Nonce: key.KeyNonce, Ciphertext: key.KeyCiphertext}, aad)
}

func (s *Service) RotateKey(ctx context.Context, providerKeyID uint64, newSecret string, actor string, requestID string) error {
	if newSecret == "" {
		return ErrMissingSecret
	}
	if s == nil || s.db == nil {
		return errors.New("database is required")
	}
	if s.cipher == nil {
		return errors.New("secret cipher is required")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var key domain.ProviderKey
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&key, providerKeyID).Error; err != nil {
			return err
		}
		before := safeKeyAudit(&key)
		aad := []byte(fmt.Sprintf("provider:%d", key.ProviderID))
		encrypted, err := s.cipher.Encrypt(newSecret, aad)
		if err != nil {
			return err
		}
		prefix, suffix := security.DisplayParts(newSecret)
		key.KeyCiphertext = encrypted.Ciphertext
		key.KeyNonce = encrypted.Nonce
		key.KeyFingerprint = security.Fingerprint(newSecret)
		key.KeyPrefix = prefix
		key.KeySuffix = suffix
		key.HealthStatus = domain.HealthUnknown
		key.LastCheckedAt = nil
		key.LastCheckStatus = ""
		key.LastCheckError = ""
		if err := tx.Save(&key).Error; err != nil {
			return err
		}
		if err := createAudit(ctx, tx, actor, "provider_key.rotate", "provider_key", key.ID, requestID, before, safeKeyAudit(&key)); err != nil {
			return err
		}
		if s.enqueuer != nil {
			return s.enqueuer.EnqueueKeyCheck(ctx, key.ProviderID, key.ID)
		}
		return nil
	})
}

func (s *Service) UpdateKey(ctx context.Context, input UpdateKeyInput) (*domain.ProviderKey, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is required")
	}
	var key domain.ProviderKey
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&key, input.ID).Error; err != nil {
			return err
		}
		before := safeKeyAudit(&key)
		if input.Name != nil {
			key.Name = *input.Name
		}
		if input.Owner != nil {
			key.Owner = *input.Owner
		}
		if input.Labels != nil {
			key.Labels = datatypes.JSONMap(input.Labels)
		}
		if input.RatePolicy != nil {
			key.RatePolicy = datatypes.JSONMap(input.RatePolicy)
		}
		if input.BudgetPolicy != nil {
			key.BudgetPolicy = datatypes.JSONMap(input.BudgetPolicy)
		}
		if input.Metadata != nil {
			key.Metadata = datatypes.JSONMap(input.Metadata)
		}
		if input.Status != nil {
			if err := validateStatus(*input.Status); err != nil {
				return err
			}
			key.Status = *input.Status
		}
		if err := tx.Save(&key).Error; err != nil {
			return err
		}
		return createAudit(ctx, tx, input.Actor, "provider_key.update", "provider_key", key.ID, input.RequestID, before, safeKeyAudit(&key))
	})
	if err != nil {
		return nil, err
	}
	return &key, nil
}

func (s *Service) DisableKey(ctx context.Context, providerKeyID uint64, actor string, requestID string) error {
	if s == nil || s.db == nil {
		return errors.New("database is required")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var key domain.ProviderKey
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&key, providerKeyID).Error; err != nil {
			return err
		}
		before := safeKeyAudit(&key)
		key.Status = domain.StatusDisabled
		if err := tx.Save(&key).Error; err != nil {
			return err
		}
		return createAudit(ctx, tx, actor, "provider_key.disable", "provider_key", key.ID, requestID, before, safeKeyAudit(&key))
	})
}

func (s *Service) DeleteKey(ctx context.Context, providerKeyID uint64, actor string, requestID string) error {
	if s == nil || s.db == nil {
		return errors.New("database is required")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var key domain.ProviderKey
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&key, providerKeyID).Error; err != nil {
			return err
		}
		before := safeKeyAudit(&key)
		key.Status = domain.StatusDeleted
		now := s.now().UTC()
		key.DeletedAt = &now
		if err := tx.Save(&key).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.KeyModelAvailability{}).
			Where("provider_key_id = ? AND deleted_at IS NULL", key.ID).
			Update("deleted_at", &now).Error; err != nil {
			return err
		}
		return createAudit(ctx, tx, actor, "provider_key.delete", "provider_key", key.ID, requestID, before, safeKeyAudit(&key))
	})
}

func (s *Service) TriggerKeyCheck(ctx context.Context, providerKeyID uint64) (*domain.ProviderKey, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is required")
	}
	var key domain.ProviderKey
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&key, providerKeyID).Error; err != nil {
		return nil, err
	}
	now := s.now().UTC()
	if err := s.db.WithContext(ctx).Model(&key).Updates(map[string]any{
		"last_checked_at":   &now,
		"last_check_status": "queued",
		"last_check_error":  "",
	}).Error; err != nil {
		return nil, err
	}
	key.LastCheckedAt = &now
	key.LastCheckStatus = "queued"
	key.LastCheckError = ""
	if s.enqueuer != nil {
		if err := s.enqueuer.EnqueueKeyCheck(ctx, key.ProviderID, key.ID); err != nil {
			return nil, err
		}
	}
	return &key, nil
}

func (s *Service) ListKeys(ctx context.Context, providerID uint64) ([]domain.ProviderKey, error) {
	var keys []domain.ProviderKey
	err := s.db.WithContext(ctx).
		Where("provider_id = ? AND status <> ? AND deleted_at IS NULL", providerID, domain.StatusDeleted).
		Order("created_at desc").
		Find(&keys).Error
	return keys, err
}

type HealthSummary struct {
	ProviderID     uint64
	ProviderStatus domain.HealthStatus
	TotalKeys      int64
	HealthyKeys    int64
	UnhealthyKeys  int64
	LastCheckedAt  *time.Time
}

func (s *Service) HealthSummary(ctx context.Context, providerID uint64) (HealthSummary, error) {
	var provider domain.Provider
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&provider, providerID).Error; err != nil {
		return HealthSummary{}, err
	}
	var total, healthy, unhealthy int64
	base := s.db.WithContext(ctx).Model(&domain.ProviderKey{}).Where("provider_id = ? AND status <> ? AND deleted_at IS NULL", providerID, domain.StatusDeleted)
	if err := base.Count(&total).Error; err != nil {
		return HealthSummary{}, err
	}
	if err := base.Where("health_status = ?", domain.HealthHealthy).Count(&healthy).Error; err != nil {
		return HealthSummary{}, err
	}
	if err := base.Where("health_status = ?", domain.HealthUnhealthy).Count(&unhealthy).Error; err != nil {
		return HealthSummary{}, err
	}
	return HealthSummary{
		ProviderID:     provider.ID,
		ProviderStatus: provider.HealthStatus,
		TotalKeys:      total,
		HealthyKeys:    healthy,
		UnhealthyKeys:  unhealthy,
		LastCheckedAt:  provider.LastCheckedAt,
	}, nil
}

func validateProvider(protocol domain.ProtocolType, rawBaseURL string) error {
	switch protocol {
	case domain.ProtocolOpenAICompatible, domain.ProtocolNewAPICompatible, domain.ProtocolTuziCompatible, domain.ProtocolGeminiNative, domain.ProtocolAnthropicNative, domain.ProtocolAsyncMedia:
	default:
		return ErrInvalidProtocol
	}
	parsed, err := url.Parse(rawBaseURL)
	if err != nil || parsed.Host == "" {
		return ErrInvalidBaseURL
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ErrInvalidBaseURL
	}
	return nil
}

func validateProxyURL(rawProxyURL string) error {
	if rawProxyURL == "" {
		return nil
	}
	parsed, err := url.Parse(rawProxyURL)
	if err != nil || parsed.Host == "" {
		return ErrInvalidProxyURL
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" && parsed.Scheme != "socks5" {
		return ErrInvalidProxyURL
	}
	return nil
}

func validateStatus(status domain.Status) error {
	switch status {
	case domain.StatusPending, domain.StatusActive, domain.StatusDisabled, domain.StatusUnhealthy:
		return nil
	default:
		return fmt.Errorf("invalid status %q", status)
	}
}

func createAudit(ctx context.Context, tx *gorm.DB, actor, action, entityType string, entityID uint64, requestID string, before, after any) error {
	audit := domain.AuditLog{
		Actor:      actorOrSystem(actor),
		Action:     action,
		EntityType: entityType,
		EntityID:   fmt.Sprintf("%d", entityID),
		RequestID:  requestID,
		BeforeDiff: auditJSON(before),
		AfterDiff:  auditJSON(after),
		CreatedAt:  time.Now(),
	}
	return tx.WithContext(ctx).Create(&audit).Error
}

func auditJSON(value any) datatypes.JSONMap {
	if value == nil {
		return datatypes.JSONMap{}
	}
	if m, ok := value.(map[string]any); ok {
		return datatypes.JSONMap(security.RedactMap(m))
	}
	return datatypes.JSONMap{"value": value}
}

func safeKeyAudit(key *domain.ProviderKey) map[string]any {
	return map[string]any{
		"id":              key.ID,
		"provider_id":     key.ProviderID,
		"name":            key.Name,
		"owner":           key.Owner,
		"status":          key.Status,
		"health_status":   key.HealthStatus,
		"key_display":     security.RedactedDisplay(key.KeyPrefix, key.KeySuffix),
		"labels":          map[string]any(key.Labels),
		"last_check":      key.LastCheckStatus,
		"last_checked_at": key.LastCheckedAt,
	}
}

func actorOrSystem(actor string) string {
	if actor == "" {
		return "system"
	}
	return actor
}
