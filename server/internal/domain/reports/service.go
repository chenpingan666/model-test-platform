package reports

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"

	"gorm.io/gorm"

	"model-test-platform/server/internal/domain"
)

const topErrorClassLimit = 5

type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db}
}

type GroupDimension string

const (
	GroupProvider   GroupDimension = "provider"
	GroupModel      GroupDimension = "model"
	GroupCapability GroupDimension = "capability"
)

type Metrics struct {
	Total                 int
	Passed                int
	Failed                int
	Error                 int
	Skipped               int
	Canceled              int
	TimedOut              int
	PassRate              float64
	AverageLatencyMillis  *float64
	P95LatencyMillis      *float64
	TotalCost             float64
	UnavailableCostCount  int
	UnavailableUsageCount int
	ErrorDistribution     map[domain.ErrorClass]int
	TopErrorClasses       []ErrorClassCount
}

type ErrorClassCount struct {
	ErrorClass domain.ErrorClass
	Count      int
}

type RunSummary struct {
	RunID uint64
	Metrics
	Groups map[GroupDimension][]GroupSummary
}

type GroupSummary struct {
	Dimension  GroupDimension
	Key        string
	ProviderID uint64
	ModelID    uint64
	Capability domain.Capability
	Metrics
}

type ResultKey struct {
	TestCaseID    uint64
	ProviderKeyID uint64
	ModelID       uint64
	Capability    domain.Capability
}

func (k ResultKey) String() string {
	return fmt.Sprintf("%d:%d:%d:%s", k.TestCaseID, k.ProviderKeyID, k.ModelID, k.Capability)
}

type ResultIdentity struct {
	Key              ResultKey
	ResultID         uint64
	RunID            uint64
	ProviderID       uint64
	ProviderKeyID    uint64
	ModelID          uint64
	TestCaseID       uint64
	Capability       domain.Capability
	Status           domain.ResultStatus
	ErrorClass       *domain.ErrorClass
	LatencyMillis    *int64
	CostAmount       *float64
	CostCurrency     string
	CostUnavailable  bool
	UsageUnavailable bool
}

type ResultChange struct {
	Key       ResultKey
	Base      ResultIdentity
	Candidate ResultIdentity
}

type MetricDrift struct {
	Key            ResultKey
	Metric         string
	Base           ResultIdentity
	Candidate      ResultIdentity
	BaseValue      float64
	CandidateValue float64
	Delta          float64
	PercentChange  *float64
	Direction      string
	Currency       string
}

type CapabilityDriftGroup struct {
	ProviderID        uint64
	ProviderKeyID     uint64
	ModelID           uint64
	Capability        domain.Capability
	BasePassRate      float64
	CandidatePassRate float64
	ErrorDistribution map[domain.ErrorClass]int
	Affected          []ResultChange
}

type GroupComparison struct {
	Dimension              GroupDimension
	Key                    string
	Base                   *GroupSummary
	Candidate              *GroupSummary
	PassRateDelta          *float64
	AverageLatencyDelta    *float64
	P95LatencyDelta        *float64
	TotalCostDelta         *float64
	ErrorDistributionDelta map[domain.ErrorClass]int
}

type RunComparison struct {
	BaseRunID        uint64
	CandidateRunID   uint64
	NewlyFailing     []ResultChange
	NewlyPassing     []ResultChange
	Missing          []ResultIdentity
	Added            []ResultIdentity
	LatencyDrifts    []MetricDrift
	CostDrifts       []MetricDrift
	CapabilityDrifts []CapabilityDriftGroup
	GroupComparisons map[GroupDimension][]GroupComparison
}

type capabilityDriftKey struct {
	providerID    uint64
	providerKeyID uint64
	modelID       uint64
	capability    domain.Capability
}

func (s *Service) RunSummary(ctx context.Context, runID uint64) (RunSummary, error) {
	if s == nil || s.db == nil {
		return RunSummary{}, fmt.Errorf("reports service requires a database")
	}
	rows, err := s.loadResultMetrics(ctx, runID)
	if err != nil {
		return RunSummary{}, err
	}
	return summarizeRun(runID, rows), nil
}

func (s *Service) CompareRuns(ctx context.Context, baseRunID uint64, candidateRunID uint64) (RunComparison, error) {
	if s == nil || s.db == nil {
		return RunComparison{}, fmt.Errorf("reports service requires a database")
	}

	baseRows, err := s.loadResultMetrics(ctx, baseRunID)
	if err != nil {
		return RunComparison{}, err
	}
	candidateRows, err := s.loadResultMetrics(ctx, candidateRunID)
	if err != nil {
		return RunComparison{}, err
	}

	baseSummary := summarizeRun(baseRunID, baseRows)
	candidateSummary := summarizeRun(candidateRunID, candidateRows)
	baseByKey := resultMap(baseRows)
	candidateByKey := resultMap(candidateRows)

	comparison := RunComparison{
		BaseRunID:        baseRunID,
		CandidateRunID:   candidateRunID,
		GroupComparisons: compareGroupSummaries(baseSummary.Groups, candidateSummary.Groups),
	}

	for key, base := range baseByKey {
		candidate, exists := candidateByKey[key]
		if !exists {
			comparison.Missing = append(comparison.Missing, resultIdentity(base))
			continue
		}

		change := ResultChange{
			Key:       key,
			Base:      resultIdentity(base),
			Candidate: resultIdentity(candidate),
		}
		if isPassing(base.Result.Status) && isFailing(candidate.Result.Status) {
			comparison.NewlyFailing = append(comparison.NewlyFailing, change)
		}
		if isFailing(base.Result.Status) && isPassing(candidate.Result.Status) {
			comparison.NewlyPassing = append(comparison.NewlyPassing, change)
		}
		if drift, ok := latencyDrift(change, base, candidate); ok {
			comparison.LatencyDrifts = append(comparison.LatencyDrifts, drift)
		}
		if drift, ok := costDrift(change, base, candidate); ok {
			comparison.CostDrifts = append(comparison.CostDrifts, drift)
		}
	}

	for key, candidate := range candidateByKey {
		if _, exists := baseByKey[key]; !exists {
			comparison.Added = append(comparison.Added, resultIdentity(candidate))
		}
	}

	comparison.CapabilityDrifts = capabilityDriftGroups(comparison.NewlyFailing, baseRows, candidateRows)
	sortComparison(&comparison)
	return comparison, nil
}

type resultMetrics struct {
	Result   domain.Result
	Cost     domain.CostEstimate
	HasCost  bool
	Usage    domain.UsageRecord
	HasUsage bool
}

func (s *Service) loadResultMetrics(ctx context.Context, runID uint64) ([]resultMetrics, error) {
	var results []domain.Result
	if err := s.db.WithContext(ctx).
		Where("run_id = ?", runID).
		Order("id asc").
		Find(&results).Error; err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return []resultMetrics{}, nil
	}

	costs, err := s.loadCosts(ctx, results)
	if err != nil {
		return nil, err
	}
	usage, err := s.loadUsage(ctx, results)
	if err != nil {
		return nil, err
	}

	rows := make([]resultMetrics, 0, len(results))
	for _, result := range results {
		row := resultMetrics{Result: result}
		if cost, ok := costs[result.ID]; ok {
			row.Cost = cost
			row.HasCost = true
		}
		if record, ok := usage[result.ID]; ok {
			row.Usage = record
			row.HasUsage = true
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (s *Service) loadCosts(ctx context.Context, results []domain.Result) (map[uint64]domain.CostEstimate, error) {
	resultIDs := make([]uint64, 0, len(results))
	costIDs := make([]uint64, 0, len(results))
	costIDToResultID := map[uint64]uint64{}
	for _, result := range results {
		resultIDs = append(resultIDs, result.ID)
		if result.CostEstimateID != nil {
			costIDs = append(costIDs, *result.CostEstimateID)
			costIDToResultID[*result.CostEstimateID] = result.ID
		}
	}

	query := s.db.WithContext(ctx).Where("result_id IN ?", resultIDs)
	if len(costIDs) > 0 {
		query = query.Or("id IN ?", costIDs)
	}

	var estimates []domain.CostEstimate
	if err := query.Order("created_at desc").Order("id desc").Find(&estimates).Error; err != nil {
		return nil, err
	}

	out := map[uint64]domain.CostEstimate{}
	for _, estimate := range estimates {
		resultID := uint64(0)
		if estimate.ResultID != nil {
			resultID = *estimate.ResultID
		} else if mapped, ok := costIDToResultID[estimate.ID]; ok {
			resultID = mapped
		}
		if resultID == 0 {
			continue
		}
		if _, exists := out[resultID]; !exists {
			out[resultID] = estimate
		}
	}
	return out, nil
}

func (s *Service) loadUsage(ctx context.Context, results []domain.Result) (map[uint64]domain.UsageRecord, error) {
	resultIDs := make([]uint64, 0, len(results))
	usageIDs := make([]uint64, 0, len(results))
	usageIDToResultID := map[uint64]uint64{}
	for _, result := range results {
		resultIDs = append(resultIDs, result.ID)
		if result.UsageRecordID != nil {
			usageIDs = append(usageIDs, *result.UsageRecordID)
			usageIDToResultID[*result.UsageRecordID] = result.ID
		}
	}

	query := s.db.WithContext(ctx).Where("result_id IN ?", resultIDs)
	if len(usageIDs) > 0 {
		query = query.Or("id IN ?", usageIDs)
	}

	var records []domain.UsageRecord
	if err := query.Order("created_at desc").Order("id desc").Find(&records).Error; err != nil {
		return nil, err
	}

	out := map[uint64]domain.UsageRecord{}
	for _, record := range records {
		resultID := uint64(0)
		if record.ResultID != nil {
			resultID = *record.ResultID
		} else if mapped, ok := usageIDToResultID[record.ID]; ok {
			resultID = mapped
		}
		if resultID == 0 {
			continue
		}
		if _, exists := out[resultID]; !exists {
			out[resultID] = record
		}
	}
	return out, nil
}

func summarizeRun(runID uint64, rows []resultMetrics) RunSummary {
	acc := newMetricsAccumulator()
	for _, row := range rows {
		acc.add(row)
	}
	return RunSummary{
		RunID:   runID,
		Metrics: acc.metrics(),
		Groups:  groupSummaries(rows),
	}
}

func groupSummaries(rows []resultMetrics) map[GroupDimension][]GroupSummary {
	return map[GroupDimension][]GroupSummary{
		GroupProvider:   summarizeGroups(rows, GroupProvider),
		GroupModel:      summarizeGroups(rows, GroupModel),
		GroupCapability: summarizeGroups(rows, GroupCapability),
	}
}

func summarizeGroups(rows []resultMetrics, dimension GroupDimension) []GroupSummary {
	type bucket struct {
		summary GroupSummary
		acc     metricsAccumulator
	}
	buckets := map[string]*bucket{}
	for _, row := range rows {
		key, summary := groupKey(row.Result, dimension)
		if key == "" {
			continue
		}
		current, exists := buckets[key]
		if !exists {
			current = &bucket{summary: summary, acc: newMetricsAccumulator()}
			buckets[key] = current
		}
		current.acc.add(row)
	}

	out := make([]GroupSummary, 0, len(buckets))
	for _, bucket := range buckets {
		bucket.summary.Metrics = bucket.acc.metrics()
		out = append(out, bucket.summary)
	}
	sort.Slice(out, func(i, j int) bool {
		return groupSortKey(out[i]) < groupSortKey(out[j])
	})
	return out
}

func groupKey(result domain.Result, dimension GroupDimension) (string, GroupSummary) {
	switch dimension {
	case GroupProvider:
		key := strconv.FormatUint(result.ProviderID, 10)
		return key, GroupSummary{Dimension: dimension, Key: key, ProviderID: result.ProviderID}
	case GroupModel:
		key := strconv.FormatUint(result.ModelID, 10)
		return key, GroupSummary{Dimension: dimension, Key: key, ModelID: result.ModelID}
	case GroupCapability:
		key := string(result.Capability)
		return key, GroupSummary{Dimension: dimension, Key: key, Capability: result.Capability}
	default:
		return "", GroupSummary{}
	}
}

func groupSortKey(group GroupSummary) string {
	switch group.Dimension {
	case GroupProvider:
		return fmt.Sprintf("%020d", group.ProviderID)
	case GroupModel:
		return fmt.Sprintf("%020d", group.ModelID)
	default:
		return group.Key
	}
}

type metricsAccumulator struct {
	total                 int
	passed                int
	failed                int
	errorCount            int
	skipped               int
	canceled              int
	timedOut              int
	latencies             []int64
	totalCost             float64
	unavailableCostCount  int
	unavailableUsageCount int
	errorDistribution     map[domain.ErrorClass]int
}

func newMetricsAccumulator() metricsAccumulator {
	return metricsAccumulator{errorDistribution: map[domain.ErrorClass]int{}}
}

func (a *metricsAccumulator) add(row resultMetrics) {
	a.total++
	switch row.Result.Status {
	case domain.ResultPassed:
		a.passed++
	case domain.ResultFailed:
		a.failed++
	case domain.ResultError:
		a.errorCount++
	case domain.ResultSkipped:
		a.skipped++
	case domain.ResultCanceled:
		a.canceled++
	case domain.ResultTimedOut:
		a.timedOut++
	}
	if row.Result.LatencyMillis != nil {
		a.latencies = append(a.latencies, *row.Result.LatencyMillis)
	}
	if row.HasCost {
		if row.Cost.Unavailable || row.Cost.Amount == nil {
			a.unavailableCostCount++
		} else {
			a.totalCost += *row.Cost.Amount
		}
	}
	if row.HasUsage && row.Usage.Unavailable {
		a.unavailableUsageCount++
	}
	if row.Result.ErrorClass != nil {
		a.errorDistribution[*row.Result.ErrorClass]++
	}
}

func (a metricsAccumulator) metrics() Metrics {
	metrics := Metrics{
		Total:                 a.total,
		Passed:                a.passed,
		Failed:                a.failed,
		Error:                 a.errorCount,
		Skipped:               a.skipped,
		Canceled:              a.canceled,
		TimedOut:              a.timedOut,
		TotalCost:             a.totalCost,
		UnavailableCostCount:  a.unavailableCostCount,
		UnavailableUsageCount: a.unavailableUsageCount,
		ErrorDistribution:     copyErrorDistribution(a.errorDistribution),
		TopErrorClasses:       topErrorClasses(a.errorDistribution),
	}
	if a.total > 0 {
		metrics.PassRate = float64(a.passed) / float64(a.total)
	}
	if len(a.latencies) > 0 {
		metrics.AverageLatencyMillis = float64Ptr(averageLatency(a.latencies))
		metrics.P95LatencyMillis = float64Ptr(p95Latency(a.latencies))
	}
	return metrics
}

func averageLatency(latencies []int64) float64 {
	var total int64
	for _, latency := range latencies {
		total += latency
	}
	return float64(total) / float64(len(latencies))
}

func p95Latency(latencies []int64) float64 {
	sorted := append([]int64(nil), latencies...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := int(math.Ceil(0.95*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return float64(sorted[index])
}

func topErrorClasses(distribution map[domain.ErrorClass]int) []ErrorClassCount {
	out := make([]ErrorClassCount, 0, len(distribution))
	for class, count := range distribution {
		out = append(out, ErrorClassCount{ErrorClass: class, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].ErrorClass < out[j].ErrorClass
	})
	if len(out) > topErrorClassLimit {
		return out[:topErrorClassLimit]
	}
	return out
}

func copyErrorDistribution(in map[domain.ErrorClass]int) map[domain.ErrorClass]int {
	out := make(map[domain.ErrorClass]int, len(in))
	for class, count := range in {
		out[class] = count
	}
	return out
}

func compareGroupSummaries(base map[GroupDimension][]GroupSummary, candidate map[GroupDimension][]GroupSummary) map[GroupDimension][]GroupComparison {
	out := map[GroupDimension][]GroupComparison{}
	for _, dimension := range []GroupDimension{GroupProvider, GroupModel, GroupCapability} {
		baseByKey := groupSummaryMap(base[dimension])
		candidateByKey := groupSummaryMap(candidate[dimension])
		keys := unionGroupKeys(baseByKey, candidateByKey)
		comparisons := make([]GroupComparison, 0, len(keys))
		for _, key := range keys {
			comparison := GroupComparison{
				Dimension:              dimension,
				Key:                    key,
				ErrorDistributionDelta: map[domain.ErrorClass]int{},
			}
			if baseGroup, ok := baseByKey[key]; ok {
				copy := baseGroup
				comparison.Base = &copy
			}
			if candidateGroup, ok := candidateByKey[key]; ok {
				copy := candidateGroup
				comparison.Candidate = &copy
			}
			if comparison.Base != nil && comparison.Candidate != nil {
				comparison.PassRateDelta = float64Ptr(comparison.Candidate.PassRate - comparison.Base.PassRate)
				comparison.AverageLatencyDelta = pointerDelta(comparison.Base.AverageLatencyMillis, comparison.Candidate.AverageLatencyMillis)
				comparison.P95LatencyDelta = pointerDelta(comparison.Base.P95LatencyMillis, comparison.Candidate.P95LatencyMillis)
				comparison.TotalCostDelta = float64Ptr(comparison.Candidate.TotalCost - comparison.Base.TotalCost)
				comparison.ErrorDistributionDelta = errorDistributionDelta(comparison.Base.ErrorDistribution, comparison.Candidate.ErrorDistribution)
			}
			comparisons = append(comparisons, comparison)
		}
		out[dimension] = comparisons
	}
	return out
}

func groupSummaryMap(groups []GroupSummary) map[string]GroupSummary {
	out := map[string]GroupSummary{}
	for _, group := range groups {
		out[group.Key] = group
	}
	return out
}

func unionGroupKeys(base map[string]GroupSummary, candidate map[string]GroupSummary) []string {
	seen := map[string]struct{}{}
	for key := range base {
		seen[key] = struct{}{}
	}
	for key := range candidate {
		seen[key] = struct{}{}
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func pointerDelta(base *float64, candidate *float64) *float64 {
	if base == nil || candidate == nil {
		return nil
	}
	return float64Ptr(*candidate - *base)
}

func errorDistributionDelta(base map[domain.ErrorClass]int, candidate map[domain.ErrorClass]int) map[domain.ErrorClass]int {
	out := map[domain.ErrorClass]int{}
	for class, count := range candidate {
		out[class] += count
	}
	for class, count := range base {
		out[class] -= count
	}
	return out
}

func resultMap(rows []resultMetrics) map[ResultKey]resultMetrics {
	out := map[ResultKey]resultMetrics{}
	for _, row := range rows {
		out[resultKey(row.Result)] = row
	}
	return out
}

func resultKey(result domain.Result) ResultKey {
	return ResultKey{
		TestCaseID:    result.TestCaseID,
		ProviderKeyID: result.ProviderKeyID,
		ModelID:       result.ModelID,
		Capability:    result.Capability,
	}
}

func resultIdentity(row resultMetrics) ResultIdentity {
	identity := ResultIdentity{
		Key:              resultKey(row.Result),
		ResultID:         row.Result.ID,
		RunID:            row.Result.RunID,
		ProviderID:       row.Result.ProviderID,
		ProviderKeyID:    row.Result.ProviderKeyID,
		ModelID:          row.Result.ModelID,
		TestCaseID:       row.Result.TestCaseID,
		Capability:       row.Result.Capability,
		Status:           row.Result.Status,
		ErrorClass:       row.Result.ErrorClass,
		LatencyMillis:    row.Result.LatencyMillis,
		CostUnavailable:  row.HasCost && row.Cost.Unavailable,
		UsageUnavailable: row.HasUsage && row.Usage.Unavailable,
	}
	if amount, currency, ok := availableCost(row); ok {
		identity.CostAmount = float64Ptr(amount)
		identity.CostCurrency = currency
	} else if row.HasCost {
		identity.CostCurrency = row.Cost.Currency
	}
	return identity
}

func isPassing(status domain.ResultStatus) bool {
	return status == domain.ResultPassed
}

func isFailing(status domain.ResultStatus) bool {
	switch status {
	case domain.ResultFailed, domain.ResultError, domain.ResultTimedOut:
		return true
	default:
		return false
	}
}

func latencyDrift(change ResultChange, base resultMetrics, candidate resultMetrics) (MetricDrift, bool) {
	if base.Result.LatencyMillis == nil || candidate.Result.LatencyMillis == nil {
		return MetricDrift{}, false
	}
	baseValue := float64(*base.Result.LatencyMillis)
	candidateValue := float64(*candidate.Result.LatencyMillis)
	if baseValue == candidateValue {
		return MetricDrift{}, false
	}
	return newMetricDrift(change, "latency_millis", baseValue, candidateValue, ""), true
}

func costDrift(change ResultChange, base resultMetrics, candidate resultMetrics) (MetricDrift, bool) {
	baseAmount, baseCurrency, ok := availableCost(base)
	if !ok {
		return MetricDrift{}, false
	}
	candidateAmount, candidateCurrency, ok := availableCost(candidate)
	if !ok || baseCurrency != candidateCurrency || baseAmount == candidateAmount {
		return MetricDrift{}, false
	}
	return newMetricDrift(change, "cost", baseAmount, candidateAmount, baseCurrency), true
}

func availableCost(row resultMetrics) (float64, string, bool) {
	if !row.HasCost || row.Cost.Unavailable || row.Cost.Amount == nil {
		return 0, "", false
	}
	currency := row.Cost.Currency
	if currency == "" {
		currency = "USD"
	}
	return *row.Cost.Amount, currency, true
}

func newMetricDrift(change ResultChange, metric string, baseValue float64, candidateValue float64, currency string) MetricDrift {
	delta := candidateValue - baseValue
	direction := "increased"
	if delta < 0 {
		direction = "decreased"
	}
	drift := MetricDrift{
		Key:            change.Key,
		Metric:         metric,
		Base:           change.Base,
		Candidate:      change.Candidate,
		BaseValue:      baseValue,
		CandidateValue: candidateValue,
		Delta:          delta,
		Direction:      direction,
		Currency:       currency,
	}
	if baseValue != 0 {
		drift.PercentChange = float64Ptr(delta / baseValue)
	}
	return drift
}

func capabilityDriftGroups(changes []ResultChange, baseRows []resultMetrics, candidateRows []resultMetrics) []CapabilityDriftGroup {
	groups := map[capabilityDriftKey]*CapabilityDriftGroup{}
	for _, change := range changes {
		key := capabilityDriftKey{
			providerID:    change.Candidate.ProviderID,
			providerKeyID: change.Key.ProviderKeyID,
			modelID:       change.Key.ModelID,
			capability:    change.Key.Capability,
		}
		group, exists := groups[key]
		if !exists {
			group = &CapabilityDriftGroup{
				ProviderID:        key.providerID,
				ProviderKeyID:     key.providerKeyID,
				ModelID:           key.modelID,
				Capability:        key.capability,
				ErrorDistribution: map[domain.ErrorClass]int{},
			}
			groups[key] = group
		}
		group.Affected = append(group.Affected, change)
		if change.Candidate.ErrorClass != nil {
			group.ErrorDistribution[*change.Candidate.ErrorClass]++
		}
	}

	baseRates := capabilityGroupPassRates(baseRows)
	candidateRates := capabilityGroupPassRates(candidateRows)
	out := make([]CapabilityDriftGroup, 0, len(groups))
	for key, group := range groups {
		group.BasePassRate = baseRates[key]
		group.CandidatePassRate = candidateRates[key]
		sortChanges(group.Affected)
		out = append(out, *group)
	}
	sort.Slice(out, func(i, j int) bool {
		return capabilityDriftSortKey(out[i]) < capabilityDriftSortKey(out[j])
	})
	return out
}

func capabilityGroupPassRates(rows []resultMetrics) map[capabilityDriftKey]float64 {
	type counts struct {
		total  int
		passed int
	}
	countsByKey := map[capabilityDriftKey]counts{}
	for _, row := range rows {
		k := capabilityDriftKey{
			providerID:    row.Result.ProviderID,
			providerKeyID: row.Result.ProviderKeyID,
			modelID:       row.Result.ModelID,
			capability:    row.Result.Capability,
		}
		current := countsByKey[k]
		current.total++
		if row.Result.Status == domain.ResultPassed {
			current.passed++
		}
		countsByKey[k] = current
	}
	out := map[capabilityDriftKey]float64{}
	for key, counts := range countsByKey {
		if counts.total > 0 {
			out[key] = float64(counts.passed) / float64(counts.total)
		}
	}
	return out
}

func capabilityDriftSortKey(group CapabilityDriftGroup) string {
	return fmt.Sprintf("%020d:%020d:%020d:%s", group.ProviderID, group.ProviderKeyID, group.ModelID, group.Capability)
}

func sortComparison(comparison *RunComparison) {
	sortChanges(comparison.NewlyFailing)
	sortChanges(comparison.NewlyPassing)
	sortIdentities(comparison.Missing)
	sortIdentities(comparison.Added)
	sortDrifts(comparison.LatencyDrifts)
	sortDrifts(comparison.CostDrifts)
}

func sortChanges(changes []ResultChange) {
	sort.Slice(changes, func(i, j int) bool {
		return changes[i].Key.String() < changes[j].Key.String()
	})
}

func sortIdentities(identities []ResultIdentity) {
	sort.Slice(identities, func(i, j int) bool {
		return identities[i].Key.String() < identities[j].Key.String()
	})
}

func sortDrifts(drifts []MetricDrift) {
	sort.Slice(drifts, func(i, j int) bool {
		return drifts[i].Key.String() < drifts[j].Key.String()
	})
}

func float64Ptr(value float64) *float64 {
	return &value
}
