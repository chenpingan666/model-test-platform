package results

import (
	"context"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"model-test-platform/server/internal/domain"
)

func TestQueryResultsPaginatesAndDefaultsToCreatedAtDesc(t *testing.T) {
	db := newResultsTestDB(t)
	service := NewService(db)
	base := time.Date(2026, 5, 9, 10, 0, 0, 0, time.UTC)

	oldest := seedResult(t, db, resultSeed{JobID: 1, CreatedAt: base.Add(time.Minute)})
	middle := seedResult(t, db, resultSeed{JobID: 2, CreatedAt: base.Add(2 * time.Minute)})
	newest := seedResult(t, db, resultSeed{JobID: 3, CreatedAt: base.Add(3 * time.Minute)})

	page, err := service.QueryResults(context.Background(), Query{Limit: 1})
	if err != nil {
		t.Fatalf("QueryResults default sort returned error: %v", err)
	}
	assertResultIDs(t, page.Results, newest.ID)

	page, err = service.QueryResults(context.Background(), Query{Limit: 2, Offset: 1})
	if err != nil {
		t.Fatalf("QueryResults returned error: %v", err)
	}
	if page.Total != 3 {
		t.Fatalf("Total = %d, want 3", page.Total)
	}
	if page.Limit != 2 || page.Offset != 1 {
		t.Fatalf("page bounds = limit %d offset %d, want limit 2 offset 1", page.Limit, page.Offset)
	}
	assertResultIDs(t, page.Results, middle.ID, oldest.ID)

	page, err = service.QueryResults(context.Background(), Query{Limit: 2, SortBy: "latency_millis", SortDir: "asc"})
	if err != nil {
		t.Fatalf("QueryResults latency sort returned error: %v", err)
	}
	assertResultIDs(t, page.Results, oldest.ID, middle.ID)

	page, err = service.QueryResults(context.Background(), Query{Limit: 1, SortBy: "created_at; DROP TABLE results", SortDir: "asc"})
	if err != nil {
		t.Fatalf("QueryResults invalid sort returned error: %v", err)
	}
	assertResultIDs(t, page.Results, oldest.ID)
}

func TestQueryResultsFiltersStatusModelAndCapability(t *testing.T) {
	db := newResultsTestDB(t)
	service := NewService(db)
	status := domain.ResultFailed
	modelID := uint64(22)
	capability := domain.CapabilityVision

	match := seedResult(t, db, resultSeed{
		JobID:      1,
		Status:     domain.ResultFailed,
		ModelID:    modelID,
		Capability: domain.CapabilityVision,
	})
	seedResult(t, db, resultSeed{JobID: 2, Status: domain.ResultPassed, ModelID: modelID, Capability: domain.CapabilityVision})
	seedResult(t, db, resultSeed{JobID: 3, Status: domain.ResultFailed, ModelID: 33, Capability: domain.CapabilityVision})
	seedResult(t, db, resultSeed{JobID: 4, Status: domain.ResultFailed, ModelID: modelID, Capability: domain.CapabilityChat})

	page, err := service.QueryResults(context.Background(), Query{
		Status:     &status,
		ModelID:    &modelID,
		Capability: &capability,
	})
	if err != nil {
		t.Fatalf("QueryResults returned error: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("Total = %d, want 1", page.Total)
	}
	assertResultIDs(t, page.Results, match.ID)
}

func TestQueryResultsFiltersIDsErrorClassLatencyAndTimeRanges(t *testing.T) {
	db := newResultsTestDB(t)
	service := NewService(db)
	base := time.Date(2026, 5, 9, 12, 0, 0, 0, time.UTC)
	finished := base.Add(4 * time.Hour)
	errorClass := domain.ErrorRateLimit

	match := seedResult(t, db, resultSeed{
		JobID:         1,
		RunID:         7,
		ProviderID:    8,
		ProviderKeyID: 9,
		ModelID:       10,
		TestCaseID:    11,
		ErrorClass:    &errorClass,
		LatencyMillis: int64Ptr(125),
		CreatedAt:     base.Add(2 * time.Hour),
		FinishedAt:    &finished,
	})
	seedResult(t, db, resultSeed{JobID: 2, RunID: 7, ProviderID: 8, ProviderKeyID: 9, ModelID: 10, TestCaseID: 11, ErrorClass: &errorClass, LatencyMillis: int64Ptr(75), CreatedAt: base.Add(2 * time.Hour), FinishedAt: &finished})
	seedResult(t, db, resultSeed{JobID: 3, RunID: 7, ProviderID: 8, ProviderKeyID: 9, ModelID: 10, TestCaseID: 11, ErrorClass: &errorClass, LatencyMillis: int64Ptr(125), CreatedAt: base.Add(30 * time.Minute), FinishedAt: &finished})
	seedResult(t, db, resultSeed{JobID: 4, RunID: 7, ProviderID: 8, ProviderKeyID: 9, ModelID: 10, TestCaseID: 11, ErrorClass: &errorClass, LatencyMillis: int64Ptr(125), CreatedAt: base.Add(2 * time.Hour)})
	seedResult(t, db, resultSeed{JobID: 5, RunID: 7, ProviderID: 8, ProviderKeyID: 9, ModelID: 10, TestCaseID: 12, ErrorClass: &errorClass, LatencyMillis: int64Ptr(125), CreatedAt: base.Add(2 * time.Hour), FinishedAt: &finished})

	runID := uint64(7)
	providerID := uint64(8)
	providerKeyID := uint64(9)
	modelID := uint64(10)
	testCaseID := uint64(11)
	latencyMin := int64(100)
	latencyMax := int64(150)
	createdFrom := base.Add(time.Hour)
	createdTo := base.Add(3 * time.Hour)
	finishedFrom := base.Add(3 * time.Hour)
	finishedTo := base.Add(5 * time.Hour)

	page, err := service.QueryResults(context.Background(), Query{
		RunID:         &runID,
		ProviderID:    &providerID,
		ProviderKeyID: &providerKeyID,
		ModelID:       &modelID,
		TestCaseID:    &testCaseID,
		ErrorClass:    &errorClass,
		LatencyMin:    &latencyMin,
		LatencyMax:    &latencyMax,
		CreatedFrom:   &createdFrom,
		CreatedTo:     &createdTo,
		FinishedFrom:  &finishedFrom,
		FinishedTo:    &finishedTo,
	})
	if err != nil {
		t.Fatalf("QueryResults returned error: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("Total = %d, want 1", page.Total)
	}
	assertResultIDs(t, page.Results, match.ID)
}

func TestQueryResultsFiltersHasArtifactsAndReturnsCounts(t *testing.T) {
	db := newResultsTestDB(t)
	service := NewService(db)

	withArtifacts := seedResult(t, db, resultSeed{JobID: 1})
	withoutArtifacts := seedResult(t, db, resultSeed{JobID: 2})
	seedArtifact(t, db, withArtifacts.ID, domain.ArtifactRawResponse)
	seedArtifact(t, db, withArtifacts.ID, domain.ArtifactImage)

	hasArtifacts := true
	page, err := service.QueryResults(context.Background(), Query{HasArtifacts: &hasArtifacts})
	if err != nil {
		t.Fatalf("QueryResults has artifacts returned error: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("Total = %d, want 1", page.Total)
	}
	assertResultIDs(t, page.Results, withArtifacts.ID)
	if page.ArtifactsByResult[withArtifacts.ID] != 2 {
		t.Fatalf("ArtifactsByResult[%d] = %d, want 2", withArtifacts.ID, page.ArtifactsByResult[withArtifacts.ID])
	}

	hasArtifacts = false
	page, err = service.QueryResults(context.Background(), Query{HasArtifacts: &hasArtifacts})
	if err != nil {
		t.Fatalf("QueryResults without artifacts returned error: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("Total without artifacts = %d, want 1", page.Total)
	}
	assertResultIDs(t, page.Results, withoutArtifacts.ID)
}

func TestQueryResultsLoadsUsageAndCostMaps(t *testing.T) {
	db := newResultsTestDB(t)
	service := NewService(db)

	result := seedResult(t, db, resultSeed{JobID: 1})
	other := seedResult(t, db, resultSeed{JobID: 2})
	totalTokens := int64(512)
	amount := 0.015
	if err := db.Create(&domain.UsageRecord{
		RunID:       result.RunID,
		JobID:       result.JobID,
		AttemptID:   result.AttemptID,
		ResultID:    &result.ID,
		ProviderID:  result.ProviderID,
		ModelID:     result.ModelID,
		TotalTokens: &totalTokens,
	}).Error; err != nil {
		t.Fatalf("seed usage: %v", err)
	}
	if err := db.Create(&domain.CostEstimate{
		RunID:    result.RunID,
		JobID:    result.JobID,
		ResultID: &result.ID,
		Currency: "USD",
		Amount:   &amount,
	}).Error; err != nil {
		t.Fatalf("seed cost: %v", err)
	}

	page, err := service.QueryResults(context.Background(), Query{Limit: 10})
	if err != nil {
		t.Fatalf("QueryResults returned error: %v", err)
	}
	if _, ok := page.UsageByResult[other.ID]; ok {
		t.Fatalf("unexpected usage for result %d", other.ID)
	}
	usage, ok := page.UsageByResult[result.ID]
	if !ok {
		t.Fatalf("missing usage for result %d", result.ID)
	}
	if usage.TotalTokens == nil || *usage.TotalTokens != totalTokens {
		t.Fatalf("usage total tokens = %v, want %d", usage.TotalTokens, totalTokens)
	}
	cost, ok := page.CostByResult[result.ID]
	if !ok {
		t.Fatalf("missing cost for result %d", result.ID)
	}
	if cost.Amount == nil || *cost.Amount != amount {
		t.Fatalf("cost amount = %v, want %f", cost.Amount, amount)
	}
}

func newResultsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&domain.Result{}, &domain.UsageRecord{}, &domain.CostEstimate{}, &domain.Artifact{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

type resultSeed struct {
	JobID         uint64
	RunID         uint64
	AttemptID     uint64
	ProviderID    uint64
	ProviderKeyID uint64
	ModelID       uint64
	TestCaseID    uint64
	Capability    domain.Capability
	Status        domain.ResultStatus
	ErrorClass    *domain.ErrorClass
	LatencyMillis *int64
	CreatedAt     time.Time
	FinishedAt    *time.Time
}

func seedResult(t *testing.T, db *gorm.DB, seed resultSeed) domain.Result {
	t.Helper()
	if seed.RunID == 0 {
		seed.RunID = 1
	}
	if seed.JobID == 0 {
		seed.JobID = uint64(time.Now().UnixNano())
	}
	if seed.AttemptID == 0 {
		seed.AttemptID = seed.JobID
	}
	if seed.ProviderID == 0 {
		seed.ProviderID = 1
	}
	if seed.ProviderKeyID == 0 {
		seed.ProviderKeyID = 1
	}
	if seed.ModelID == 0 {
		seed.ModelID = 1
	}
	if seed.TestCaseID == 0 {
		seed.TestCaseID = 1
	}
	if seed.Capability == "" {
		seed.Capability = domain.CapabilityChat
	}
	if seed.Status == "" {
		seed.Status = domain.ResultPassed
	}
	if seed.LatencyMillis == nil {
		seed.LatencyMillis = int64Ptr(int64(seed.JobID * 100))
	}
	if seed.CreatedAt.IsZero() {
		seed.CreatedAt = time.Date(2026, 5, 9, 10, 0, 0, 0, time.UTC).Add(time.Duration(seed.JobID) * time.Minute)
	}

	result := domain.Result{
		RunID:         seed.RunID,
		JobID:         seed.JobID,
		AttemptID:     seed.AttemptID,
		ProviderID:    seed.ProviderID,
		ProviderKeyID: seed.ProviderKeyID,
		ModelID:       seed.ModelID,
		TestCaseID:    seed.TestCaseID,
		Capability:    seed.Capability,
		Status:        seed.Status,
		ErrorClass:    seed.ErrorClass,
		LatencyMillis: seed.LatencyMillis,
		FinishedAt:    seed.FinishedAt,
	}
	result.CreatedAt = seed.CreatedAt
	if err := db.Create(&result).Error; err != nil {
		t.Fatalf("seed result: %v", err)
	}
	return result
}

func seedArtifact(t *testing.T, db *gorm.DB, resultID uint64, kind domain.ArtifactKind) {
	t.Helper()
	artifact := domain.Artifact{
		ResultID:  &resultID,
		Kind:      kind,
		ObjectURI: "s3://bucket/object",
	}
	if err := db.Create(&artifact).Error; err != nil {
		t.Fatalf("seed artifact: %v", err)
	}
}

func assertResultIDs(t *testing.T, got []domain.Result, want ...uint64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("len(results) = %d, want %d; got %#v", len(got), len(want), got)
	}
	for idx := range want {
		if got[idx].ID != want[idx] {
			t.Fatalf("result[%d].ID = %d, want %d", idx, got[idx].ID, want[idx])
		}
	}
}

func int64Ptr(v int64) *int64 {
	return &v
}
