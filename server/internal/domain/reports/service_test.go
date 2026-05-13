package reports

import (
	"context"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"model-test-platform/server/internal/domain"
)

func TestRunSummaryAggregatesRunProviderModelCapabilityCostAndErrors(t *testing.T) {
	db := newReportsTestDB(t)
	service := NewService(db)
	rateLimit := domain.ErrorRateLimit
	amount := 0.25

	passed := seedReportResult(t, db, reportResultSeed{RunID: 1, JobID: 1, ProviderID: 10, ModelID: 20, Capability: domain.CapabilityChat, Status: domain.ResultPassed, LatencyMillis: int64Ptr(100)})
	failed := seedReportResult(t, db, reportResultSeed{RunID: 1, JobID: 2, ProviderID: 10, ModelID: 21, Capability: domain.CapabilityVision, Status: domain.ResultError, ErrorClass: &rateLimit, LatencyMillis: int64Ptr(300)})
	seedReportResult(t, db, reportResultSeed{RunID: 2, JobID: 3, ProviderID: 11, ModelID: 22, Capability: domain.CapabilityChat, Status: domain.ResultPassed, LatencyMillis: int64Ptr(900)})
	seedReportCost(t, db, passed, &amount, false)
	seedReportCost(t, db, failed, nil, true)

	summary, err := service.RunSummary(context.Background(), 1)
	if err != nil {
		t.Fatalf("RunSummary returned error: %v", err)
	}
	if summary.Total != 2 || summary.Passed != 1 || summary.Error != 1 || summary.PassRate != 0.5 {
		t.Fatalf("summary metrics = %#v, want total 2 passed 1 error 1 pass rate .5", summary.Metrics)
	}
	if summary.AverageLatencyMillis == nil || *summary.AverageLatencyMillis != 200 {
		t.Fatalf("average latency = %v, want 200", summary.AverageLatencyMillis)
	}
	if summary.TotalCost != amount || summary.UnavailableCostCount != 1 {
		t.Fatalf("cost metrics = total %.2f unavailable %d, want %.2f/1", summary.TotalCost, summary.UnavailableCostCount, amount)
	}
	if summary.ErrorDistribution[rateLimit] != 1 || len(summary.TopErrorClasses) != 1 {
		t.Fatalf("errors = %#v top %#v, want RATE_LIMIT count 1", summary.ErrorDistribution, summary.TopErrorClasses)
	}
	if len(summary.Groups[GroupProvider]) != 1 || summary.Groups[GroupProvider][0].ProviderID != 10 {
		t.Fatalf("provider groups = %#v, want provider 10", summary.Groups[GroupProvider])
	}
	if len(summary.Groups[GroupModel]) != 2 || len(summary.Groups[GroupCapability]) != 2 {
		t.Fatalf("groups = %#v, want model/capability split", summary.Groups)
	}
}

func TestCompareRunsFindsRegressionAddedMissingAndDrifts(t *testing.T) {
	db := newReportsTestDB(t)
	service := NewService(db)
	baseCost := 0.1
	candidateCost := 0.2
	rateLimit := domain.ErrorRateLimit

	basePassing := seedReportResult(t, db, reportResultSeed{RunID: 1, JobID: 1, ProviderID: 10, ProviderKeyID: 100, ModelID: 20, TestCaseID: 30, Capability: domain.CapabilityChat, Status: domain.ResultPassed, LatencyMillis: int64Ptr(100)})
	seedReportCost(t, db, basePassing, &baseCost, false)
	seedReportResult(t, db, reportResultSeed{RunID: 1, JobID: 2, ProviderID: 10, ProviderKeyID: 100, ModelID: 20, TestCaseID: 31, Capability: domain.CapabilityVision, Status: domain.ResultError, ErrorClass: &rateLimit, LatencyMillis: int64Ptr(200)})
	seedReportResult(t, db, reportResultSeed{RunID: 1, JobID: 3, ProviderID: 10, ProviderKeyID: 100, ModelID: 21, TestCaseID: 32, Capability: domain.CapabilityEmbedding, Status: domain.ResultPassed})

	candidateFailing := seedReportResult(t, db, reportResultSeed{RunID: 2, JobID: 4, ProviderID: 10, ProviderKeyID: 100, ModelID: 20, TestCaseID: 30, Capability: domain.CapabilityChat, Status: domain.ResultError, ErrorClass: &rateLimit, LatencyMillis: int64Ptr(160)})
	seedReportCost(t, db, candidateFailing, &candidateCost, false)
	seedReportResult(t, db, reportResultSeed{RunID: 2, JobID: 5, ProviderID: 10, ProviderKeyID: 100, ModelID: 20, TestCaseID: 31, Capability: domain.CapabilityVision, Status: domain.ResultPassed, LatencyMillis: int64Ptr(180)})
	seedReportResult(t, db, reportResultSeed{RunID: 2, JobID: 6, ProviderID: 10, ProviderKeyID: 100, ModelID: 22, TestCaseID: 33, Capability: domain.CapabilityAudio, Status: domain.ResultPassed})

	comparison, err := service.CompareRuns(context.Background(), 1, 2)
	if err != nil {
		t.Fatalf("CompareRuns returned error: %v", err)
	}
	if len(comparison.NewlyFailing) != 1 || len(comparison.NewlyPassing) != 1 || len(comparison.Missing) != 1 || len(comparison.Added) != 1 {
		t.Fatalf("comparison groups = failing %d passing %d missing %d added %d, want 1 each", len(comparison.NewlyFailing), len(comparison.NewlyPassing), len(comparison.Missing), len(comparison.Added))
	}
	if len(comparison.LatencyDrifts) != 2 || len(comparison.CostDrifts) != 1 {
		t.Fatalf("drifts = latency %d cost %d, want 2/1", len(comparison.LatencyDrifts), len(comparison.CostDrifts))
	}
	if comparison.CostDrifts[0].PercentChange == nil || *comparison.CostDrifts[0].PercentChange != 1 {
		t.Fatalf("cost drift = %#v, want 100 percent increase", comparison.CostDrifts[0])
	}
	if len(comparison.CapabilityDrifts) != 1 || comparison.CapabilityDrifts[0].Capability != domain.CapabilityChat {
		t.Fatalf("capability drifts = %#v, want chat drift", comparison.CapabilityDrifts)
	}
	if len(comparison.GroupComparisons[GroupProvider]) != 1 {
		t.Fatalf("provider comparisons = %#v, want one", comparison.GroupComparisons[GroupProvider])
	}
}

func newReportsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&domain.Result{}, &domain.CostEstimate{}, &domain.UsageRecord{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

type reportResultSeed struct {
	RunID         uint64
	JobID         uint64
	ProviderID    uint64
	ProviderKeyID uint64
	ModelID       uint64
	TestCaseID    uint64
	Capability    domain.Capability
	Status        domain.ResultStatus
	ErrorClass    *domain.ErrorClass
	LatencyMillis *int64
}

func seedReportResult(t *testing.T, db *gorm.DB, seed reportResultSeed) domain.Result {
	t.Helper()
	if seed.ProviderKeyID == 0 {
		seed.ProviderKeyID = seed.ProviderID + 100
	}
	if seed.TestCaseID == 0 {
		seed.TestCaseID = seed.JobID + 1000
	}
	if seed.Capability == "" {
		seed.Capability = domain.CapabilityChat
	}
	if seed.Status == "" {
		seed.Status = domain.ResultPassed
	}
	finished := time.Date(2026, 5, 9, 12, 0, 0, 0, time.UTC)
	result := domain.Result{
		RunID:         seed.RunID,
		JobID:         seed.JobID,
		AttemptID:     seed.JobID,
		ProviderID:    seed.ProviderID,
		ProviderKeyID: seed.ProviderKeyID,
		ModelID:       seed.ModelID,
		TestCaseID:    seed.TestCaseID,
		Capability:    seed.Capability,
		Status:        seed.Status,
		ErrorClass:    seed.ErrorClass,
		LatencyMillis: seed.LatencyMillis,
		FinishedAt:    &finished,
	}
	result.CreatedAt = finished.Add(time.Duration(seed.JobID) * time.Minute)
	if err := db.Create(&result).Error; err != nil {
		t.Fatalf("seed result: %v", err)
	}
	return result
}

func seedReportCost(t *testing.T, db *gorm.DB, result domain.Result, amount *float64, unavailable bool) {
	t.Helper()
	cost := domain.CostEstimate{
		RunID:       result.RunID,
		JobID:       result.JobID,
		ResultID:    &result.ID,
		Currency:    "USD",
		Amount:      amount,
		Unavailable: unavailable,
	}
	if err := db.Create(&cost).Error; err != nil {
		t.Fatalf("seed cost: %v", err)
	}
}

func int64Ptr(value int64) *int64 {
	return &value
}
