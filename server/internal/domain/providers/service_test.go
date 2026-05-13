package providers

import (
	"context"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"model-test-platform/server/internal/domain"
	"model-test-platform/server/internal/security"
)

type fakeKeyCheckEnqueuer struct {
	called        bool
	providerID    uint64
	providerKeyID uint64
	err           error
}

func (f *fakeKeyCheckEnqueuer) EnqueueKeyCheck(_ context.Context, providerID uint64, providerKeyID uint64) error {
	f.called = true
	f.providerID = providerID
	f.providerKeyID = providerKeyID
	return f.err
}

func TestAddRotateDisableAndDeleteKeyEncryptsAndAudits(t *testing.T) {
	db := newProvidersTestDB(t)
	cipher := newProvidersCipher(t)
	enqueuer := &fakeKeyCheckEnqueuer{}
	service := NewService(db, cipher, enqueuer)

	provider, err := service.CreateProvider(context.Background(), CreateProviderInput{
		Name:        "new-api",
		DisplayName: "New API",
		Protocol:    domain.ProtocolNewAPICompatible,
		BaseURL:     "https://gateway.example.test/v1",
		Actor:       "tester",
		RequestID:   "req-provider",
	})
	if err != nil {
		t.Fatalf("CreateProvider returned error: %v", err)
	}
	key, err := service.AddKey(context.Background(), AddKeyInput{
		ProviderID: provider.ID,
		Name:       "primary",
		Secret:     "sk-test-secret123456",
		Owner:      "ops",
		Actor:      "tester",
		RequestID:  "req-key",
	})
	if err != nil {
		t.Fatalf("AddKey returned error: %v", err)
	}
	if !enqueuer.called || enqueuer.providerID != provider.ID || enqueuer.providerKeyID != key.ID {
		t.Fatalf("enqueuer = %#v, want key check queued", enqueuer)
	}
	if string(key.KeyCiphertext) == "sk-test-secret123456" || key.KeyPrefix == "" || key.KeySuffix == "" {
		t.Fatalf("key secret storage leaked or missing display parts: %#v", key)
	}
	plain, err := service.DecryptKey(context.Background(), key)
	if err != nil || plain != "sk-test-secret123456" {
		t.Fatalf("DecryptKey = %q/%v, want original secret", plain, err)
	}

	if err := service.RotateKey(context.Background(), key.ID, "sk-rotated-secret123456", "tester", "req-rotate"); err != nil {
		t.Fatalf("RotateKey returned error: %v", err)
	}
	var rotated domain.ProviderKey
	if err := db.First(&rotated, key.ID).Error; err != nil {
		t.Fatalf("load rotated key: %v", err)
	}
	if rotated.KeyFingerprint == key.KeyFingerprint || rotated.LastCheckStatus != "" {
		t.Fatalf("rotated key = %#v, want new fingerprint and cleared health cache", rotated)
	}
	if err := service.DisableKey(context.Background(), key.ID, "tester", "req-disable"); err != nil {
		t.Fatalf("DisableKey returned error: %v", err)
	}
	if err := db.First(&rotated, key.ID).Error; err != nil {
		t.Fatalf("reload disabled key: %v", err)
	}
	if rotated.Status != domain.StatusDisabled {
		t.Fatalf("status = %s, want disabled", rotated.Status)
	}
	updatedName := "primary-updated"
	updatedOwner := "platform"
	if _, err := service.UpdateKey(context.Background(), UpdateKeyInput{
		ID:     key.ID,
		Name:   &updatedName,
		Owner:  &updatedOwner,
		Labels: map[string]any{"tier": "prod"},
		Actor:  "tester",
	}); err != nil {
		t.Fatalf("UpdateKey returned error: %v", err)
	}
	if err := db.First(&rotated, key.ID).Error; err != nil {
		t.Fatalf("reload updated key: %v", err)
	}
	if rotated.Name != updatedName || rotated.Owner != updatedOwner || rotated.Labels["tier"] != "prod" {
		t.Fatalf("updated key = %#v, want updated metadata", rotated)
	}
	availability := domain.KeyModelAvailability{
		ProviderID:      provider.ID,
		ProviderKeyID:   key.ID,
		ModelID:         1,
		ExternalModelID: "gpt-test",
		Available:       true,
		Status:          domain.ProbePassed,
	}
	if err := db.Create(&availability).Error; err != nil {
		t.Fatalf("create key availability: %v", err)
	}
	if err := service.DeleteKey(context.Background(), key.ID, "tester", "req-delete"); err != nil {
		t.Fatalf("DeleteKey returned error: %v", err)
	}
	if err := db.Unscoped().First(&rotated, key.ID).Error; err != nil {
		t.Fatalf("reload deleted key: %v", err)
	}
	if rotated.Status != domain.StatusDeleted || rotated.DeletedAt == nil {
		t.Fatalf("deleted key = status %s deleted_at %v, want deleted", rotated.Status, rotated.DeletedAt)
	}
	var deletedAvailability domain.KeyModelAvailability
	if err := db.Unscoped().First(&deletedAvailability, availability.ID).Error; err != nil {
		t.Fatalf("reload deleted availability: %v", err)
	}
	if deletedAvailability.DeletedAt == nil {
		t.Fatalf("deleted availability has nil deleted_at")
	}
	var audits int64
	if err := db.Model(&domain.AuditLog{}).Count(&audits).Error; err != nil {
		t.Fatalf("count audits: %v", err)
	}
	if audits < 5 {
		t.Fatalf("audits = %d, want provider/key create rotate disable delete", audits)
	}
	if _, err := service.TriggerKeyCheck(context.Background(), key.ID); err == nil {
		t.Fatal("TriggerKeyCheck on deleted key returned nil error, want not found")
	}
}

func TestTriggerKeyCheckMarksQueued(t *testing.T) {
	db := newProvidersTestDB(t)
	cipher := newProvidersCipher(t)
	enqueuer := &fakeKeyCheckEnqueuer{}
	service := NewService(db, cipher, enqueuer)
	provider, err := service.CreateProvider(context.Background(), CreateProviderInput{Name: "p", DisplayName: "P", Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.example.test/v1"})
	if err != nil {
		t.Fatalf("CreateProvider returned error: %v", err)
	}
	key, err := service.AddKey(context.Background(), AddKeyInput{ProviderID: provider.ID, Name: "k", Secret: "sk-test-secret123456"})
	if err != nil {
		t.Fatalf("AddKey returned error: %v", err)
	}
	enqueuer.called = false

	queued, err := service.TriggerKeyCheck(context.Background(), key.ID)
	if err != nil {
		t.Fatalf("TriggerKeyCheck returned error: %v", err)
	}
	if queued.LastCheckStatus != "queued" || queued.LastCheckedAt == nil || !enqueuer.called {
		t.Fatalf("queued key = %#v enqueuer %#v, want queued and enqueued", queued, enqueuer)
	}
}

func TestAddKeyReturnsQueueError(t *testing.T) {
	db := newProvidersTestDB(t)
	cipher := newProvidersCipher(t)
	enqueuer := &fakeKeyCheckEnqueuer{err: context.Canceled}
	service := NewService(db, cipher, enqueuer)
	provider, err := service.CreateProvider(context.Background(), CreateProviderInput{Name: "p", DisplayName: "P", Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.example.test/v1"})
	if err != nil {
		t.Fatalf("CreateProvider returned error: %v", err)
	}
	if _, err := service.AddKey(context.Background(), AddKeyInput{ProviderID: provider.ID, Name: "k", Secret: "sk-test-secret123456"}); err == nil {
		t.Fatal("AddKey returned nil error, want enqueue error")
	}
}

func newProvidersTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&domain.Provider{},
		&domain.ProviderKey{},
		&domain.Model{},
		&domain.ModelCapability{},
		&domain.KeyModelAvailability{},
		&domain.ModelPricing{},
		&domain.AuditLog{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

func newProvidersCipher(t *testing.T) *security.SecretCipher {
	t.Helper()
	cipher, err := security.NewSecretCipherFromString("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	return cipher
}
