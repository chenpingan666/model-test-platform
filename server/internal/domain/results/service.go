package results

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"model-test-platform/server/internal/domain"
)

const (
	DefaultLimit = 50
	MaxLimit     = 500
)

type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db}
}

type Query struct {
	RunID         *uint64
	ProviderID    *uint64
	ProviderKeyID *uint64
	ModelID       *uint64
	TestCaseID    *uint64

	Capability *domain.Capability
	Status     *domain.ResultStatus
	ErrorClass *domain.ErrorClass

	LatencyMin *int64
	LatencyMax *int64

	CreatedFrom  *time.Time
	CreatedTo    *time.Time
	FinishedFrom *time.Time
	FinishedTo   *time.Time

	HasArtifacts *bool

	Limit  int
	Offset int

	SortBy  string
	SortDir string
}

type Page struct {
	Results           []domain.Result
	Total             int64
	Limit             int
	Offset            int
	UsageByResult     map[uint64]domain.UsageRecord
	CostByResult      map[uint64]domain.CostEstimate
	ArtifactsByResult map[uint64]int64
}

func (s *Service) QueryResults(ctx context.Context, query Query) (Page, error) {
	if s == nil || s.db == nil {
		return Page{}, fmt.Errorf("results service requires a database")
	}

	limit := normalizeLimit(query.Limit)
	offset := normalizeOffset(query.Offset)
	page := Page{
		Limit:             limit,
		Offset:            offset,
		UsageByResult:     map[uint64]domain.UsageRecord{},
		CostByResult:      map[uint64]domain.CostEstimate{},
		ArtifactsByResult: map[uint64]int64{},
	}

	base := applyFilters(s.db.WithContext(ctx).Model(&domain.Result{}), query)
	if err := base.Count(&page.Total).Error; err != nil {
		return Page{}, err
	}
	if page.Total == 0 {
		page.Results = []domain.Result{}
		return page, nil
	}

	resultsQuery := applyFilters(s.db.WithContext(ctx).Model(&domain.Result{}), query).
		Order(orderClause(query)).
		Limit(limit).
		Offset(offset)
	if err := resultsQuery.Find(&page.Results).Error; err != nil {
		return Page{}, err
	}

	resultIDs := make([]uint64, 0, len(page.Results))
	for _, result := range page.Results {
		resultIDs = append(resultIDs, result.ID)
	}
	if len(resultIDs) == 0 {
		return page, nil
	}

	if err := s.loadUsage(ctx, resultIDs, page.UsageByResult); err != nil {
		return Page{}, err
	}
	if err := s.loadCosts(ctx, resultIDs, page.CostByResult); err != nil {
		return Page{}, err
	}
	if err := s.loadArtifactCounts(ctx, resultIDs, page.ArtifactsByResult); err != nil {
		return Page{}, err
	}

	return page, nil
}

func applyFilters(db *gorm.DB, query Query) *gorm.DB {
	if query.RunID != nil {
		db = db.Where("run_id = ?", *query.RunID)
	}
	if query.ProviderID != nil {
		db = db.Where("provider_id = ?", *query.ProviderID)
	}
	if query.ProviderKeyID != nil {
		db = db.Where("provider_key_id = ?", *query.ProviderKeyID)
	}
	if query.ModelID != nil {
		db = db.Where("model_id = ?", *query.ModelID)
	}
	if query.TestCaseID != nil {
		db = db.Where("test_case_id = ?", *query.TestCaseID)
	}
	if query.Capability != nil {
		db = db.Where("capability = ?", *query.Capability)
	}
	if query.Status != nil {
		db = db.Where("status = ?", *query.Status)
	}
	if query.ErrorClass != nil {
		db = db.Where("error_class = ?", *query.ErrorClass)
	}
	if query.LatencyMin != nil {
		db = db.Where("latency_millis >= ?", *query.LatencyMin)
	}
	if query.LatencyMax != nil {
		db = db.Where("latency_millis <= ?", *query.LatencyMax)
	}
	if query.CreatedFrom != nil {
		db = db.Where("created_at >= ?", *query.CreatedFrom)
	}
	if query.CreatedTo != nil {
		db = db.Where("created_at <= ?", *query.CreatedTo)
	}
	if query.FinishedFrom != nil {
		db = db.Where("finished_at >= ?", *query.FinishedFrom)
	}
	if query.FinishedTo != nil {
		db = db.Where("finished_at <= ?", *query.FinishedTo)
	}
	if query.HasArtifacts != nil {
		exists := "EXISTS (SELECT 1 FROM artifacts WHERE artifacts.result_id = results.id)"
		if *query.HasArtifacts {
			db = db.Where(exists)
		} else {
			db = db.Where("NOT " + exists)
		}
	}
	return db
}

func normalizeLimit(limit int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	if limit > MaxLimit {
		return MaxLimit
	}
	return limit
}

func normalizeOffset(offset int) int {
	if offset < 0 {
		return 0
	}
	return offset
}

func orderClause(query Query) string {
	field := "created_at"
	if _, ok := sortableColumns[query.SortBy]; ok {
		field = query.SortBy
	}

	dir := "desc"
	if strings.EqualFold(query.SortDir, "asc") {
		dir = "asc"
	}
	return field + " " + dir
}

var sortableColumns = map[string]struct{}{
	"created_at":     {},
	"finished_at":    {},
	"latency_millis": {},
	"status":         {},
	"error_class":    {},
}

func (s *Service) loadUsage(ctx context.Context, resultIDs []uint64, out map[uint64]domain.UsageRecord) error {
	var records []domain.UsageRecord
	if err := s.db.WithContext(ctx).Where("result_id IN ?", resultIDs).Order("created_at desc").Find(&records).Error; err != nil {
		return err
	}
	for _, record := range records {
		if record.ResultID == nil {
			continue
		}
		if _, exists := out[*record.ResultID]; !exists {
			out[*record.ResultID] = record
		}
	}
	return nil
}

func (s *Service) loadCosts(ctx context.Context, resultIDs []uint64, out map[uint64]domain.CostEstimate) error {
	var estimates []domain.CostEstimate
	if err := s.db.WithContext(ctx).Where("result_id IN ?", resultIDs).Order("created_at desc").Find(&estimates).Error; err != nil {
		return err
	}
	for _, estimate := range estimates {
		if estimate.ResultID == nil {
			continue
		}
		if _, exists := out[*estimate.ResultID]; !exists {
			out[*estimate.ResultID] = estimate
		}
	}
	return nil
}

func (s *Service) loadArtifactCounts(ctx context.Context, resultIDs []uint64, out map[uint64]int64) error {
	type row struct {
		ResultID uint64
		Count    int64
	}
	var rows []row
	if err := s.db.WithContext(ctx).
		Model(&domain.Artifact{}).
		Select("result_id, COUNT(*) AS count").
		Where("result_id IN ?", resultIDs).
		Group("result_id").
		Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		out[row.ResultID] = row.Count
	}
	return nil
}
