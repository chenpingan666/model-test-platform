package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"model-test-platform/server/internal/adapters"
	"model-test-platform/server/internal/domain"
)

type fakeCatalogAdapter struct {
	models []adapters.ListedModel
	err    error
}

func (f fakeCatalogAdapter) ID() string { return "fake-catalog" }
func (f fakeCatalogAdapter) Protocols() []domain.ProtocolType {
	return []domain.ProtocolType{domain.ProtocolOpenAICompatible}
}
func (f fakeCatalogAdapter) Capabilities() []domain.Capability {
	return []domain.Capability{domain.CapabilityChat, domain.CapabilityChatStream}
}
func (f fakeCatalogAdapter) CheckKey(context.Context, adapters.KeyCheckRequest) (adapters.KeyCheckResult, error) {
	return adapters.KeyCheckResult{}, nil
}
func (f fakeCatalogAdapter) ListModels(context.Context, adapters.ListModelsRequest) (adapters.ListModelsResult, error) {
	if f.err != nil {
		return adapters.ListModelsResult{}, f.err
	}
	return adapters.ListModelsResult{Models: f.models}, nil
}
func (f fakeCatalogAdapter) Probe(context.Context, adapters.ProbeRequest) (adapters.ProbeResult, error) {
	return adapters.ProbeResult{}, nil
}

type fakeCatalogSecrets struct{}

func (fakeCatalogSecrets) ResolveProviderKey(context.Context, uint64) (string, error) {
	return "sk-test", nil
}

func TestDiscoverModelsUpsertsModelsAvailabilityCapabilitiesAndStalesMissing(t *testing.T) {
	db := newCatalogTestDB(t)
	provider, key := seedCatalogProviderKey(t, db)
	registry, err := adapters.NewRegistry(fakeCatalogAdapter{models: []adapters.ListedModel{
		{ExternalID: "gpt-4o-mini", DisplayName: "GPT 4o mini", Owner: "openai"},
		{ExternalID: "text-embedding-3-large", DisplayName: "Embeddings", Owner: "openai"},
	}})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	service := NewService(db, registry, fakeCatalogSecrets{})
	now := time.Date(2026, 5, 9, 10, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }

	run, err := service.DiscoverModels(context.Background(), DiscoverInput{ProviderID: provider.ID, ProviderKeyID: &key.ID})
	if err != nil {
		t.Fatalf("DiscoverModels returned error: %v", err)
	}
	if run.Status != "success" || run.DiscoveredCount != 2 || run.AddedCount != 2 {
		t.Fatalf("run = %#v, want success discovered/added 2", run)
	}
	var models []domain.Model
	if err := db.Order("external_id asc").Find(&models).Error; err != nil {
		t.Fatalf("list models: %v", err)
	}
	if len(models) != 2 || models[0].ExternalID != "gpt-4o-mini" || models[1].ExternalID != "text-embedding-3-large" {
		t.Fatalf("models = %#v, want discovered models", models)
	}
	var availability int64
	if err := db.Model(&domain.KeyModelAvailability{}).Where("provider_key_id = ? AND available = ?", key.ID, true).Count(&availability).Error; err != nil {
		t.Fatalf("count availability: %v", err)
	}
	if availability != 2 {
		t.Fatalf("availability = %d, want 2", availability)
	}
	var vision domain.ModelCapability
	if err := db.Joins("JOIN models ON models.id = model_capabilities.model_id").
		Where("models.external_id = ? AND model_capabilities.capability = ?", "gpt-4o-mini", domain.CapabilityVision).
		First(&vision).Error; err != nil {
		t.Fatalf("load vision capability: %v", err)
	}
	if vision.Source != domain.CapabilitySourceHeuristic {
		t.Fatalf("vision source = %s, want heuristic", vision.Source)
	}
	var chat domain.ModelCapability
	if err := db.Joins("JOIN models ON models.id = model_capabilities.model_id").
		Where("models.external_id = ? AND model_capabilities.capability = ?", "gpt-4o-mini", domain.CapabilityChat).
		First(&chat).Error; err != nil {
		t.Fatalf("load chat capability: %v", err)
	}
	if chat.Source != domain.CapabilitySourceDeclared {
		t.Fatalf("chat source = %s, want declared", chat.Source)
	}

	registry, err = adapters.NewRegistry(fakeCatalogAdapter{models: []adapters.ListedModel{{ExternalID: "gpt-4o-mini"}}})
	if err != nil {
		t.Fatalf("registry 2: %v", err)
	}
	service.adapters = registry
	run, err = service.DiscoverModels(context.Background(), DiscoverInput{ProviderID: provider.ID, ProviderKeyID: &key.ID})
	if err != nil {
		t.Fatalf("DiscoverModels second run returned error: %v", err)
	}
	if run.StaleCount != 1 {
		t.Fatalf("second run stale = %d, want 1", run.StaleCount)
	}
	var stale domain.Model
	if err := db.Where("external_id = ?", "text-embedding-3-large").First(&stale).Error; err != nil {
		t.Fatalf("load stale model: %v", err)
	}
	if stale.Status != domain.StatusPending || stale.StaleAt == nil {
		t.Fatalf("stale model = %#v, want pending with stale_at", stale)
	}
}

func TestCapabilityMatrixFiltersAndCountsKeyAvailability(t *testing.T) {
	db := newCatalogTestDB(t)
	provider, key := seedCatalogProviderKey(t, db)
	registry, err := adapters.NewRegistry(fakeCatalogAdapter{models: []adapters.ListedModel{{ExternalID: "gpt-4o-mini"}}})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	service := NewService(db, registry, fakeCatalogSecrets{})
	if _, err := service.DiscoverModels(context.Background(), DiscoverInput{ProviderID: provider.ID, ProviderKeyID: &key.ID}); err != nil {
		t.Fatalf("DiscoverModels returned error: %v", err)
	}
	capability := domain.CapabilityChat
	rows, err := service.CapabilityMatrix(context.Background(), MatrixQuery{Capability: &capability})
	if err != nil {
		t.Fatalf("CapabilityMatrix returned error: %v", err)
	}
	if len(rows) != 1 || rows[0].Capability != domain.CapabilityChat || rows[0].KeyAvailable != 1 {
		t.Fatalf("rows = %#v, want one chat row with key availability", rows)
	}
	confidence := string(domain.CapabilitySourceDeclared)
	rows, err = service.CapabilityMatrix(context.Background(), MatrixQuery{ProviderKeyID: &key.ID, Confidence: &confidence})
	if err != nil {
		t.Fatalf("CapabilityMatrix scoped by key/confidence returned error: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("rows = 0, want key-scoped heuristic capability rows")
	}
	for _, row := range rows {
		if row.Confidence != confidence || row.KeyAvailable != 1 {
			t.Fatalf("row = %#v, want heuristic confidence and scoped key availability", row)
		}
	}
}

func TestCapabilityMatrixReportsUnknownKeys(t *testing.T) {
	db := newCatalogTestDB(t)
	provider, key := seedCatalogProviderKey(t, db)
	otherKey := domain.ProviderKey{
		ProviderID:      provider.ID,
		Name:            "unknown-key",
		KeyCiphertext:   []byte("cipher"),
		KeyNonce:        []byte("nonce"),
		KeyFingerprint:  "fingerprint-unknown-" + strings.NewReplacer("/", "-", " ", "-").Replace(t.Name()),
		Status:          domain.StatusActive,
		HealthStatus:    domain.HealthUnknown,
		LastCheckStatus: "",
	}
	if err := db.Create(&otherKey).Error; err != nil {
		t.Fatalf("seed second key: %v", err)
	}
	registry, err := adapters.NewRegistry(fakeCatalogAdapter{models: []adapters.ListedModel{{ExternalID: "gpt-4o-mini"}}})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	service := NewService(db, registry, fakeCatalogSecrets{})
	if _, err := service.DiscoverModels(context.Background(), DiscoverInput{ProviderID: provider.ID, ProviderKeyID: &key.ID}); err != nil {
		t.Fatalf("DiscoverModels returned error: %v", err)
	}
	capability := domain.CapabilityChat
	rows, err := service.CapabilityMatrix(context.Background(), MatrixQuery{Capability: &capability})
	if err != nil {
		t.Fatalf("CapabilityMatrix returned error: %v", err)
	}
	if len(rows) != 1 || rows[0].KeyAvailable != 1 || rows[0].KeyUnknown != 1 {
		t.Fatalf("rows = %#v, want one available and one unknown key", rows)
	}
}

func TestDiscoverModelsRecordsFailure(t *testing.T) {
	db := newCatalogTestDB(t)
	provider, key := seedCatalogProviderKey(t, db)
	registry, err := adapters.NewRegistry(fakeCatalogAdapter{err: errors.New("upstream unavailable")})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	service := NewService(db, registry, fakeCatalogSecrets{})
	run, err := service.DiscoverModels(context.Background(), DiscoverInput{ProviderID: provider.ID, ProviderKeyID: &key.ID})
	if err == nil {
		t.Fatal("DiscoverModels error = nil, want failure")
	}
	if run == nil || run.Status != "failed" || run.ErrorMessage == "" {
		t.Fatalf("run = %#v err = %v, want failed run with message", run, err)
	}
}

func TestCreateManualModelStoresMetadataPricingAndManualCapabilities(t *testing.T) {
	db := newCatalogTestDB(t)
	provider, _ := seedCatalogProviderKey(t, db)
	service := NewService(db, nil, nil)
	now := time.Date(2026, 5, 9, 12, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }
	contextWindow := 128000
	inputPrice := 0.000001
	outputPrice := 0.000002

	model, err := service.CreateManualModel(context.Background(), CreateManualModelInput{
		ProviderID:      provider.ID,
		ExternalID:      "manual-vision-pro",
		DisplayName:     "Manual Vision Pro",
		Owner:           "ops",
		ContextWindow:   &contextWindow,
		Modalities:      []string{"Image", "text", "image"},
		Metadata:        map[string]any{"tier": "beta"},
		Capabilities:    []domain.Capability{domain.CapabilityVision, domain.CapabilityChat},
		AdapterOverride: "openai-compatible",
		Pricing: &ManualPricingInput{
			Currency:             "USD",
			InputTokenUnitPrice:  &inputPrice,
			OutputTokenUnitPrice: &outputPrice,
			Details:              map[string]any{"source": "operator"},
		},
	})
	if err != nil {
		t.Fatalf("CreateManualModel returned error: %v", err)
	}
	if model.DiscoverySource != "manual" || model.Status != domain.StatusActive || model.DiscoveredAt == nil || model.LastSeenAt == nil {
		t.Fatalf("model = %#v, want active manual model with timestamps", model)
	}

	var stored domain.Model
	if err := db.First(&stored, model.ID).Error; err != nil {
		t.Fatalf("load manual model: %v", err)
	}
	if stored.ExternalID != "manual-vision-pro" || stored.DisplayName != "Manual Vision Pro" || stored.Owner != "ops" || stored.AdapterOverride != "openai-compatible" {
		t.Fatalf("stored model = %#v, want manual model fields", stored)
	}
	if stored.Metadata["definition_source"] != "manual" || stored.Metadata["tier"] != "beta" || fmt.Sprint(stored.Metadata["context_window"]) != "128000" {
		t.Fatalf("metadata = %#v, want manual source, tier, context window", stored.Metadata)
	}
	if !metadataHasModality(stored.Metadata, "image") || !metadataHasModality(stored.Metadata, "text") {
		t.Fatalf("modalities = %#v, want image and text", stored.Metadata["modalities"])
	}

	var caps []domain.ModelCapability
	if err := db.Where("model_id = ?", model.ID).Order("capability asc").Find(&caps).Error; err != nil {
		t.Fatalf("load capabilities: %v", err)
	}
	if len(caps) != 2 {
		t.Fatalf("capabilities = %#v, want 2 manual capability records", caps)
	}
	for _, cap := range caps {
		if cap.Source != domain.CapabilitySourceManual || cap.Confidence != string(domain.CapabilitySourceManual) || cap.ProbeStatus != domain.ProbeUnknown {
			t.Fatalf("capability = %#v, want manual unknown", cap)
		}
	}

	var pricing domain.ModelPricing
	if err := db.Where("model_id = ?", model.ID).First(&pricing).Error; err != nil {
		t.Fatalf("load pricing: %v", err)
	}
	if pricing.ProviderID != provider.ID || pricing.Currency != "USD" || pricing.InputTokenUnitPrice == nil || *pricing.InputTokenUnitPrice != inputPrice || pricing.OutputTokenUnitPrice == nil || *pricing.OutputTokenUnitPrice != outputPrice {
		t.Fatalf("pricing = %#v, want manual token prices", pricing)
	}
	if pricing.EffectiveFrom == nil || !pricing.EffectiveFrom.Equal(now) || pricing.Details["source"] != "operator" {
		t.Fatalf("pricing effective/details = %v/%#v, want now and source", pricing.EffectiveFrom, pricing.Details)
	}
}

func TestUpdateManualModelReactivatesAndUpsertsPricingAndCapability(t *testing.T) {
	db := newCatalogTestDB(t)
	provider, _ := seedCatalogProviderKey(t, db)
	service := NewService(db, nil, nil)
	initialContextWindow := 4096
	model, err := service.CreateManualModel(context.Background(), CreateManualModelInput{
		ProviderID:    provider.ID,
		ExternalID:    "manual-chat",
		ContextWindow: &initialContextWindow,
		Capabilities:  []domain.Capability{domain.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("CreateManualModel returned error: %v", err)
	}
	staleAt := time.Date(2026, 5, 9, 11, 0, 0, 0, time.UTC)
	if err := db.Model(&domain.Model{}).Where("id = ?", model.ID).Updates(map[string]any{
		"status":   domain.StatusPending,
		"stale_at": &staleAt,
	}).Error; err != nil {
		t.Fatalf("mark model stale: %v", err)
	}

	renamed := "manual-chat-v2"
	displayName := "Manual Chat V2"
	owner := "platform"
	contextWindow := 8192
	outputPrice := 0.000003
	updated, err := service.UpdateManualModel(context.Background(), UpdateManualModelInput{
		ID:            model.ID,
		ExternalID:    &renamed,
		DisplayName:   &displayName,
		Owner:         &owner,
		ContextWindow: &contextWindow,
		Metadata:      map[string]any{"quality": "gold"},
		Capabilities:  []domain.Capability{domain.CapabilityChatStream},
		Pricing:       &ManualPricingInput{OutputTokenUnitPrice: &outputPrice},
	})
	if err != nil {
		t.Fatalf("UpdateManualModel returned error: %v", err)
	}
	if updated.ExternalID != renamed || updated.DisplayName != displayName || updated.Owner != owner || updated.DiscoverySource != "manual" || updated.Status != domain.StatusPending || updated.StaleAt != nil {
		t.Fatalf("updated model = %#v, want renamed manual model with stale cleared", updated)
	}
	if fmt.Sprint(updated.Metadata["context_window"]) != "8192" || updated.Metadata["quality"] != "gold" {
		t.Fatalf("updated metadata = %#v, want context window and quality", updated.Metadata)
	}

	var stream domain.ModelCapability
	if err := db.Where("model_id = ? AND capability = ?", model.ID, domain.CapabilityChatStream).First(&stream).Error; err != nil {
		t.Fatalf("load stream capability: %v", err)
	}
	if stream.Source != domain.CapabilitySourceManual || stream.Details["reason"] != "manual_definition" {
		t.Fatalf("stream capability = %#v, want manual definition", stream)
	}
	var pricing domain.ModelPricing
	if err := db.Where("model_id = ?", model.ID).First(&pricing).Error; err != nil {
		t.Fatalf("load pricing: %v", err)
	}
	if pricing.Currency != "USD" || pricing.OutputTokenUnitPrice == nil || *pricing.OutputTokenUnitPrice != outputPrice {
		t.Fatalf("pricing = %#v, want default USD output price", pricing)
	}
}

func newCatalogTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&domain.Provider{}, &domain.ProviderKey{}, &domain.Model{}, &domain.DiscoveryRun{}, &domain.ModelCapability{}, &domain.KeyModelAvailability{}, &domain.ModelPricing{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

func seedCatalogProviderKey(t *testing.T, db *gorm.DB) (domain.Provider, domain.ProviderKey) {
	t.Helper()
	provider := domain.Provider{
		Name:          "provider-" + strings.NewReplacer("/", "-", " ", "-").Replace(t.Name()),
		DisplayName:   "Provider",
		Protocol:      domain.ProtocolOpenAICompatible,
		BaseURL:       "https://api.example.test/v1",
		TimeoutMillis: 30000,
		Status:        domain.StatusActive,
		HealthStatus:  domain.HealthHealthy,
	}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{
		ProviderID:     provider.ID,
		Name:           "key",
		KeyCiphertext:  []byte("cipher"),
		KeyNonce:       []byte("nonce"),
		KeyFingerprint: "fingerprint-" + strings.NewReplacer("/", "-", " ", "-").Replace(t.Name()),
		Status:         domain.StatusActive,
		HealthStatus:   domain.HealthHealthy,
	}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	return provider, key
}

func metadataHasModality(metadata map[string]any, want string) bool {
	switch values := metadata["modalities"].(type) {
	case []string:
		for _, value := range values {
			if value == want {
				return true
			}
		}
	case []any:
		for _, value := range values {
			if value == want {
				return true
			}
		}
	}
	return false
}
