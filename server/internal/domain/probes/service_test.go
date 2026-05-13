package probes

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"model-test-platform/server/internal/adapters"
	"model-test-platform/server/internal/domain"
)

type fakeProbeAdapter struct {
	result adapters.ProbeResult
	err    error
}

func (fakeProbeAdapter) ID() string { return "fake-probe" }
func (fakeProbeAdapter) Protocols() []domain.ProtocolType {
	return []domain.ProtocolType{domain.ProtocolOpenAICompatible}
}
func (fakeProbeAdapter) Capabilities() []domain.Capability {
	return []domain.Capability{domain.CapabilityChat, domain.CapabilityVision}
}
func (fakeProbeAdapter) CheckKey(context.Context, adapters.KeyCheckRequest) (adapters.KeyCheckResult, error) {
	return adapters.KeyCheckResult{}, nil
}
func (fakeProbeAdapter) ListModels(context.Context, adapters.ListModelsRequest) (adapters.ListModelsResult, error) {
	return adapters.ListModelsResult{}, nil
}
func (f fakeProbeAdapter) Probe(context.Context, adapters.ProbeRequest) (adapters.ProbeResult, error) {
	return f.result, f.err
}

type fakeProbeSecrets struct{}

func (fakeProbeSecrets) ResolveProviderKey(context.Context, uint64) (string, error) {
	return "sk-test", nil
}

func TestTriggerProbeMarksCapabilityPassedAndAvailability(t *testing.T) {
	db := newProbeTestDB(t)
	provider, key, model := seedProbeTarget(t, db)
	registry, err := adapters.NewRegistry(fakeProbeAdapter{result: adapters.ProbeResult{Supported: true, Status: domain.ProbePassed, RawEvidence: map[string]any{"ok": true}}})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	service := NewService(db, registry, fakeProbeSecrets{})
	result, err := service.Trigger(context.Background(), TriggerInput{ModelID: model.ID, ProviderKeyID: &key.ID, Capability: domain.CapabilityChat, Actor: "tester"})
	if err != nil {
		t.Fatalf("Trigger returned error: %v", err)
	}
	if result.Provider.ID != provider.ID || result.Capability.ProbeStatus != domain.ProbePassed || result.Capability.Source != domain.CapabilitySourceProbed {
		t.Fatalf("result capability = %#v provider=%d want probed/passed", result.Capability, result.Provider.ID)
	}
	if !result.Availability.Available || result.Availability.Status != domain.ProbePassed {
		t.Fatalf("availability = %#v, want available/passed", result.Availability)
	}
	var histories int64
	if err := db.Model(&domain.CapabilityHistory{}).Count(&histories).Error; err != nil {
		t.Fatalf("count history: %v", err)
	}
	if histories != 0 {
		t.Fatalf("histories = %d, want 0 for first record", histories)
	}
}

func TestTriggerProbePreservesModelCapabilityWhenKeyCannotAccessModel(t *testing.T) {
	db := newProbeTestDB(t)
	_, key, model := seedProbeTarget(t, db)
	existing := domain.ModelCapability{ProviderID: model.ProviderID, ModelID: model.ID, Capability: domain.CapabilityVision, Source: domain.CapabilitySourceHeuristic, Confidence: "heuristic", ProbeStatus: domain.ProbeUnknown}
	if err := db.Create(&existing).Error; err != nil {
		t.Fatalf("seed capability: %v", err)
	}
	registry, err := adapters.NewRegistry(fakeProbeAdapter{
		result: adapters.ProbeResult{Supported: false, Status: domain.ProbeFailed, ErrorClass: domain.ErrorModelUnavailable, Message: "model unavailable"},
		err:    errors.New("model unavailable"),
	})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	service := NewService(db, registry, fakeProbeSecrets{})
	result, err := service.Trigger(context.Background(), TriggerInput{ModelID: model.ID, ProviderKeyID: &key.ID, Capability: domain.CapabilityVision, Actor: "tester"})
	if err != nil {
		t.Fatalf("Trigger returned error: %v", err)
	}
	if result.Capability.ProbeStatus != domain.ProbeUnknown || result.Capability.Source != domain.CapabilitySourceHeuristic {
		t.Fatalf("capability = %#v, want preserved heuristic/unknown", result.Capability)
	}
	if result.Availability.Available || result.Availability.Status != domain.ProbeFailed || result.Availability.ErrorClass == nil || *result.Availability.ErrorClass != domain.ErrorModelUnavailable {
		t.Fatalf("availability = %#v, want unavailable MODEL_UNAVAILABLE", result.Availability)
	}
	var history domain.CapabilityHistory
	if err := db.First(&history).Error; err != nil {
		t.Fatalf("load history: %v", err)
	}
	if history.NewStatus != domain.ProbeUnknown {
		t.Fatalf("history new status = %s, want unknown", history.NewStatus)
	}
}

func newProbeTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&domain.Provider{}, &domain.ProviderKey{}, &domain.Model{}, &domain.ModelCapability{}, &domain.CapabilityHistory{}, &domain.KeyModelAvailability{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

func seedProbeTarget(t *testing.T, db *gorm.DB) (domain.Provider, domain.ProviderKey, domain.Model) {
	t.Helper()
	suffix := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
	provider := domain.Provider{Name: "probe-provider-" + suffix, DisplayName: "Probe Provider", Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.example.test/v1", TimeoutMillis: 30000, Status: domain.StatusActive, HealthStatus: domain.HealthHealthy}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{ProviderID: provider.ID, Name: "key", KeyCiphertext: []byte("cipher"), KeyNonce: []byte("nonce"), KeyFingerprint: "fp-" + suffix, Status: domain.StatusActive, HealthStatus: domain.HealthHealthy}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	model := domain.Model{ProviderID: provider.ID, ExternalID: "gpt-4o-mini", DisplayName: "GPT", Status: domain.StatusActive}
	if err := db.Create(&model).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	return provider, key, model
}
