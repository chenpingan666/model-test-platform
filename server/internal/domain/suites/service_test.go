package suites

import (
	"bytes"
	"context"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"model-test-platform/server/internal/artifacts"
	"model-test-platform/server/internal/domain"
)

type fakeArtifactStore struct {
	puts []artifacts.PutRequest
}

func (f *fakeArtifactStore) Put(_ context.Context, req artifacts.PutRequest) (artifacts.PutResult, error) {
	f.puts = append(f.puts, req)
	body := req.Body
	if body == nil {
		body = bytes.NewReader(nil)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return artifacts.PutResult{}, err
	}
	return artifacts.PutResult{
		ObjectURI: "memory://" + req.Key,
		SizeBytes: int64(len(data)),
		Checksum:  "checksum-" + req.Key,
	}, nil
}

func (f *fakeArtifactStore) Get(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(nil)), nil
}

func TestFixtureStorageCreatesArtifactMetadata(t *testing.T) {
	db := newSuitesTestDB(t)
	store := &fakeArtifactStore{}
	service := NewService(db, store)
	service.now = fixedSuiteNow

	fixture, err := service.CreateFixture(context.Background(), CreateFixtureInput{
		Name:        "cat image",
		Kind:        FixtureKindImage,
		Body:        strings.NewReader("image-bytes"),
		ContentType: "image/png",
		Metadata:    map[string]any{"role": "prompt"},
	})
	if err != nil {
		t.Fatalf("CreateFixture returned error: %v", err)
	}
	if fixture.ArtifactID == nil {
		t.Fatal("fixture artifact id is nil, want stored artifact")
	}
	if fixture.Checksum == "" {
		t.Fatal("fixture checksum is empty")
	}
	if len(store.puts) != 1 {
		t.Fatalf("artifact puts = %d, want 1", len(store.puts))
	}
	var artifact domain.Artifact
	if err := db.First(&artifact, *fixture.ArtifactID).Error; err != nil {
		t.Fatalf("load artifact: %v", err)
	}
	if artifact.Kind != domain.ArtifactImage || artifact.ObjectURI == "" || artifact.MimeType != "image/png" || artifact.SizeBytes != int64(len("image-bytes")) {
		t.Fatalf("artifact = %#v, want image artifact metadata", artifact)
	}

	nextName := "updated image"
	updated, err := service.UpdateFixture(context.Background(), fixture.ID, UpdateFixtureInput{Name: &nextName})
	if err != nil {
		t.Fatalf("UpdateFixture returned error: %v", err)
	}
	if updated.Name != nextName || updated.ArtifactID == nil || *updated.ArtifactID != *fixture.ArtifactID {
		t.Fatalf("updated fixture = %#v, want renamed fixture preserving artifact", updated)
	}
}

func TestTestCaseCRUDCreatesImmutableVersionsAndValidatesAssertions(t *testing.T) {
	db := newSuitesTestDB(t)
	service := NewService(db, nil)
	service.now = fixedSuiteNow
	fixture := seedFixture(t, db, FixtureKindText)

	record, err := service.CreateTestCase(context.Background(), CreateTestCaseInput{
		Name:            "chat smoke",
		Capability:      domain.CapabilityChat,
		RequestTemplate: map[string]any{"messages": []any{map[string]any{"role": "user", "content": "{{fixture.prompt}}"}}},
		FixtureRefs:     map[string]any{"fixtures": []uint64{fixture.ID}},
		Assertions: []AssertionInput{
			{Kind: "contains", Path: "content", Expected: "pong"},
			{Kind: "regex", Path: "content", Expected: "p.ng"},
		},
		Tags:       map[string]any{"smoke": true},
		CostWeight: 2,
		CreatedBy:  "tester",
	})
	if err != nil {
		t.Fatalf("CreateTestCase returned error: %v", err)
	}
	if record.Case.CurrentVersionID == nil || *record.Case.CurrentVersionID != record.Version.ID {
		t.Fatalf("case current version = %v, want %d", record.Case.CurrentVersionID, record.Version.ID)
	}
	if record.Version.Version != 1 || record.Version.CostWeight != 2 || len(record.Assertions) != 2 {
		t.Fatalf("record = %#v, want version 1 with assertions", record)
	}

	if _, err := service.CreateTestCase(context.Background(), CreateTestCaseInput{
		Name:       "bad regex",
		Capability: domain.CapabilityChat,
		Assertions: []AssertionInput{
			{Kind: "regex", Path: "content", Expected: "["},
		},
	}); err == nil {
		t.Fatal("CreateTestCase accepted invalid regex, want validation error")
	}

	nextTemplate := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "new"}}}
	updated, err := service.UpdateTestCase(context.Background(), UpdateTestCaseInput{
		ID:                 record.Case.ID,
		RequestTemplate:    nextTemplate,
		RequestTemplateSet: true,
		Assertions: []AssertionInput{
			{Kind: "contains", Path: "content", Expected: "new"},
		},
		AssertionsSet: true,
		CreatedBy:     "tester",
	})
	if err != nil {
		t.Fatalf("UpdateTestCase returned error: %v", err)
	}
	if updated.Version.Version != 2 || updated.Case.CurrentVersionID == nil || *updated.Case.CurrentVersionID != updated.Version.ID {
		t.Fatalf("updated = %#v, want current version 2", updated)
	}
	var versions int64
	if err := db.Model(&domain.TestCaseVersion{}).Where("test_case_id = ?", record.Case.ID).Count(&versions).Error; err != nil {
		t.Fatalf("count versions: %v", err)
	}
	if versions != 2 {
		t.Fatalf("versions = %d, want 2", versions)
	}
}

func TestSuiteCRUDVersionsFollowLatestCaseVersions(t *testing.T) {
	db := newSuitesTestDB(t)
	service := NewService(db, nil)
	service.now = fixedSuiteNow
	first := seedTestCaseRecord(t, service, "chat smoke", domain.CapabilityChat)
	second := seedTestCaseRecord(t, service, "vision smoke", domain.CapabilityVision)

	suite, err := service.CreateSuite(context.Background(), CreateSuiteInput{
		Name: "smoke",
		Cases: []SuiteCaseInput{
			{TestCaseID: first.Case.ID},
			{TestCaseID: second.Case.ID},
		},
		TargetSelectors: map[string]any{"provider_ids": []uint64{1}},
		CreatedBy:       "tester",
	})
	if err != nil {
		t.Fatalf("CreateSuite returned error: %v", err)
	}
	if suite.Suite.CurrentVersionID == nil || suite.Version.Version != 1 || len(suite.Cases) != 2 {
		t.Fatalf("suite = %#v, want version 1 with 2 cases", suite)
	}
	if suite.Cases[0].TestCaseVersionID != first.Version.ID {
		t.Fatalf("suite case version = %d, want initial current version %d", suite.Cases[0].TestCaseVersionID, first.Version.ID)
	}
	if suite.Cases[0].VersionBinding != domain.SuiteCaseVersionFollowLatest {
		t.Fatalf("suite case binding = %q, want follow_latest", suite.Cases[0].VersionBinding)
	}

	newName := "chat smoke v2"
	updatedCase, err := service.UpdateTestCase(context.Background(), UpdateTestCaseInput{
		ID:   first.Case.ID,
		Name: &newName,
		Tags: map[string]any{"regression": true},
	})
	if err != nil {
		t.Fatalf("UpdateTestCase returned error: %v", err)
	}
	if updatedCase.Version.ID == first.Version.ID {
		t.Fatal("updated case reused prior version, want immutable new version")
	}

	got, err := service.GetSuite(context.Background(), suite.Suite.ID)
	if err != nil {
		t.Fatalf("GetSuite returned error: %v", err)
	}
	if got.Cases[0].TestCaseVersionID != updatedCase.Version.ID {
		t.Fatalf("suite current case version = %d, want latest %d", got.Cases[0].TestCaseVersionID, updatedCase.Version.ID)
	}

	nextSuite, err := service.UpdateSuite(context.Background(), UpdateSuiteInput{
		ID:       suite.Suite.ID,
		CasesSet: true,
		Cases: []SuiteCaseInput{
			{TestCaseID: first.Case.ID},
		},
	})
	if err != nil {
		t.Fatalf("UpdateSuite returned error: %v", err)
	}
	if nextSuite.Version.Version != 2 || len(nextSuite.Cases) != 1 || nextSuite.Cases[0].TestCaseVersionID != updatedCase.Version.ID {
		t.Fatalf("updated suite = %#v, want version 2 with latest case version", nextSuite)
	}
}

func TestSuiteExplicitCaseVersionPinsCaseVersion(t *testing.T) {
	db := newSuitesTestDB(t)
	service := NewService(db, nil)
	service.now = fixedSuiteNow
	first := seedTestCaseRecord(t, service, "chat smoke", domain.CapabilityChat)

	suite, err := service.CreateSuite(context.Background(), CreateSuiteInput{
		Name: "pinned",
		Cases: []SuiteCaseInput{
			{TestCaseID: first.Case.ID, TestCaseVersionID: first.Version.ID},
		},
		TargetSelectors: map[string]any{"provider_ids": []uint64{1}},
	})
	if err != nil {
		t.Fatalf("CreateSuite returned error: %v", err)
	}
	if suite.Cases[0].VersionBinding != domain.SuiteCaseVersionPinned {
		t.Fatalf("suite case binding = %q, want pinned", suite.Cases[0].VersionBinding)
	}

	newName := "chat smoke v2"
	updatedCase, err := service.UpdateTestCase(context.Background(), UpdateTestCaseInput{
		ID:   first.Case.ID,
		Name: &newName,
		Tags: map[string]any{"regression": true},
	})
	if err != nil {
		t.Fatalf("UpdateTestCase returned error: %v", err)
	}
	if updatedCase.Version.ID == first.Version.ID {
		t.Fatal("updated case reused prior version, want immutable new version")
	}

	got, err := service.GetSuite(context.Background(), suite.Suite.ID)
	if err != nil {
		t.Fatalf("GetSuite returned error: %v", err)
	}
	if got.Cases[0].TestCaseVersionID != first.Version.ID {
		t.Fatalf("suite current case version changed to %d, want pinned %d", got.Cases[0].TestCaseVersionID, first.Version.ID)
	}
}

func TestSuiteUpdateCaseSelectorsRecomputesCases(t *testing.T) {
	db := newSuitesTestDB(t)
	service := NewService(db, nil)
	service.now = fixedSuiteNow
	chat := seedTestCaseRecord(t, service, "chat selector", domain.CapabilityChat)
	vision := seedTestCaseRecord(t, service, "vision selector", domain.CapabilityVision)

	suite, err := service.CreateSuite(context.Background(), CreateSuiteInput{
		Name:          "selector suite",
		CaseSelectors: map[string]any{"capabilities": []string{string(domain.CapabilityChat), string(domain.CapabilityVision)}},
	})
	if err != nil {
		t.Fatalf("CreateSuite returned error: %v", err)
	}
	if len(suite.Cases) != 2 {
		t.Fatalf("suite cases = %#v, want chat and vision cases", suite.Cases)
	}

	updated, err := service.UpdateSuite(context.Background(), UpdateSuiteInput{
		ID:                  suite.Suite.ID,
		CaseSelectors:       map[string]any{"capabilities": []string{string(domain.CapabilityChat)}},
		VersionSelectorsSet: true,
	})
	if err != nil {
		t.Fatalf("UpdateSuite returned error: %v", err)
	}
	if updated.Version.Version != 2 || len(updated.Cases) != 1 {
		t.Fatalf("updated suite = %#v, want one recomputed case in version 2", updated)
	}
	if updated.Cases[0].TestCaseID != chat.Case.ID || updated.Cases[0].TestCaseID == vision.Case.ID {
		t.Fatalf("updated cases = %#v, want chat case %d only", updated.Cases, chat.Case.ID)
	}
}

func TestSuiteExpansionPreviewMatchesSelectorsCoverageMediaAndCost(t *testing.T) {
	db := newSuitesTestDB(t)
	service := NewService(db, nil)
	service.now = fixedSuiteNow
	imageFixture := seedFixture(t, db, FixtureKindImage)
	chatCase := seedTestCaseRecord(t, service, "chat smoke", domain.CapabilityChat)
	imageCase, err := service.CreateTestCase(context.Background(), CreateTestCaseInput{
		Name:        "image smoke",
		Capability:  domain.CapabilityImage,
		FixtureRefs: map[string]any{"fixtures": []uint64{imageFixture.ID}},
		CostWeight:  3,
	})
	if err != nil {
		t.Fatalf("CreateTestCase image returned error: %v", err)
	}
	provider, key, chatModel, imageModel := seedPreviewCatalog(t, db)
	suite, err := service.CreateSuite(context.Background(), CreateSuiteInput{
		Name: "preview suite",
		Cases: []SuiteCaseInput{
			{TestCaseID: chatCase.Case.ID},
			{TestCaseID: imageCase.Case.ID},
		},
		TargetSelectors: map[string]any{"provider_ids": []uint64{provider.ID}},
	})
	if err != nil {
		t.Fatalf("CreateSuite returned error: %v", err)
	}

	preview, err := service.PreviewSuite(context.Background(), suite.Suite.ID, PreviewInput{})
	if err != nil {
		t.Fatalf("PreviewSuite returned error: %v", err)
	}
	if preview.TotalCases != 2 || preview.TotalJobs != 2 || preview.ProviderCount != 1 || preview.KeyCount != 1 || preview.ModelCount != 2 {
		t.Fatalf("preview counts = %#v, want 2 cases/jobs across provider/key/models", preview)
	}
	if preview.MediaTasks != 1 {
		t.Fatalf("media tasks = %d, want 1", preview.MediaTasks)
	}
	if preview.ApproxCost == nil || math.Abs(*preview.ApproxCost-0.305) > 0.0000001 {
		t.Fatalf("approx cost = %v, want 0.305", preview.ApproxCost)
	}
	if len(preview.Jobs) != 2 {
		t.Fatalf("jobs = %#v, want 2 jobs", preview.Jobs)
	}
	seenModels := map[uint64]bool{}
	for _, job := range preview.Jobs {
		if job.ProviderID != provider.ID || job.ProviderKeyID != key.ID {
			t.Fatalf("job target = %#v, want seeded provider/key", job)
		}
		seenModels[job.ModelID] = true
	}
	if !seenModels[chatModel.ID] || !seenModels[imageModel.ID] {
		t.Fatalf("seen models = %#v, want chat and image models", seenModels)
	}

	chatOnly, err := service.PreviewSuite(context.Background(), suite.Suite.ID, PreviewInput{TargetSelectors: map[string]any{"capabilities": []string{string(domain.CapabilityChat)}}})
	if err != nil {
		t.Fatalf("PreviewSuite chat only returned error: %v", err)
	}
	if chatOnly.TotalJobs != 1 || chatOnly.Jobs[0].Capability != domain.CapabilityChat {
		t.Fatalf("chat only preview = %#v, want one chat job", chatOnly)
	}
}

func TestSuiteExpansionPreviewRequiresActiveProviderAndKey(t *testing.T) {
	db := newSuitesTestDB(t)
	service := NewService(db, nil)
	service.now = fixedSuiteNow
	chatCase := seedTestCaseRecord(t, service, "active target chat", domain.CapabilityChat)
	provider, key, _, _ := seedPreviewCatalog(t, db)
	suite, err := service.CreateSuite(context.Background(), CreateSuiteInput{
		Name: "active targets only",
		Cases: []SuiteCaseInput{
			{TestCaseID: chatCase.Case.ID},
		},
		TargetSelectors: map[string]any{
			"provider_ids":     []uint64{provider.ID},
			"provider_key_ids": []uint64{key.ID},
		},
	})
	if err != nil {
		t.Fatalf("CreateSuite returned error: %v", err)
	}

	preview, err := service.PreviewSuite(context.Background(), suite.Suite.ID, PreviewInput{})
	if err != nil {
		t.Fatalf("PreviewSuite active target returned error: %v", err)
	}
	if preview.TotalJobs != 1 || preview.ProviderCount != 1 || preview.KeyCount != 1 {
		t.Fatalf("active preview = %#v, want one runnable target", preview)
	}

	if err := db.Model(&domain.ProviderKey{}).Where("id = ?", key.ID).Update("status", domain.StatusPending).Error; err != nil {
		t.Fatalf("mark key pending: %v", err)
	}
	pendingKey, err := service.PreviewSuite(context.Background(), suite.Suite.ID, PreviewInput{})
	if err != nil {
		t.Fatalf("PreviewSuite pending key returned error: %v", err)
	}
	if pendingKey.TotalJobs != 0 || pendingKey.ProviderCount != 0 || pendingKey.KeyCount != 0 || len(pendingKey.Warnings) == 0 {
		t.Fatalf("pending key preview = %#v, want no runnable targets with warning", pendingKey)
	}

	if err := db.Model(&domain.ProviderKey{}).Where("id = ?", key.ID).Update("status", domain.StatusActive).Error; err != nil {
		t.Fatalf("mark key active: %v", err)
	}
	if err := db.Model(&domain.Provider{}).Where("id = ?", provider.ID).Update("status", domain.StatusPending).Error; err != nil {
		t.Fatalf("mark provider pending: %v", err)
	}
	pendingProvider, err := service.PreviewSuite(context.Background(), suite.Suite.ID, PreviewInput{})
	if err != nil {
		t.Fatalf("PreviewSuite pending provider returned error: %v", err)
	}
	if pendingProvider.TotalJobs != 0 || pendingProvider.ProviderCount != 0 || pendingProvider.KeyCount != 0 || len(pendingProvider.Warnings) == 0 {
		t.Fatalf("pending provider preview = %#v, want no runnable targets with warning", pendingProvider)
	}
}

func newSuitesTestDB(t *testing.T) *gorm.DB {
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
		&domain.Artifact{},
		&domain.Fixture{},
		&domain.TestCase{},
		&domain.TestCaseVersion{},
		&domain.Assertion{},
		&domain.Suite{},
		&domain.SuiteVersion{},
		&domain.SuiteCase{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

func fixedSuiteNow() time.Time {
	return time.Date(2026, 5, 9, 12, 0, 0, 0, time.UTC)
}

func seedFixture(t *testing.T, db *gorm.DB, kind string) domain.Fixture {
	t.Helper()
	fixture := domain.Fixture{
		Name:     kind + " fixture",
		Kind:     kind,
		Metadata: map[string]any{"seed": true},
	}
	if err := db.Create(&fixture).Error; err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	return fixture
}

func seedTestCaseRecord(t *testing.T, service *Service, name string, capability domain.Capability) *TestCaseRecord {
	t.Helper()
	record, err := service.CreateTestCase(context.Background(), CreateTestCaseInput{
		Name:       name,
		Capability: capability,
		Assertions: []AssertionInput{{Kind: "contains", Path: "content", Expected: "ok"}},
	})
	if err != nil {
		t.Fatalf("seed test case %s: %v", name, err)
	}
	return record
}

func seedPreviewCatalog(t *testing.T, db *gorm.DB) (domain.Provider, domain.ProviderKey, domain.Model, domain.Model) {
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
		ProviderID:      provider.ID,
		Name:            "key",
		KeyCiphertext:   []byte("cipher"),
		KeyNonce:        []byte("nonce"),
		KeyFingerprint:  "fp-" + strings.NewReplacer("/", "-", " ", "-").Replace(t.Name()),
		Status:          domain.StatusActive,
		HealthStatus:    domain.HealthHealthy,
		LastCheckStatus: "passed",
	}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	chatModel := domain.Model{
		ProviderID:      provider.ID,
		ExternalID:      "gpt-test-chat",
		DisplayName:     "Chat",
		DiscoverySource: "manual",
		Status:          domain.StatusActive,
	}
	if err := db.Create(&chatModel).Error; err != nil {
		t.Fatalf("seed chat model: %v", err)
	}
	imageModel := domain.Model{
		ProviderID:      provider.ID,
		ExternalID:      "image-test",
		DisplayName:     "Image",
		DiscoverySource: "manual",
		Status:          domain.StatusActive,
	}
	if err := db.Create(&imageModel).Error; err != nil {
		t.Fatalf("seed image model: %v", err)
	}
	for _, capability := range []domain.ModelCapability{
		{ProviderID: provider.ID, ModelID: chatModel.ID, Capability: domain.CapabilityChat, Source: domain.CapabilitySourceManual, Confidence: "manual", ProbeStatus: domain.ProbePassed},
		{ProviderID: provider.ID, ModelID: imageModel.ID, Capability: domain.CapabilityImage, Source: domain.CapabilitySourceManual, Confidence: "manual", ProbeStatus: domain.ProbePassed},
	} {
		if err := db.Create(&capability).Error; err != nil {
			t.Fatalf("seed capability: %v", err)
		}
	}
	for _, availability := range []domain.KeyModelAvailability{
		{ProviderID: provider.ID, ProviderKeyID: key.ID, ModelID: chatModel.ID, ExternalModelID: chatModel.ExternalID, Available: true, Status: domain.ProbePassed},
		{ProviderID: provider.ID, ProviderKeyID: key.ID, ModelID: imageModel.ID, ExternalModelID: imageModel.ExternalID, Available: true, Status: domain.ProbePassed},
	} {
		if err := db.Create(&availability).Error; err != nil {
			t.Fatalf("seed availability: %v", err)
		}
	}
	inputPrice := 0.001
	outputPrice := 0.004
	imagePrice := 0.1
	for _, pricing := range []domain.ModelPricing{
		{ProviderID: provider.ID, ModelID: chatModel.ID, Currency: "USD", InputTokenUnitPrice: &inputPrice, OutputTokenUnitPrice: &outputPrice},
		{ProviderID: provider.ID, ModelID: imageModel.ID, Currency: "USD", ImageUnitPrice: &imagePrice},
	} {
		if err := db.Create(&pricing).Error; err != nil {
			t.Fatalf("seed pricing: %v", err)
		}
	}
	return provider, key, chatModel, imageModel
}
