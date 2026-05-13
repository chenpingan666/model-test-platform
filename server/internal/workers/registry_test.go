package workers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/datatypes"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"model-test-platform/server/internal/adapters"
	artifactstore "model-test-platform/server/internal/artifacts"
	"model-test-platform/server/internal/circuit"
	"model-test-platform/server/internal/domain"
	"model-test-platform/server/internal/ratelimit"
	"model-test-platform/server/internal/routing"
)

type workerFakeAdapter struct {
	id          string
	protocols   []domain.ProtocolType
	caps        []domain.Capability
	invoked     bool
	streamed    bool
	created     bool
	polled      bool
	result      adapters.InvokeResult
	err         error
	create      adapters.TaskCreateResult
	createErr   error
	poll        adapters.TaskPollResult
	pollErr     error
	artifacts   []adapters.ArtifactResult
	artifactErr error
	keyCheck    adapters.KeyCheckResult
	keyCheckErr error
	probe       adapters.ProbeResult
	probeErr    error
	requestBody map[string]any
}

type fakeRateLimiter struct {
	decision ratelimit.Decision
	err      error
	calls    []string
}

func (f *fakeRateLimiter) Allow(_ context.Context, scope string, _ uint64, _ datatypes.JSONMap) (ratelimit.Decision, error) {
	f.calls = append(f.calls, scope)
	if f.err != nil {
		return ratelimit.Decision{}, f.err
	}
	if !f.decision.Allowed {
		return f.decision, nil
	}
	return ratelimit.Decision{Allowed: true}, nil
}

type fakeRunJobRequeuer struct {
	called bool
	delay  time.Duration
}

func (f *fakeRunJobRequeuer) RequeueRunJob(_ context.Context, _ uint64, _ uint64, _ string, delay time.Duration) error {
	f.called = true
	f.delay = delay
	return nil
}

type fakePollRequeuer struct {
	called  bool
	payload PollAsyncPayload
	delay   time.Duration
}

func (f *fakePollRequeuer) RequeuePollAsync(_ context.Context, payload PollAsyncPayload, delay time.Duration) error {
	f.called = true
	f.payload = payload
	f.delay = delay
	return nil
}

type fakeCircuitRecorder struct {
	calls []fakeCircuitCall
}

type fakeCircuitCall struct {
	scope      string
	id         uint64
	errorClass domain.ErrorClass
}

func (f *fakeCircuitRecorder) RecordOutcome(_ context.Context, scope string, id uint64, errorClass domain.ErrorClass, _ int) error {
	f.calls = append(f.calls, fakeCircuitCall{scope: scope, id: id, errorClass: errorClass})
	return nil
}

type fakeSecretResolver struct {
	value string
	err   error
}

func (f fakeSecretResolver) ResolveProviderKey(context.Context, uint64) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if f.value == "" {
		return "sk-test", nil
	}
	return f.value, nil
}

type workerRunFixture struct {
	RunID       uint64
	JobID       uint64
	AttemptID   uint64
	AsyncTaskID uint64
	TestCaseID  uint64
	ModelID     uint64
	ProviderID  uint64
	ProviderKey uint64
}

func markWorkerProviderProtocol(t *testing.T, db *gorm.DB, fixture workerRunFixture, protocol domain.ProtocolType) {
	t.Helper()
	if err := db.Model(&domain.Provider{}).Where("id = ?", fixture.ProviderID).Update("protocol", protocol).Error; err != nil {
		t.Fatalf("mark provider protocol: %v", err)
	}
}

func (f *workerFakeAdapter) ID() string { return f.id }

func (f *workerFakeAdapter) Protocols() []domain.ProtocolType {
	return f.protocols
}

func (f *workerFakeAdapter) Capabilities() []domain.Capability {
	return f.caps
}

func (f *workerFakeAdapter) CheckKey(context.Context, adapters.KeyCheckRequest) (adapters.KeyCheckResult, error) {
	return f.keyCheck, f.keyCheckErr
}

func (f *workerFakeAdapter) ListModels(context.Context, adapters.ListModelsRequest) (adapters.ListModelsResult, error) {
	return adapters.ListModelsResult{}, nil
}

func (f *workerFakeAdapter) Probe(context.Context, adapters.ProbeRequest) (adapters.ProbeResult, error) {
	return f.probe, f.probeErr
}

func (f *workerFakeAdapter) Invoke(_ context.Context, req adapters.InvokeRequest) (adapters.InvokeResult, error) {
	f.invoked = true
	f.requestBody = req.RequestBody
	return f.result, f.err
}

func (f *workerFakeAdapter) InvokeStream(context.Context, adapters.InvokeRequest, adapters.StreamEventSink) (adapters.InvokeResult, error) {
	f.streamed = true
	return f.result, f.err
}

func (f *workerFakeAdapter) CreateTask(_ context.Context, req adapters.InvokeRequest) (adapters.TaskCreateResult, error) {
	f.created = true
	f.requestBody = req.RequestBody
	return f.create, f.createErr
}

func (f *workerFakeAdapter) PollTask(context.Context, adapters.TaskPollRequest) (adapters.TaskPollResult, error) {
	f.polled = true
	return f.poll, f.pollErr
}

func (f *workerFakeAdapter) DownloadArtifacts(context.Context, adapters.ArtifactRequest) ([]adapters.ArtifactResult, error) {
	return f.artifacts, f.artifactErr
}

type fakeArtifactStore struct {
	puts int
	keys []string
}

func (f *fakeArtifactStore) Put(_ context.Context, req artifactstore.PutRequest) (artifactstore.PutResult, error) {
	f.puts++
	f.keys = append(f.keys, req.Key)
	body := req.Body
	if body == nil {
		body = bytes.NewReader(nil)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return artifactstore.PutResult{}, err
	}
	return artifactstore.PutResult{
		ObjectURI: fmt.Sprintf("artifact://test/%s", req.Key),
		SizeBytes: int64(len(data)),
		Checksum:  fmt.Sprintf("sha256:%d", len(data)),
	}, nil
}

func (f *fakeArtifactStore) Get(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(nil)), nil
}

func newWorkerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(domain.AllModels()...); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

func seedWorkerRunFixture(t *testing.T, db *gorm.DB, capability domain.Capability) workerRunFixture {
	t.Helper()
	suffix := strings.NewReplacer("/", "-", " ", "-", "_", "-").Replace(t.Name())
	provider := domain.Provider{
		Name:          fmt.Sprintf("test-provider-%s-%s", capability, suffix),
		DisplayName:   "Test Provider",
		Protocol:      domain.ProtocolOpenAICompatible,
		BaseURL:       "https://example.test",
		TimeoutMillis: 30000,
		Status:        domain.StatusActive,
		HealthStatus:  domain.HealthHealthy,
	}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{
		ProviderID:     provider.ID,
		Name:           "test-key",
		KeyCiphertext:  []byte("cipher"),
		KeyNonce:       []byte("nonce"),
		KeyFingerprint: fmt.Sprintf("fingerprint-%s-%s", capability, suffix),
		Status:         domain.StatusActive,
		HealthStatus:   domain.HealthHealthy,
	}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed provider key: %v", err)
	}
	model := domain.Model{
		ProviderID:  provider.ID,
		ExternalID:  fmt.Sprintf("model-%s-%s", capability, suffix),
		DisplayName: "Model",
		Status:      domain.StatusActive,
	}
	if err := db.Create(&model).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	testCase := domain.TestCase{
		Name:          fmt.Sprintf("case-%s-%s", capability, suffix),
		Capability:    capability,
		Status:        domain.StatusActive,
		TimeoutMillis: 30000,
		CostWeight:    1,
	}
	if err := db.Create(&testCase).Error; err != nil {
		t.Fatalf("seed test case: %v", err)
	}
	run := domain.Run{
		SuiteID:        1,
		SuiteVersionID: 1,
		Name:           "test run",
		Status:         domain.RunPending,
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatalf("seed run: %v", err)
	}
	job := domain.Job{
		RunID:             run.ID,
		SuiteID:           run.SuiteID,
		SuiteVersionID:    run.SuiteVersionID,
		TestCaseID:        testCase.ID,
		TestCaseVersionID: 0,
		ProviderID:        provider.ID,
		ProviderKeyID:     key.ID,
		ModelID:           model.ID,
		Capability:        capability,
		Status:            domain.JobQueued,
		Queue:             QueueDefault,
		IdempotencyKey:    fmt.Sprintf("job-%s-%s", capability, suffix),
		MaxAttempts:       3,
	}
	if err := db.Create(&job).Error; err != nil {
		t.Fatalf("seed job: %v", err)
	}
	return workerRunFixture{
		RunID:       run.ID,
		JobID:       job.ID,
		TestCaseID:  testCase.ID,
		ModelID:     model.ID,
		ProviderID:  provider.ID,
		ProviderKey: key.ID,
	}
}

func seedPollingAsyncFixture(t *testing.T, db *gorm.DB, capability domain.Capability, deadlineAt time.Time) workerRunFixture {
	t.Helper()
	fixture := seedWorkerRunFixture(t, db, capability)
	startedAt := time.Now().UTC().Add(-time.Minute)
	if err := db.Model(&domain.Run{}).Where("id = ?", fixture.RunID).Updates(map[string]any{
		"status":       domain.RunRunning,
		"total_jobs":   1,
		"polling_jobs": 1,
		"started_at":   &startedAt,
	}).Error; err != nil {
		t.Fatalf("mark run polling: %v", err)
	}
	if err := db.Model(&domain.Job{}).Where("id = ?", fixture.JobID).Updates(map[string]any{
		"status":        domain.JobPolling,
		"attempt_count": 1,
		"started_at":    &startedAt,
	}).Error; err != nil {
		t.Fatalf("mark job polling: %v", err)
	}
	attempt := domain.Attempt{
		RunID:         fixture.RunID,
		JobID:         fixture.JobID,
		AttemptNo:     1,
		ProviderID:    fixture.ProviderID,
		ProviderKeyID: fixture.ProviderKey,
		ModelID:       fixture.ModelID,
		TestCaseID:    fixture.TestCaseID,
		Capability:    capability,
		AdapterID:     "fake-async",
		Status:        domain.ResultError,
		StartedAt:     startedAt,
	}
	if err := db.Create(&attempt).Error; err != nil {
		t.Fatalf("seed attempt: %v", err)
	}
	nextPollAt := time.Now().UTC()
	asyncTask := domain.AsyncTask{
		RunID:            fixture.RunID,
		JobID:            fixture.JobID,
		AttemptID:        attempt.ID,
		ProviderID:       fixture.ProviderID,
		ProviderKeyID:    fixture.ProviderKey,
		ModelID:          fixture.ModelID,
		AdapterID:        "fake-async",
		UpstreamTaskID:   "upstream-" + t.Name(),
		Status:           domain.AsyncTaskProcessing,
		NextPollAt:       &nextPollAt,
		DeadlineAt:       &deadlineAt,
		ProviderMetadata: datatypes.JSONMap{},
	}
	if err := db.Create(&asyncTask).Error; err != nil {
		t.Fatalf("seed async task: %v", err)
	}
	fixture.AttemptID = attempt.ID
	fixture.AsyncTaskID = asyncTask.ID
	return fixture
}

func TestRunKeyCheckPassedActivatesProviderKey(t *testing.T) {
	db := newWorkerTestDB(t)
	suffix := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
	provider := domain.Provider{
		Name:          "keycheck-provider-" + suffix,
		DisplayName:   "Key Check Provider",
		Protocol:      domain.ProtocolOpenAICompatible,
		BaseURL:       "https://example.test",
		TimeoutMillis: 30000,
		Status:        domain.StatusPending,
		HealthStatus:  domain.HealthUnknown,
	}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{
		ProviderID:     provider.ID,
		Name:           "key",
		KeyCiphertext:  []byte("cipher"),
		KeyNonce:       []byte("nonce"),
		KeyFingerprint: "keycheck-pass-" + suffix,
		Status:         domain.StatusPending,
		HealthStatus:   domain.HealthUnknown,
	}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed provider key: %v", err)
	}
	adapter := &workerFakeAdapter{
		id:        "fake-keycheck-pass",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		keyCheck: adapters.KeyCheckResult{
			Status:      "passed",
			Health:      domain.HealthHealthy,
			ModelIDs:    []string{"gpt-test"},
			Permissions: map[string]any{"list_models": true},
		},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}

	if err := handler.runKeyCheck(context.Background(), KeyCheckPayload{ProviderID: provider.ID, ProviderKeyID: key.ID}); err != nil {
		t.Fatalf("runKeyCheck returned error: %v", err)
	}

	var updatedKey domain.ProviderKey
	if err := db.First(&updatedKey, key.ID).Error; err != nil {
		t.Fatalf("load provider key: %v", err)
	}
	if updatedKey.Status != domain.StatusActive || updatedKey.HealthStatus != domain.HealthHealthy || updatedKey.LastCheckStatus != "passed" || updatedKey.LastCheckedAt == nil {
		t.Fatalf("provider key = %#v, want active healthy passed check", updatedKey)
	}
	var updatedProvider domain.Provider
	if err := db.First(&updatedProvider, provider.ID).Error; err != nil {
		t.Fatalf("load provider: %v", err)
	}
	if updatedProvider.Status != domain.StatusActive || updatedProvider.HealthStatus != domain.HealthHealthy {
		t.Fatalf("provider = %#v, want active healthy", updatedProvider)
	}
	var check domain.KeyCheck
	if err := db.Where("provider_key_id = ?", key.ID).First(&check).Error; err != nil {
		t.Fatalf("load key check: %v", err)
	}
	if check.Status != "passed" || check.AvailableModelCount != 1 {
		t.Fatalf("key check = %#v, want passed with one model", check)
	}
}

func TestRunKeyCheckFailedDoesNotActivateProviderKey(t *testing.T) {
	db := newWorkerTestDB(t)
	suffix := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
	provider := domain.Provider{
		Name:          "keycheck-failed-provider-" + suffix,
		DisplayName:   "Key Check Provider",
		Protocol:      domain.ProtocolOpenAICompatible,
		BaseURL:       "https://example.test",
		TimeoutMillis: 30000,
		Status:        domain.StatusPending,
		HealthStatus:  domain.HealthUnknown,
	}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{
		ProviderID:     provider.ID,
		Name:           "key",
		KeyCiphertext:  []byte("cipher"),
		KeyNonce:       []byte("nonce"),
		KeyFingerprint: "keycheck-failed-" + suffix,
		Status:         domain.StatusPending,
		HealthStatus:   domain.HealthUnknown,
	}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed provider key: %v", err)
	}
	adapter := &workerFakeAdapter{
		id:        "fake-keycheck-failed",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		keyCheck: adapters.KeyCheckResult{
			Status:     "failed",
			Health:     domain.HealthUnhealthy,
			ErrorClass: domain.ErrorConfigAuth,
			Message:    "invalid api key",
		},
		keyCheckErr: errors.New("invalid api key"),
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}

	if err := handler.runKeyCheck(context.Background(), KeyCheckPayload{ProviderID: provider.ID, ProviderKeyID: key.ID}); err != nil {
		t.Fatalf("runKeyCheck returned error: %v", err)
	}

	var updatedKey domain.ProviderKey
	if err := db.First(&updatedKey, key.ID).Error; err != nil {
		t.Fatalf("load provider key: %v", err)
	}
	if updatedKey.Status != domain.StatusPending || updatedKey.HealthStatus != domain.HealthUnhealthy || updatedKey.LastCheckStatus != "failed" || updatedKey.LastCheckError != "invalid api key" {
		t.Fatalf("provider key = %#v, want pending unhealthy failed check", updatedKey)
	}
	var updatedProvider domain.Provider
	if err := db.First(&updatedProvider, provider.ID).Error; err != nil {
		t.Fatalf("load provider: %v", err)
	}
	if updatedProvider.Status != domain.StatusPending || updatedProvider.HealthStatus != domain.HealthUnhealthy {
		t.Fatalf("provider = %#v, want pending unhealthy", updatedProvider)
	}
}

func TestInvokeAdapterDispatchesSyncAndStream(t *testing.T) {
	adapter := &workerFakeAdapter{
		id:        "fake",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat, domain.CapabilityChatStream},
		result:    adapters.InvokeResult{Content: "ok"},
	}

	if _, err := invokeAdapter(context.Background(), adapter, domain.CapabilityChat, routing.Snapshot{InvocationMode: domain.InvocationModeSync}, adapters.InvokeRequest{}); err != nil {
		t.Fatalf("sync invoke failed: %v", err)
	}
	if !adapter.invoked {
		t.Fatal("sync invoke was not dispatched")
	}

	if _, err := invokeAdapter(context.Background(), adapter, domain.CapabilityChatStream, routing.Snapshot{InvocationMode: domain.InvocationModeStream}, adapters.InvokeRequest{}); err != nil {
		t.Fatalf("stream invoke failed: %v", err)
	}
	if !adapter.streamed {
		t.Fatal("stream invoke was not dispatched")
	}
}

func TestResultStatusFromInvoke(t *testing.T) {
	status, jobStatus := resultStatusFromInvoke(nil, adapters.InvokeResult{})
	if status != domain.ResultPassed || jobStatus != domain.JobPassed {
		t.Fatalf("success status = %s/%s, want passed/passed", status, jobStatus)
	}

	status, jobStatus = resultStatusFromInvoke(errors.New("boom"), adapters.InvokeResult{ErrorClass: domain.ErrorCapabilityUnsupported})
	if status != domain.ResultSkipped || jobStatus != domain.JobSkipped {
		t.Fatalf("unsupported status = %s/%s, want skipped/skipped", status, jobStatus)
	}

	status, jobStatus = resultStatusFromInvoke(errors.New("boom"), adapters.InvokeResult{ErrorClass: domain.ErrorUpstream5xx})
	if status != domain.ResultError || jobStatus != domain.JobFailed {
		t.Fatalf("error status = %s/%s, want error/failed", status, jobStatus)
	}
}

func TestOutputAndMetricHelpers(t *testing.T) {
	latency := durationMillisPtr(1200 * time.Millisecond)
	if latency == nil || *latency != 1200 {
		t.Fatalf("latency millis = %v, want 1200", latency)
	}
	if durationMillisPtr(0) != nil {
		t.Fatal("zero duration should not produce a pointer")
	}

	statusCode := statusCodePtr(200)
	if statusCode == nil || *statusCode != 200 {
		t.Fatalf("status code = %v, want 200", statusCode)
	}
	if statusCodePtr(0) != nil {
		t.Fatal("zero status code should not produce a pointer")
	}

	summary := outputSummary(adapters.InvokeResult{Content: "pong", StatusCode: 200})
	if summary["content"] != "pong" || summary["status_code"] != 200 {
		t.Fatalf("unexpected output summary: %#v", summary)
	}

	metrics := streamMetricsMap(adapters.StreamMetrics{EventCount: 2, PartialContent: "po"})
	if metrics["event_count"] != 2 || metrics["partial_content"] != "po" {
		t.Fatalf("unexpected stream metrics: %#v", metrics)
	}
}

func TestResultSummaryIncludesAssertionSummary(t *testing.T) {
	assertions := map[string]any{"status": "failed", "failed": 1}
	summary := resultSummaryMap(adapters.InvokeResult{
		Content:       "pong",
		StreamMetrics: adapters.StreamMetrics{EventCount: 2, Interrupted: true, PartialContent: "po"},
	}, assertions)
	if summary["content"] != "pong" {
		t.Fatalf("content = %v, want pong", summary["content"])
	}
	if summary["assertions"] == nil {
		t.Fatalf("expected assertion summary: %#v", summary)
	}
	streamMetrics, ok := summary["stream_metrics"].(datatypes.JSONMap)
	if !ok || streamMetrics["partial_content"] != "po" {
		t.Fatalf("expected stream metrics summary: %#v", summary)
	}
}

func TestAllowsErrorAssertionsRequiresExplicitErrorOrStatusAssertion(t *testing.T) {
	if allowsErrorAssertions([]domain.Assertion{{Kind: "contains"}}) {
		t.Fatal("content assertions should not allow invoke errors to pass")
	}
	if !allowsErrorAssertions([]domain.Assertion{{Kind: "error_class"}}) {
		t.Fatal("error_class assertion should allow negative error expectations")
	}
	if !allowsErrorAssertions([]domain.Assertion{{Kind: "status_code"}}) {
		t.Fatal("status_code assertion should allow negative status expectations")
	}
}

func TestArtifactEvidenceAndRefsMap(t *testing.T) {
	refs := []adapters.ArtifactRef{
		{ID: "a1", Kind: domain.ArtifactImage, MIMEType: "image/png", SizeBytes: 12, Checksum: "abc", SourceURL: "https://example.test/image.png"},
	}
	evidence := artifactEvidence(refs)
	if len(evidence) != 1 || evidence[0].Kind != string(domain.ArtifactImage) {
		t.Fatalf("unexpected evidence: %#v", evidence)
	}
	refMap := artifactRefsMap(refs)
	items, ok := refMap["artifacts"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("unexpected artifact refs: %#v", refMap)
	}
}

func TestHasUsageDetectsUnavailableUsage(t *testing.T) {
	if hasUsage(adapters.Usage{}) {
		t.Fatal("empty usage should be unavailable")
	}
	total := int64(0)
	if !hasUsage(adapters.Usage{TotalTokens: &total}) {
		t.Fatal("present zero token pointer should count as usage")
	}
	if !hasUsage(adapters.Usage{Details: map[string]any{"provider": "reported"}}) {
		t.Fatal("provider details should count as usage")
	}
}

func TestRunJobSyncSuccessPersistsAttemptResultAndRunCounts(t *testing.T) {
	db := newWorkerTestDB(t)
	totalTokens := int64(3)
	adapter := &workerFakeAdapter{
		id:        "fake-sync",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		result: adapters.InvokeResult{
			StatusCode: 200,
			Content:    "pong",
			Usage:      adapters.Usage{TotalTokens: &totalTokens},
			Latency:    120 * time.Millisecond,
			RawResponse: map[string]any{
				"ok": true,
			},
		},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	if err := db.Create(&domain.Assertion{
		OwnerType: "test_case",
		OwnerID:   fixture.TestCaseID,
		Kind:      "contains",
		Path:      "content",
		Expected:  datatypes.JSON(`"pong"`),
	}).Error; err != nil {
		t.Fatalf("seed assertion: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if !adapter.invoked {
		t.Fatal("sync adapter was not invoked")
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if job.Status != domain.JobPassed || job.AttemptCount != 1 {
		t.Fatalf("job status/count = %s/%d, want passed/1", job.Status, job.AttemptCount)
	}
	var run domain.Run
	if err := db.First(&run, fixture.RunID).Error; err != nil {
		t.Fatalf("load run: %v", err)
	}
	if run.PassedJobs != 1 || run.FailedJobs != 0 || run.Status != domain.RunFinished {
		t.Fatalf("run = status %s passed %d failed %d, want finished 1/0", run.Status, run.PassedJobs, run.FailedJobs)
	}
	var attempt domain.Attempt
	if err := db.Where("job_id = ?", fixture.JobID).First(&attempt).Error; err != nil {
		t.Fatalf("load attempt: %v", err)
	}
	if attempt.Status != domain.ResultPassed || attempt.AdapterID != adapter.ID() {
		t.Fatalf("attempt = %#v, want passed with adapter", attempt)
	}
	if attempt.EndpointFamily != "chat_completions" || attempt.InvocationMode != domain.InvocationModeSync || attempt.ProfileSnapshot["adapterId"] == "" {
		t.Fatalf("attempt profile = family %s mode %s snapshot %#v", attempt.EndpointFamily, attempt.InvocationMode, attempt.ProfileSnapshot)
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	if result.Status != domain.ResultPassed || result.OutputSummary["content"] != "pong" {
		t.Fatalf("result = %#v, want passed pong", result)
	}
	if result.AdapterID != adapter.ID() || result.EndpointFamily != "chat_completions" || result.InvocationMode != domain.InvocationModeSync {
		t.Fatalf("result profile = adapter %s family %s mode %s", result.AdapterID, result.EndpointFamily, result.InvocationMode)
	}
	if result.AssertionSummary["status"] != "passed" {
		t.Fatalf("assertion summary = %#v, want passed", result.AssertionSummary)
	}
	var usage domain.UsageRecord
	if err := db.Where("result_id = ?", result.ID).First(&usage).Error; err != nil {
		t.Fatalf("load usage: %v", err)
	}
	if usage.TotalTokens == nil || *usage.TotalTokens != totalTokens {
		t.Fatalf("usage total = %v, want %d", usage.TotalTokens, totalTokens)
	}
	var summary domain.ResultSummary
	if err := db.Where("job_id = ?", fixture.JobID).First(&summary).Error; err != nil {
		t.Fatalf("load result summary: %v", err)
	}
	if summary.Status != domain.ResultPassed {
		t.Fatalf("summary status = %s, want passed", summary.Status)
	}
}

func TestRunJobUsesPersistedModelCallProfile(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-profile-stream",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		result:    adapters.InvokeResult{StatusCode: 200, Content: "profile ok"},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	modelID := fixture.ModelID
	profile := domain.ModelCallProfile{
		ProviderID:       fixture.ProviderID,
		ModelID:          &modelID,
		Capability:       domain.CapabilityChat,
		ProviderProtocol: domain.ProtocolOpenAICompatible,
		AdapterID:        adapter.ID(),
		EndpointFamily:   "chat_completions",
		InvocationMode:   domain.InvocationModeSync,
		RequestShape:     "openai.chat",
		OverrideSource:   "manual",
		Confidence:       "high",
		Metadata:         datatypes.JSONMap{"label": "custom route"},
	}
	if err := db.Create(&profile).Error; err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	if result.AdapterID != adapter.ID() || result.ProfileSource != "manual" {
		t.Fatalf("result route = adapter %s source %s, want persisted profile", result.AdapterID, result.ProfileSource)
	}
	metadata, _ := result.ProfileSnapshot["metadata"].(map[string]any)
	if metadata == nil {
		if jsonMap, ok := result.ProfileSnapshot["metadata"].(datatypes.JSONMap); ok {
			metadata = map[string]any(jsonMap)
		}
	}
	if fmt.Sprint(metadata["profile_record_id"]) != fmt.Sprint(profile.ID) {
		t.Fatalf("profile snapshot = %#v, want profile record id %d", result.ProfileSnapshot, profile.ID)
	}
}

func TestRunJobAssertionFailurePersistsFailedResult(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-assertion-fail",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		result:    adapters.InvokeResult{StatusCode: 200, Content: "no match"},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	if err := db.Create(&domain.Assertion{
		OwnerType: "test_case",
		OwnerID:   fixture.TestCaseID,
		Kind:      "contains",
		Path:      "content",
		Expected:  datatypes.JSON(`"pong"`),
	}).Error; err != nil {
		t.Fatalf("seed assertion: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	if result.Status != domain.ResultFailed || result.ErrorClass == nil || *result.ErrorClass != domain.ErrorAssertionFailed {
		t.Fatalf("result = status %s error %v, want failed/ASSERTION_FAILED", result.Status, result.ErrorClass)
	}
	var summary domain.ResultSummary
	if err := db.Where("job_id = ?", fixture.JobID).First(&summary).Error; err != nil {
		t.Fatalf("load summary: %v", err)
	}
	if summary.Status != domain.ResultFailed {
		t.Fatalf("summary status = %s, want failed", summary.Status)
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if job.Status != domain.JobFailed {
		t.Fatalf("job status = %s, want failed", job.Status)
	}
}

func TestRunJobSyncImageURLArtifactDownloadsAndPersists(t *testing.T) {
	db := newWorkerTestDB(t)
	assetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte("<svg/>"))
	}))
	defer assetServer.Close()
	adapter := &workerFakeAdapter{
		id:        "fake-sync-image-url",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityImage},
		result: adapters.InvokeResult{
			StatusCode: 200,
			Content:    "image artifacts: 1",
			Artifacts: []adapters.ArtifactRef{
				{ID: "image-1", Kind: domain.ArtifactImage, MIMEType: "image/svg+xml", SourceURL: assetServer.URL + "/image.svg"},
			},
			RawResponse: map[string]any{"ok": true},
		},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	store := &fakeArtifactStore{}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
		ArtifactStore:   store,
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityImage)

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if store.puts != 1 {
		t.Fatalf("artifact store puts = %d, want 1", store.puts)
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	var artifact domain.Artifact
	if err := db.Where("result_id = ?", result.ID).First(&artifact).Error; err != nil {
		t.Fatalf("load artifact: %v", err)
	}
	if artifact.ObjectURI == artifact.SourceURL || artifact.ObjectURI == "" {
		t.Fatalf("artifact object/source = %q/%q, want stored object uri", artifact.ObjectURI, artifact.SourceURL)
	}
	if artifact.MimeType != "image/svg+xml" || artifact.SizeBytes != int64(len("<svg/>")) {
		t.Fatalf("artifact = %#v, want svg metadata", artifact)
	}
	refs := result.ArtifactRefs["artifacts"].([]any)
	ref := refs[0].(map[string]any)
	if ref["object_uri"] == "" || ref["source_url"] == "" {
		t.Fatalf("artifact refs = %#v, want object and source uri", result.ArtifactRefs)
	}
}

func TestRunJobSyncImageURLArtifactDownloadFailureKeepsSourceArtifact(t *testing.T) {
	db := newWorkerTestDB(t)
	assetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "temporary provider asset error", http.StatusBadGateway)
	}))
	defer assetServer.Close()
	adapter := &workerFakeAdapter{
		id:        "fake-sync-image-url-download-fail",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityImage},
		result: adapters.InvokeResult{
			StatusCode: 200,
			Content:    "image artifacts: 1",
			Artifacts: []adapters.ArtifactRef{
				{ID: "image-1", Kind: domain.ArtifactImage, MIMEType: "image/png", SourceURL: assetServer.URL + "/image.png", Metadata: map[string]any{"download_attempts": 1}},
			},
			RawResponse: map[string]any{"ok": true},
		},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	store := &fakeArtifactStore{}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
		ArtifactStore:   store,
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityImage)
	if err := db.Create(&domain.Assertion{
		OwnerType: "test_case",
		OwnerID:   fixture.TestCaseID,
		Kind:      "artifact_exists",
		Expected:  datatypes.JSON(`{"kind":"image"}`),
	}).Error; err != nil {
		t.Fatalf("seed assertion: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if store.puts != 0 {
		t.Fatalf("artifact store puts = %d, want 0 degraded source artifact", store.puts)
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	if result.Status != domain.ResultPassed || result.ErrorClass != nil {
		t.Fatalf("result = status %s error %v, want passed without artifact download error", result.Status, result.ErrorClass)
	}
	var artifact domain.Artifact
	if err := db.Where("result_id = ?", result.ID).First(&artifact).Error; err != nil {
		t.Fatalf("load artifact: %v", err)
	}
	if artifact.ObjectURI != artifact.SourceURL || artifact.Metadata["download_degraded"] != true {
		t.Fatalf("artifact = uri %q source %q metadata %#v, want degraded source artifact", artifact.ObjectURI, artifact.SourceURL, artifact.Metadata)
	}
	refs := result.ArtifactRefs["artifacts"].([]any)
	ref := refs[0].(map[string]any)
	metadata := ref["metadata"].(map[string]any)
	if metadata["download_degraded"] != true {
		t.Fatalf("artifact refs = %#v, want degraded metadata", result.ArtifactRefs)
	}
}

func TestRunJobSyncEmbeddedArtifactPersists(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-sync-image-base64",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityImage},
		result: adapters.InvokeResult{
			StatusCode: 200,
			Content:    "image artifacts: 1",
			Artifacts: []adapters.ArtifactRef{
				{ID: "image-1", Kind: domain.ArtifactImage, MIMEType: "image/png", Body: io.NopCloser(bytes.NewBufferString("png-bytes"))},
			},
			RawResponse: map[string]any{"ok": true},
		},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	store := &fakeArtifactStore{}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
		ArtifactStore:   store,
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityImage)

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if store.puts != 1 {
		t.Fatalf("artifact store puts = %d, want 1", store.puts)
	}
	var artifact domain.Artifact
	if err := db.Where("job_id = ?", fixture.JobID).First(&artifact).Error; err != nil {
		t.Fatalf("load artifact: %v", err)
	}
	if artifact.SizeBytes != int64(len("png-bytes")) || artifact.Checksum == "" {
		t.Fatalf("artifact = %#v, want byte size and checksum", artifact)
	}
	if artifact.Metadata["body_collected"] != true {
		t.Fatalf("artifact metadata = %#v, want body_collected", artifact.Metadata)
	}
}

func TestRunJobDefaultImageRequestUsesCapabilityPrompt(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-image-default-prompt",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityImage},
		result: adapters.InvokeResult{
			StatusCode: 200,
			Content:    "image ok",
			Artifacts:  []adapters.ArtifactRef{{ID: "image-1", Kind: domain.ArtifactImage, MIMEType: "image/png"}},
		},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityImage)

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	prompt, _ := adapter.requestBody["prompt"].(string)
	if !strings.Contains(prompt, "测试图") || strings.Contains(prompt, "自然语言回答") {
		t.Fatalf("prompt = %q, want image-specific smoke prompt", prompt)
	}
	if adapter.requestBody["model"] == "" || adapter.requestBody["messages"] != nil {
		t.Fatalf("request body = %#v, want OpenAI image shape", adapter.requestBody)
	}
}

func TestRunJobProfileRequestDefaultsFillMissingFields(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-profile-request-defaults",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityImage},
		result: adapters.InvokeResult{
			StatusCode: 200,
			Content:    "image ok",
			Artifacts:  []adapters.ArtifactRef{{ID: "image-1", Kind: domain.ArtifactImage, MIMEType: "image/png"}},
		},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityImage)
	modelID := fixture.ModelID
	profile := domain.ModelCallProfile{
		ProviderID:       fixture.ProviderID,
		ModelID:          &modelID,
		Capability:       domain.CapabilityImage,
		ProviderProtocol: domain.ProtocolOpenAICompatible,
		AdapterID:        adapter.ID(),
		EndpointFamily:   "images_generations",
		InvocationMode:   domain.InvocationModeSync,
		RequestShape:     "openai.image",
		OverrideSource:   "manual",
		Confidence:       "high",
		Metadata: datatypes.JSONMap{
			"request_defaults": map[string]any{
				"size": "1024x1024",
				"n":    float64(2),
			},
		},
	}
	if err := db.Create(&profile).Error; err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	if err := db.Model(&domain.Job{}).Where("id = ?", fixture.JobID).Update("execution_hints", datatypes.JSONMap{
		"input":   "生成一张红色 OK 测试图",
		"request": map[string]any{"n": float64(1)},
	}).Error; err != nil {
		t.Fatalf("update job hints: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if adapter.requestBody["size"] != "1024x1024" {
		t.Fatalf("request body = %#v, want profile size default", adapter.requestBody)
	}
	if fmt.Sprint(adapter.requestBody["n"]) != "1" {
		t.Fatalf("request body = %#v, want runtime request override for n", adapter.requestBody)
	}
	if adapter.requestBody["prompt"] != "生成一张红色 OK 测试图" {
		t.Fatalf("request body = %#v, want runtime input prompt", adapter.requestBody)
	}
}

func TestRunJobRendersRequestTemplateWithFixtureBeforeInvoke(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-template-render",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		result:    adapters.InvokeResult{StatusCode: 200, Content: "pong"},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	prompt := domain.Fixture{Name: "prompt", Kind: "text", Content: datatypes.JSON(`"Say pong"`)}
	if err := db.Create(&prompt).Error; err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	version := domain.TestCaseVersion{
		TestCaseID: fixture.TestCaseID,
		Version:    1,
		Capability: domain.CapabilityChat,
		RequestTemplate: datatypes.JSON(`{
			"model":"{{model.external_id}}",
			"messages":[{"role":"user","content":"{{fixture.prompt.content}} on {{runtime.locale}}"}],
			"temperature":"{{runtime.temperature}}"
		}`),
		FixtureRefs:   datatypes.JSONMap{"prompt": map[string]any{"id": prompt.ID, "kind": "text"}},
		TimeoutMillis: 30000,
		CostWeight:    1,
	}
	if err := db.Create(&version).Error; err != nil {
		t.Fatalf("seed version: %v", err)
	}
	if err := db.Model(&domain.TestCase{}).Where("id = ?", fixture.TestCaseID).Update("current_version_id", version.ID).Error; err != nil {
		t.Fatalf("update case current version: %v", err)
	}
	if err := db.Model(&domain.Job{}).Where("id = ?", fixture.JobID).Updates(map[string]any{
		"test_case_version_id": version.ID,
		"execution_hints":      datatypes.JSONMap{"locale": "zh-CN", "temperature": 0.2},
	}).Error; err != nil {
		t.Fatalf("update job template version: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if !adapter.invoked {
		t.Fatal("adapter was not invoked")
	}
	if adapter.requestBody["model"] == "" || adapter.requestBody["temperature"] == "" {
		t.Fatalf("request body = %#v, want rendered model and temperature", adapter.requestBody)
	}
	messages := adapter.requestBody["messages"].([]any)
	content := messages[0].(map[string]any)["content"]
	if content != "Say pong on zh-CN" {
		t.Fatalf("rendered content = %#v, want fixture/runtime content", content)
	}
}

func TestRunJobTemplateMissingFixtureFailsValidationBeforeInvoke(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-template-validation",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		result:    adapters.InvokeResult{StatusCode: 200, Content: "pong"},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	version := domain.TestCaseVersion{
		TestCaseID:      fixture.TestCaseID,
		Version:         1,
		Capability:      domain.CapabilityChat,
		RequestTemplate: datatypes.JSON(`{"messages":[{"role":"user","content":"{{fixture.prompt.content}}"}]}`),
		FixtureRefs:     datatypes.JSONMap{"prompt": map[string]any{"id": 999999, "kind": "text"}},
		TimeoutMillis:   30000,
		CostWeight:      1,
	}
	if err := db.Create(&version).Error; err != nil {
		t.Fatalf("seed version: %v", err)
	}
	if err := db.Model(&domain.Job{}).Where("id = ?", fixture.JobID).Update("test_case_version_id", version.ID).Error; err != nil {
		t.Fatalf("update job template version: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if adapter.invoked {
		t.Fatal("adapter should not be invoked when fixture validation fails")
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	if result.Status != domain.ResultError || result.ErrorClass == nil || *result.ErrorClass != domain.ErrorValidation {
		t.Fatalf("result = %#v, want validation error result", result)
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if job.Status != domain.JobFailed || job.AttemptCount != 1 {
		t.Fatalf("job status/count = %s/%d, want failed/1", job.Status, job.AttemptCount)
	}
}

func TestRunJobMissingCaseVersionFailsValidationBeforeInvoke(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-template-version-missing",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		result:    adapters.InvokeResult{StatusCode: 200, Content: "pong"},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	if err := db.Model(&domain.Job{}).Where("id = ?", fixture.JobID).Update("test_case_version_id", uint64(999999)).Error; err != nil {
		t.Fatalf("update job template version: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if adapter.invoked {
		t.Fatal("adapter should not be invoked when case version is missing")
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	if result.Status != domain.ResultError || result.ErrorClass == nil || *result.ErrorClass != domain.ErrorValidation {
		t.Fatalf("result = %#v, want validation error result", result)
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if job.Status != domain.JobFailed || job.AttemptCount != 1 {
		t.Fatalf("job status/count = %s/%d, want failed/1", job.Status, job.AttemptCount)
	}
}

func TestRunJobUnsupportedCapabilityPersistsSkippedResult(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-no-embedding",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		result:    adapters.InvokeResult{Content: "should-not-run"},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityEmbedding)

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if adapter.invoked {
		t.Fatal("adapter should not be invoked when capability is unsupported")
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	if result.Status != domain.ResultSkipped || result.ErrorClass == nil || *result.ErrorClass != domain.ErrorCapabilityUnsupported {
		t.Fatalf("result = status %s error %v, want skipped/CAPABILITY_UNSUPPORTED", result.Status, result.ErrorClass)
	}
	if !strings.Contains(result.ErrorMessage, "openai-compatible/embedding has no registered adapter") {
		t.Fatalf("result error message = %q, want adapter selection detail", result.ErrorMessage)
	}
	var attempt domain.Attempt
	if err := db.Where("job_id = ?", fixture.JobID).First(&attempt).Error; err != nil {
		t.Fatalf("load attempt: %v", err)
	}
	if attempt.RequestMetadata["adapter_select_failed"] != true || attempt.RequestMetadata["provider_protocol"] != string(domain.ProtocolOpenAICompatible) || attempt.RequestMetadata["capability"] != string(domain.CapabilityEmbedding) {
		t.Fatalf("attempt request metadata = %#v, want adapter selection diagnostics", attempt.RequestMetadata)
	}
	var summary domain.ResultSummary
	if err := db.Where("job_id = ?", fixture.JobID).First(&summary).Error; err != nil {
		t.Fatalf("load summary: %v", err)
	}
	if summary.Status != domain.ResultSkipped {
		t.Fatalf("summary status = %s, want skipped", summary.Status)
	}
}

func TestHandleModelProbeUpdatesCapability(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-probe",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		probe:     adapters.ProbeResult{Supported: true, Status: domain.ProbePassed, RawEvidence: map[string]any{"ok": true}},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	task, err := NewModelProbeTask(ModelProbePayload{ModelID: fixture.ModelID, ProviderKeyID: fixture.ProviderKey, Capability: string(domain.CapabilityChat), RequestID: "req-probe"})
	if err != nil {
		t.Fatalf("new probe task: %v", err)
	}

	if err := handler.HandleModelProbe(context.Background(), task); err != nil {
		t.Fatalf("HandleModelProbe returned error: %v", err)
	}

	var capability domain.ModelCapability
	if err := db.Where("model_id = ? AND capability = ?", fixture.ModelID, domain.CapabilityChat).First(&capability).Error; err != nil {
		t.Fatalf("load capability: %v", err)
	}
	if capability.ProbeStatus != domain.ProbePassed || capability.Source != domain.CapabilitySourceProbed {
		t.Fatalf("capability = %#v, want probed/passed", capability)
	}
}

func TestRunJobStreamInterruptionPersistsPartialOutputAndDoesNotRetry(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-stream",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChatStream},
		result: adapters.InvokeResult{
			StatusCode:    200,
			Content:       "partial",
			ErrorClass:    domain.ErrorStreamInterrupted,
			ErrorMessage:  "stream ended before completion marker",
			StreamMetrics: adapters.StreamMetrics{EventCount: 1, Interrupted: true, PartialContent: "partial"},
			RawResponse:   map[string]any{"completed": false},
		},
		err: errors.New("stream ended before completion marker"),
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	requeuer := &fakeRunJobRequeuer{}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
		JobRequeuer:     requeuer,
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChatStream)

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if !adapter.streamed {
		t.Fatal("stream adapter was not invoked")
	}
	if requeuer.called {
		t.Fatal("stream interruption with partial content should not be retried by default")
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if job.Status != domain.JobFailed || job.AttemptCount != 1 {
		t.Fatalf("job status/count = %s/%d, want failed/1", job.Status, job.AttemptCount)
	}
	var attempt domain.Attempt
	if err := db.Where("job_id = ?", fixture.JobID).First(&attempt).Error; err != nil {
		t.Fatalf("load attempt: %v", err)
	}
	if attempt.StreamEventCount != 1 || attempt.ErrorClass == nil || *attempt.ErrorClass != domain.ErrorStreamInterrupted {
		t.Fatalf("attempt = %#v, want stream interruption evidence", attempt)
	}
	if attempt.InvocationMode != domain.InvocationModeStream || attempt.EndpointFamily != "chat_completions" {
		t.Fatalf("attempt profile = family %s mode %s, want chat_completions/stream", attempt.EndpointFamily, attempt.InvocationMode)
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	if result.Status != domain.ResultError || result.OutputSummary["content"] != "partial" {
		t.Fatalf("result = %#v, want error with partial content", result)
	}
	if result.StreamMetrics["partial_content"] != "partial" || result.StreamMetrics["interrupted"] != true {
		t.Fatalf("stream metrics = %#v, want partial interrupted", result.StreamMetrics)
	}
	var summary domain.ResultSummary
	if err := db.Where("job_id = ?", fixture.JobID).First(&summary).Error; err != nil {
		t.Fatalf("load result summary: %v", err)
	}
	streamSummary, ok := summary.Summary["stream_metrics"].(map[string]any)
	if !ok {
		streamSummaryMap, ok := summary.Summary["stream_metrics"].(datatypes.JSONMap)
		if !ok || streamSummaryMap["partial_content"] != "partial" {
			t.Fatalf("summary stream metrics = %#v, want partial", summary.Summary["stream_metrics"])
		}
	} else if streamSummary["partial_content"] != "partial" {
		t.Fatalf("summary stream metrics = %#v, want partial", streamSummary)
	}
}

func TestRunJobCanceledRunCancelsQueuedJobBeforeInvoke(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-canceled-run",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		result:    adapters.InvokeResult{Content: "should-not-run"},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	if err := db.Model(&domain.Run{}).Where("id = ?", fixture.RunID).Update("status", domain.RunCanceled).Error; err != nil {
		t.Fatalf("mark run canceled: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if adapter.invoked {
		t.Fatal("adapter should not be invoked for canceled run")
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if job.Status != domain.JobCanceled || job.AttemptCount != 0 {
		t.Fatalf("job status/count = %s/%d, want canceled/0", job.Status, job.AttemptCount)
	}
	var run domain.Run
	if err := db.First(&run, fixture.RunID).Error; err != nil {
		t.Fatalf("load run: %v", err)
	}
	if run.Status != domain.RunCanceled || run.CanceledJobs != 1 {
		t.Fatalf("run status/canceled = %s/%d, want canceled/1", run.Status, run.CanceledJobs)
	}
	var attempts int64
	if err := db.Model(&domain.Attempt{}).Where("job_id = ?", fixture.JobID).Count(&attempts).Error; err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if attempts != 0 {
		t.Fatalf("attempts = %d, want 0", attempts)
	}
}

func TestRunJobPausedRunRequeuesWithoutInvoke(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-paused-run",
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		caps:      []domain.Capability{domain.CapabilityChat},
		result:    adapters.InvokeResult{Content: "should-not-run"},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	requeuer := &fakeRunJobRequeuer{}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
		JobRequeuer:     requeuer,
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	if err := db.Model(&domain.Run{}).Where("id = ?", fixture.RunID).Update("status", domain.RunPaused).Error; err != nil {
		t.Fatalf("mark run paused: %v", err)
	}

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}

	if adapter.invoked {
		t.Fatal("adapter should not be invoked for paused run")
	}
	if !requeuer.called || requeuer.delay != defaultPausedRunDelay {
		t.Fatalf("requeuer called=%v delay=%s, want true/%s", requeuer.called, requeuer.delay, defaultPausedRunDelay)
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if job.Status != domain.JobQueued || job.AttemptCount != 0 || job.QueuedAt == nil {
		t.Fatalf("job = status %s count %d queued_at %v, want queued/0/not nil", job.Status, job.AttemptCount, job.QueuedAt)
	}
	var run domain.Run
	if err := db.First(&run, fixture.RunID).Error; err != nil {
		t.Fatalf("load run: %v", err)
	}
	if run.Status != domain.RunPaused || run.QueuedJobs != 1 {
		t.Fatalf("run status/queued = %s/%d, want paused/1", run.Status, run.QueuedJobs)
	}
	var attempts int64
	if err := db.Model(&domain.Attempt{}).Where("job_id = ?", fixture.JobID).Count(&attempts).Error; err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if attempts != 0 {
		t.Fatalf("attempts = %d, want 0", attempts)
	}
}

func TestAsyncMediaLifecycleCreatesPollsDownloadsArtifactAndFinalizes(t *testing.T) {
	db := newWorkerTestDB(t)
	nextPollAt := time.Now().UTC().Add(25 * time.Millisecond)
	deadlineAt := time.Now().UTC().Add(time.Minute)
	adapter := &workerFakeAdapter{
		id:        "fake-async-media",
		protocols: []domain.ProtocolType{domain.ProtocolAsyncMedia},
		caps:      []domain.Capability{domain.CapabilityImage},
		create: adapters.TaskCreateResult{
			UpstreamTaskID: "upstream-1",
			Status:         "processing",
			NextPollAt:     nextPollAt,
			DeadlineAt:     deadlineAt,
			Metadata:       map[string]any{"provider_state": "queued"},
		},
		poll: adapters.TaskPollResult{
			Status:   "completed",
			Metadata: map[string]any{"artifact_urls": []any{"https://provider.test/image.png"}},
		},
		artifacts: []adapters.ArtifactResult{
			{
				Kind:      domain.ArtifactImage,
				SourceURL: "https://provider.test/image.png",
				MimeType:  "image/png",
				Body:      io.NopCloser(bytes.NewBufferString("png-bytes")),
				Metadata:  map[string]any{"width": 512},
			},
		},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	pollRequeuer := &fakePollRequeuer{}
	store := &fakeArtifactStore{}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
		PollRequeuer:    pollRequeuer,
		ArtifactStore:   store,
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityImage)
	markWorkerProviderProtocol(t, db, fixture, domain.ProtocolAsyncMedia)

	if err := handler.runJob(context.Background(), RunJobPayload{RunID: fixture.RunID, JobID: fixture.JobID}); err != nil {
		t.Fatalf("runJob returned error: %v", err)
	}
	if !adapter.created {
		t.Fatal("async adapter CreateTask was not called")
	}
	if !pollRequeuer.called || pollRequeuer.payload.AsyncTaskID == 0 {
		t.Fatalf("poll requeue = called %v payload %#v, want async task id", pollRequeuer.called, pollRequeuer.payload)
	}
	var asyncTask domain.AsyncTask
	if err := db.Where("job_id = ?", fixture.JobID).First(&asyncTask).Error; err != nil {
		t.Fatalf("load async task: %v", err)
	}
	if asyncTask.Status != domain.AsyncTaskProcessing || asyncTask.UpstreamTaskID != "upstream-1" {
		t.Fatalf("async task = status %s upstream %s, want processing/upstream-1", asyncTask.Status, asyncTask.UpstreamTaskID)
	}
	if asyncTask.AdapterID != adapter.ID() || asyncTask.EndpointFamily != "async_media" || asyncTask.InvocationMode != domain.InvocationModeAsync {
		t.Fatalf("async task profile = adapter %s family %s mode %s, want %s/async_media/async", asyncTask.AdapterID, asyncTask.EndpointFamily, asyncTask.InvocationMode, adapter.ID())
	}
	if asyncTask.ProfileSnapshot["adapterId"] == "" || asyncTask.ProfileSource == "" {
		t.Fatalf("async task profile snapshot/source = %#v/%q, want populated", asyncTask.ProfileSnapshot, asyncTask.ProfileSource)
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load polling job: %v", err)
	}
	if job.Status != domain.JobPolling || job.AttemptCount != 1 {
		t.Fatalf("job status/count after create = %s/%d, want polling/1", job.Status, job.AttemptCount)
	}

	if err := handler.pollAsync(context.Background(), PollAsyncPayload{
		RunID:       fixture.RunID,
		JobID:       fixture.JobID,
		AttemptID:   asyncTask.AttemptID,
		AsyncTaskID: asyncTask.ID,
	}); err != nil {
		t.Fatalf("pollAsync returned error: %v", err)
	}
	if !adapter.polled {
		t.Fatal("async adapter PollTask was not called")
	}
	if store.puts != 1 {
		t.Fatalf("artifact store puts = %d, want 1", store.puts)
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load result: %v", err)
	}
	if result.Status != domain.ResultPassed || result.ArtifactRefs["artifacts"] == nil {
		t.Fatalf("result = status %s refs %#v, want passed with artifact refs", result.Status, result.ArtifactRefs)
	}
	if result.AdapterID != adapter.ID() || result.EndpointFamily != "async_media" || result.InvocationMode != domain.InvocationModeAsync {
		t.Fatalf("result profile = adapter %s family %s mode %s, want %s/async_media/async", result.AdapterID, result.EndpointFamily, result.InvocationMode, adapter.ID())
	}
	var artifact domain.Artifact
	if err := db.Where("result_id = ?", result.ID).First(&artifact).Error; err != nil {
		t.Fatalf("load artifact: %v", err)
	}
	if artifact.Kind != domain.ArtifactImage || artifact.ObjectURI == "" || artifact.SizeBytes != int64(len("png-bytes")) {
		t.Fatalf("artifact = %#v, want image object with byte size", artifact)
	}
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("reload job: %v", err)
	}
	if job.Status != domain.JobPassed {
		t.Fatalf("job status after poll = %s, want passed", job.Status)
	}
	var run domain.Run
	if err := db.First(&run, fixture.RunID).Error; err != nil {
		t.Fatalf("load run: %v", err)
	}
	if run.Status != domain.RunFinished || run.PassedJobs != 1 {
		t.Fatalf("run = status %s passed %d, want finished/1", run.Status, run.PassedJobs)
	}
}

func TestPollAsyncTimesOutAndFinalizesTimedOutResult(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-async-timeout",
		protocols: []domain.ProtocolType{domain.ProtocolAsyncMedia},
		caps:      []domain.Capability{domain.CapabilityImage},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedPollingAsyncFixture(t, db, domain.CapabilityImage, time.Now().UTC().Add(-time.Second))
	markWorkerProviderProtocol(t, db, fixture, domain.ProtocolAsyncMedia)

	if err := handler.pollAsync(context.Background(), PollAsyncPayload{
		RunID:       fixture.RunID,
		JobID:       fixture.JobID,
		AttemptID:   fixture.AttemptID,
		AsyncTaskID: fixture.AsyncTaskID,
	}); err != nil {
		t.Fatalf("pollAsync returned error: %v", err)
	}
	if adapter.polled {
		t.Fatal("poll should not call adapter after deadline")
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load timeout result: %v", err)
	}
	if result.Status != domain.ResultTimedOut || result.ErrorClass == nil || *result.ErrorClass != domain.ErrorAsyncTimeout {
		t.Fatalf("result status/error = %s/%v, want timed_out/ASYNC_TIMEOUT", result.Status, result.ErrorClass)
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if job.Status != domain.JobTimedOut {
		t.Fatalf("job status = %s, want timed_out", job.Status)
	}
}

func TestPollAsyncUpstreamFailureFinalizesErrorResult(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-async-failed",
		protocols: []domain.ProtocolType{domain.ProtocolAsyncMedia},
		caps:      []domain.Capability{domain.CapabilityImage},
		poll: adapters.TaskPollResult{
			Status:     "failed",
			ErrorClass: domain.ErrorUpstream5xx,
			Message:    "render failed",
		},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedPollingAsyncFixture(t, db, domain.CapabilityImage, time.Now().UTC().Add(time.Minute))
	markWorkerProviderProtocol(t, db, fixture, domain.ProtocolAsyncMedia)

	if err := handler.pollAsync(context.Background(), PollAsyncPayload{
		RunID:       fixture.RunID,
		JobID:       fixture.JobID,
		AttemptID:   fixture.AttemptID,
		AsyncTaskID: fixture.AsyncTaskID,
	}); err != nil {
		t.Fatalf("pollAsync returned error: %v", err)
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load failed result: %v", err)
	}
	if result.Status != domain.ResultError || result.ErrorClass == nil || *result.ErrorClass != domain.ErrorUpstream5xx || result.ErrorMessage != "render failed" {
		t.Fatalf("result = status %s error %v message %q, want error/UPSTREAM_5XX/render failed", result.Status, result.ErrorClass, result.ErrorMessage)
	}
}

func TestPollAsyncCanceledRunFinalizesCanceledResultWithoutProviderPoll(t *testing.T) {
	db := newWorkerTestDB(t)
	adapter := &workerFakeAdapter{
		id:        "fake-async-canceled",
		protocols: []domain.ProtocolType{domain.ProtocolAsyncMedia},
		caps:      []domain.Capability{domain.CapabilityImage},
	}
	registry, err := adapters.NewRegistry(adapter)
	if err != nil {
		t.Fatalf("adapter registry: %v", err)
	}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:              db,
		Adapters:        registry,
		ProviderSecrets: fakeSecretResolver{},
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedPollingAsyncFixture(t, db, domain.CapabilityImage, time.Now().UTC().Add(time.Minute))
	markWorkerProviderProtocol(t, db, fixture, domain.ProtocolAsyncMedia)
	if err := db.Model(&domain.Run{}).Where("id = ?", fixture.RunID).Update("status", domain.RunCanceled).Error; err != nil {
		t.Fatalf("mark run canceled: %v", err)
	}

	if err := handler.pollAsync(context.Background(), PollAsyncPayload{
		RunID:       fixture.RunID,
		JobID:       fixture.JobID,
		AttemptID:   fixture.AttemptID,
		AsyncTaskID: fixture.AsyncTaskID,
	}); err != nil {
		t.Fatalf("pollAsync returned error: %v", err)
	}
	if adapter.polled {
		t.Fatal("poll should not call adapter for canceled run")
	}
	var result domain.Result
	if err := db.Where("job_id = ?", fixture.JobID).First(&result).Error; err != nil {
		t.Fatalf("load canceled result: %v", err)
	}
	if result.Status != domain.ResultCanceled {
		t.Fatalf("result status = %s, want canceled", result.Status)
	}
}

func TestHandleExportGeneratesReportArtifact(t *testing.T) {
	db := newWorkerTestDB(t)
	store := &fakeArtifactStore{}
	handler, err := NewHandlerRegistry(Dependencies{
		DB:            db,
		Adapters:      adapters.MustDefaultRegistry(),
		ArtifactStore: store,
	})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	seedExportResult := domain.Result{
		RunID:         101,
		JobID:         1001,
		AttemptID:     1001,
		ProviderID:    1,
		ProviderKeyID: 2,
		ModelID:       3,
		TestCaseID:    4,
		Capability:    domain.CapabilityChat,
		Status:        domain.ResultPassed,
		OutputSummary: datatypes.JSONMap{"content": "pong"},
	}
	if err := db.Create(&seedExportResult).Error; err != nil {
		t.Fatalf("seed result: %v", err)
	}
	export := domain.Export{
		Type:    domain.ExportCSV,
		Status:  domain.ExportPending,
		Filters: datatypes.JSONMap{"run_id": float64(101), "name": "run 101"},
	}
	if err := db.Create(&export).Error; err != nil {
		t.Fatalf("seed export: %v", err)
	}
	task, err := NewExportTask(ExportPayload{ExportID: export.ID, RequestID: "req-export"})
	if err != nil {
		t.Fatalf("new export task: %v", err)
	}

	if err := handler.HandleExport(context.Background(), task); err != nil {
		t.Fatalf("HandleExport returned error: %v", err)
	}

	if store.puts != 1 || len(store.keys) != 1 || store.keys[0] != fmt.Sprintf("exports/%d/results.csv", export.ID) {
		t.Fatalf("store puts/keys = %d/%#v, want export csv key", store.puts, store.keys)
	}
	var updated domain.Export
	if err := db.First(&updated, export.ID).Error; err != nil {
		t.Fatalf("load export: %v", err)
	}
	if updated.Status != domain.ExportReady || updated.ArtifactID == nil {
		t.Fatalf("updated export = %#v, want ready with artifact", updated)
	}
	var artifact domain.Artifact
	if err := db.First(&artifact, *updated.ArtifactID).Error; err != nil {
		t.Fatalf("load artifact: %v", err)
	}
	if artifact.Kind != domain.ArtifactExport || artifact.RedactionState != "redacted" || artifact.MimeType != "text/csv" {
		t.Fatalf("artifact = %#v, want redacted csv export artifact", artifact)
	}
}

func TestPreflightJobSkipsInactiveProviderKeyAndModelBeforeDBChecks(t *testing.T) {
	registry := &HandlerRegistry{}
	activeProvider := domain.Provider{ID: 1, Status: domain.StatusActive, HealthStatus: domain.HealthHealthy}
	activeKey := domain.ProviderKey{ID: 2, ProviderID: 1, Status: domain.StatusActive, HealthStatus: domain.HealthHealthy}
	activeModel := domain.Model{ID: 3, ProviderID: 1, Status: domain.StatusActive}
	job := domain.Job{ProviderID: 1, ProviderKeyID: 2, ModelID: 3}
	run := domain.Run{}

	decision, err := registry.preflightJob(context.Background(), run, job, domain.Provider{ID: 1, Status: domain.StatusDisabled}, activeKey, activeModel, domain.CapabilityChat)
	if err != nil {
		t.Fatalf("preflight returned error: %v", err)
	}
	if decision.Allowed || decision.ErrorClass != domain.ErrorPolicySkipped {
		t.Fatalf("disabled provider decision = %#v, want policy skip", decision)
	}

	decision, err = registry.preflightJob(context.Background(), run, job, activeProvider, domain.ProviderKey{ID: 2, ProviderID: 1, Status: domain.StatusDisabled}, activeModel, domain.CapabilityChat)
	if err != nil {
		t.Fatalf("preflight returned error: %v", err)
	}
	if decision.Allowed || decision.ErrorClass != domain.ErrorPolicySkipped {
		t.Fatalf("disabled key decision = %#v, want policy skip", decision)
	}

	decision, err = registry.preflightJob(context.Background(), run, job, activeProvider, activeKey, domain.Model{ID: 3, ProviderID: 1, Status: domain.StatusDisabled}, domain.CapabilityChat)
	if err != nil {
		t.Fatalf("preflight returned error: %v", err)
	}
	if decision.Allowed || decision.ErrorClass != domain.ErrorModelUnavailable {
		t.Fatalf("disabled model decision = %#v, want model unavailable skip", decision)
	}
}

func TestPreflightJobUsesModelScopedCircuit(t *testing.T) {
	db := newWorkerTestDB(t)
	provider := domain.Provider{
		Name:         "legacy-circuit-provider",
		DisplayName:  "Legacy Circuit Provider",
		Protocol:     domain.ProtocolOpenAICompatible,
		BaseURL:      "https://example.test",
		Status:       domain.StatusActive,
		HealthStatus: domain.HealthHealthy,
	}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{
		ProviderID:     provider.ID,
		Name:           "test-key",
		KeyCiphertext:  []byte("cipher"),
		KeyNonce:       []byte("nonce"),
		KeyFingerprint: "fingerprint-model-circuit",
		Status:         domain.StatusActive,
		HealthStatus:   domain.HealthHealthy,
	}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	modelA := domain.Model{ProviderID: provider.ID, ExternalID: "model-a", Status: domain.StatusActive}
	modelB := domain.Model{ProviderID: provider.ID, ExternalID: "model-b", Status: domain.StatusActive}
	if err := db.Create(&modelA).Error; err != nil {
		t.Fatalf("seed model a: %v", err)
	}
	if err := db.Create(&modelB).Error; err != nil {
		t.Fatalf("seed model b: %v", err)
	}
	if err := db.Create(&domain.CircuitState{
		Scope:   circuit.ScopeKeyModel,
		ScopeID: modelCircuitScopeID(key.ID, modelA.ID),
		State:   circuit.StateOpen,
		Reason:  "model-a upstream failures",
	}).Error; err != nil {
		t.Fatalf("seed circuit: %v", err)
	}
	registry := &HandlerRegistry{deps: Dependencies{DB: db}}
	run := domain.Run{}
	jobA := domain.Job{ProviderID: provider.ID, ProviderKeyID: key.ID, ModelID: modelA.ID}
	jobB := domain.Job{ProviderID: provider.ID, ProviderKeyID: key.ID, ModelID: modelB.ID}

	decision, err := registry.preflightJob(context.Background(), run, jobA, provider, key, modelA, domain.CapabilityImage)
	if err != nil {
		t.Fatalf("preflight model a returned error: %v", err)
	}
	if decision.Allowed || decision.ErrorClass != domain.ErrorPolicySkipped {
		t.Fatalf("model a decision = %#v, want policy skip", decision)
	}

	decision, err = registry.preflightJob(context.Background(), run, jobB, provider, key, modelB, domain.CapabilityImage)
	if err != nil {
		t.Fatalf("preflight model b returned error: %v", err)
	}
	if !decision.Allowed {
		t.Fatalf("model b decision = %#v, want allowed despite model a circuit", decision)
	}
}

func TestPreflightJobIgnoresLegacyBroadRuntimeCircuit(t *testing.T) {
	db := newWorkerTestDB(t)
	suffix := strings.NewReplacer("/", "-", " ", "-", "_", "-").Replace(t.Name())
	provider := domain.Provider{
		Name:         "legacy-circuit-provider-" + suffix,
		DisplayName:  "Config Circuit Provider",
		Protocol:     domain.ProtocolOpenAICompatible,
		BaseURL:      "https://example.test",
		Status:       domain.StatusActive,
		HealthStatus: domain.HealthHealthy,
	}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{
		ProviderID:     provider.ID,
		Name:           "test-key",
		KeyCiphertext:  []byte("cipher"),
		KeyNonce:       []byte("nonce"),
		KeyFingerprint: "fingerprint-legacy-circuit-" + suffix,
		Status:         domain.StatusActive,
		HealthStatus:   domain.HealthHealthy,
	}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	model := domain.Model{ProviderID: provider.ID, ExternalID: "model-a", Status: domain.StatusActive}
	if err := db.Create(&model).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	if err := db.Create(&domain.CircuitState{
		Scope:        circuit.ScopeKey,
		ScopeID:      key.ID,
		State:        circuit.StateOpen,
		FailureCount: 9,
		Reason:       "provider_key circuit opened after 9 UPSTREAM_5XX failures",
	}).Error; err != nil {
		t.Fatalf("seed circuit: %v", err)
	}
	registry := &HandlerRegistry{deps: Dependencies{DB: db}}
	job := domain.Job{ProviderID: provider.ID, ProviderKeyID: key.ID, ModelID: model.ID}

	decision, err := registry.preflightJob(context.Background(), domain.Run{}, job, provider, key, model, domain.CapabilityImage)
	if err != nil {
		t.Fatalf("preflight returned error: %v", err)
	}
	if !decision.Allowed {
		t.Fatalf("decision = %#v, want legacy broad runtime circuit ignored", decision)
	}
}

func TestPreflightJobHonorsKeyConfigAuthCircuit(t *testing.T) {
	db := newWorkerTestDB(t)
	suffix := strings.NewReplacer("/", "-", " ", "-", "_", "-").Replace(t.Name())
	provider := domain.Provider{
		Name:         "config-circuit-provider-" + suffix,
		DisplayName:  "Config Circuit Provider",
		Protocol:     domain.ProtocolOpenAICompatible,
		BaseURL:      "https://example.test",
		Status:       domain.StatusActive,
		HealthStatus: domain.HealthHealthy,
	}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{
		ProviderID:     provider.ID,
		Name:           "test-key",
		KeyCiphertext:  []byte("cipher"),
		KeyNonce:       []byte("nonce"),
		KeyFingerprint: "fingerprint-config-circuit-" + suffix,
		Status:         domain.StatusActive,
		HealthStatus:   domain.HealthHealthy,
	}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	model := domain.Model{ProviderID: provider.ID, ExternalID: "model-a", Status: domain.StatusActive}
	if err := db.Create(&model).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	if err := db.Create(&domain.CircuitState{
		Scope:        circuit.ScopeKey,
		ScopeID:      key.ID,
		State:        circuit.StateOpen,
		FailureCount: 3,
		Reason:       "provider_key circuit opened after 3 CONFIG_AUTH failures",
	}).Error; err != nil {
		t.Fatalf("seed circuit: %v", err)
	}
	registry := &HandlerRegistry{deps: Dependencies{DB: db}}
	job := domain.Job{ProviderID: provider.ID, ProviderKeyID: key.ID, ModelID: model.ID}

	decision, err := registry.preflightJob(context.Background(), domain.Run{}, job, provider, key, model, domain.CapabilityImage)
	if err != nil {
		t.Fatalf("preflight returned error: %v", err)
	}
	if decision.Allowed || decision.ErrorClass != domain.ErrorPolicySkipped {
		t.Fatalf("decision = %#v, want key auth circuit enforced", decision)
	}
}

func TestCheckRunBudgetSkipsWhenMaxJobsOrCostReached(t *testing.T) {
	decision := checkRunBudget(domain.Run{
		BudgetPolicy: datatypes.JSONMap{"maxJobs": "2"},
		PassedJobs:   1,
		FailedJobs:   1,
	})
	if decision.Allowed || decision.ErrorClass != domain.ErrorPolicySkipped {
		t.Fatalf("max job decision = %#v, want policy skip", decision)
	}

	actualCost := 3.5
	decision = checkRunBudget(domain.Run{
		BudgetPolicy: datatypes.JSONMap{"max_cost": 3.5},
		ActualCost:   &actualCost,
	})
	if decision.Allowed || decision.ErrorClass != domain.ErrorQuotaExhausted {
		t.Fatalf("max cost decision = %#v, want quota skip", decision)
	}
}

func TestPolicyValueParsing(t *testing.T) {
	policy := datatypes.JSONMap{
		"maxJobs": "7",
		"maxCost": 1.25,
	}
	maxJobs, ok := intPolicyValue(policy, "max_jobs", "maxJobs")
	if !ok || maxJobs != 7 {
		t.Fatalf("maxJobs = %d/%v, want 7/true", maxJobs, ok)
	}
	maxCost, ok := floatPolicyValue(policy, "max_cost", "maxCost")
	if !ok || maxCost != 1.25 {
		t.Fatalf("maxCost = %f/%v, want 1.25/true", maxCost, ok)
	}
}

func TestCheckRateLimitStopsAtFirstDeniedScope(t *testing.T) {
	limiter := &fakeRateLimiter{decision: ratelimit.Decision{
		Allowed:    false,
		RetryAfter: 30 * time.Second,
		Reason:     "provider rate limit exceeded",
	}}
	registry := &HandlerRegistry{deps: Dependencies{RateLimiter: limiter}}

	decision, err := registry.checkRateLimit(
		context.Background(),
		domain.Run{ID: 1},
		domain.Job{ID: 2},
		domain.Provider{ID: 3, RatePolicy: datatypes.JSONMap{"requests_per_minute": 1}},
		domain.ProviderKey{ID: 4},
		domain.CapabilityChat,
	)

	if err != nil {
		t.Fatalf("checkRateLimit returned error: %v", err)
	}
	if decision.Allowed || decision.RetryAfter != 30*time.Second {
		t.Fatalf("decision = %#v, want denied with retry-after", decision)
	}
	if len(limiter.calls) != 1 || limiter.calls[0] != "provider" {
		t.Fatalf("calls = %#v, want provider only", limiter.calls)
	}
}

func TestCheckRateLimitIncludesCapabilityScope(t *testing.T) {
	limiter := &fakeRateLimiter{decision: ratelimit.Decision{Allowed: true}}
	registry := &HandlerRegistry{deps: Dependencies{RateLimiter: limiter}}

	decision, err := registry.checkRateLimit(
		context.Background(),
		domain.Run{ID: 1},
		domain.Job{ID: 2, Capability: domain.CapabilityChatStream},
		domain.Provider{ID: 3},
		domain.ProviderKey{ID: 4},
		domain.CapabilityChatStream,
	)

	if err != nil {
		t.Fatalf("checkRateLimit returned error: %v", err)
	}
	if !decision.Allowed {
		t.Fatalf("decision = %#v, want allowed", decision)
	}
	want := []string{"provider", "provider_key", "capability", "run", "job"}
	if len(limiter.calls) != len(want) {
		t.Fatalf("calls = %#v, want %#v", limiter.calls, want)
	}
	for i := range want {
		if limiter.calls[i] != want[i] {
			t.Fatalf("calls = %#v, want %#v", limiter.calls, want)
		}
	}
}

func TestRequeueRateLimitedJobUsesRequeuer(t *testing.T) {
	requeuer := &fakeRunJobRequeuer{}
	registry := &HandlerRegistry{deps: Dependencies{JobRequeuer: requeuer}}

	err := registry.requeueRateLimitedJob(context.Background(), domain.Run{ID: 1}, domain.Job{ID: 2, Queue: QueueDefault}, ratelimit.Decision{
		Allowed:    false,
		RetryAfter: 45 * time.Second,
		Reason:     "key rate limit exceeded",
	})

	if err != nil {
		t.Fatalf("requeueRateLimitedJob returned error: %v", err)
	}
	if !requeuer.called || requeuer.delay != 45*time.Second {
		t.Fatalf("requeuer called=%v delay=%s, want true/45s", requeuer.called, requeuer.delay)
	}
}

func TestRequeueDelayedRetryUsesRemainingDelay(t *testing.T) {
	requeuer := &fakeRunJobRequeuer{}
	registry := &HandlerRegistry{deps: Dependencies{JobRequeuer: requeuer}}

	err := registry.requeueDelayedRetry(context.Background(), domain.Job{ID: 2, RunID: 1, Queue: QueueDefault}, 12*time.Second)

	if err != nil {
		t.Fatalf("requeueDelayedRetry returned error: %v", err)
	}
	if !requeuer.called || requeuer.delay != 12*time.Second {
		t.Fatalf("requeuer called=%v delay=%s, want true/12s", requeuer.called, requeuer.delay)
	}
}

func TestRetryDecisionForRetryableErrorsBeforeMaxAttempts(t *testing.T) {
	errorClass := domain.ErrorRateLimit
	decision := retryDecisionFor(
		domain.Job{AttemptCount: 0, MaxAttempts: 3},
		1,
		&errorClass,
		errors.New("too many requests"),
		adapters.InvokeResult{ErrorClass: errorClass, Headers: map[string]string{"Retry-After": "30"}},
		false,
		false,
		domain.ResultError,
	)

	if !decision.ShouldRetry {
		t.Fatalf("decision = %#v, want retry", decision)
	}
	if decision.Delay != 30*time.Second {
		t.Fatalf("delay = %s, want provider retry-after 30s", decision.Delay)
	}
	if decision.Reason == "" {
		t.Fatal("expected retry reason")
	}
}

func TestRetryDecisionStopsAtMaxAttempts(t *testing.T) {
	errorClass := domain.ErrorUpstream5xx
	decision := retryDecisionFor(
		domain.Job{AttemptCount: 2, MaxAttempts: 3},
		3,
		&errorClass,
		errors.New("bad gateway"),
		adapters.InvokeResult{ErrorClass: errorClass},
		false,
		false,
		domain.ResultError,
	)

	if decision.ShouldRetry {
		t.Fatalf("decision = %#v, want no retry after max attempts", decision)
	}
}

func TestRetryDecisionDoesNotRetryNonRetryableOrAssertionFailures(t *testing.T) {
	for _, errorClass := range []domain.ErrorClass{
		domain.ErrorConfigAuth,
		domain.ErrorCapabilityUnsupported,
		domain.ErrorValidation,
		domain.ErrorAssertionFailed,
	} {
		decision := retryDecisionFor(
			domain.Job{MaxAttempts: 3},
			1,
			&errorClass,
			errors.New("not retryable"),
			adapters.InvokeResult{ErrorClass: errorClass},
			false,
			false,
			domain.ResultError,
		)
		if decision.ShouldRetry {
			t.Fatalf("error class %s decision = %#v, want no retry", errorClass, decision)
		}
	}

	errorClass := domain.ErrorUpstream5xx
	decision := retryDecisionFor(
		domain.Job{MaxAttempts: 3},
		1,
		&errorClass,
		errors.New("provider failed"),
		adapters.InvokeResult{ErrorClass: errorClass},
		true,
		false,
		domain.ResultFailed,
	)
	if decision.ShouldRetry {
		t.Fatalf("assertion failure decision = %#v, want no retry", decision)
	}

	transientClass := domain.ErrorTransientNetwork
	decision = retryDecisionFor(
		domain.Job{MaxAttempts: 3},
		1,
		&transientClass,
		errors.New("provider timed out"),
		adapters.InvokeResult{ErrorClass: transientClass},
		true,
		false,
		domain.ResultError,
	)
	if !decision.ShouldRetry {
		t.Fatalf("invoke error plus failed assertion decision = %#v, want retry", decision)
	}
}

func TestRetryDecisionDoesNotRetryPartialStreamInterruption(t *testing.T) {
	errorClass := domain.ErrorStreamInterrupted
	decision := retryDecisionFor(
		domain.Job{MaxAttempts: 3},
		1,
		&errorClass,
		errors.New("stream interrupted"),
		adapters.InvokeResult{
			ErrorClass: errorClass,
			StreamMetrics: adapters.StreamMetrics{
				Interrupted:    true,
				PartialContent: "partial",
			},
		},
		false,
		false,
		domain.ResultError,
	)

	if decision.ShouldRetry {
		t.Fatalf("partial stream decision = %#v, want no retry", decision)
	}
}

func TestRetryDelayUsesBackoffPolicyAndBounds(t *testing.T) {
	job := domain.Job{
		ID: 4,
		ExecutionHints: datatypes.JSONMap{
			"retryMinDelaySeconds": 2,
			"retryMaxDelaySeconds": 10,
		},
	}

	if got := retryDelayFor(job, 1, domain.ErrorTransientNetwork, adapters.InvokeResult{}); got != 2400*time.Millisecond {
		t.Fatalf("attempt 1 delay = %s, want deterministic jittered 2.4s", got)
	}
	if got := retryDelayFor(job, 2, domain.ErrorTransientNetwork, adapters.InvokeResult{}); got != 5700*time.Millisecond {
		t.Fatalf("attempt 2 delay = %s, want deterministic jittered 5.7s", got)
	}
	if got := retryDelayFor(job, 3, domain.ErrorTransientNetwork, adapters.InvokeResult{}); got != 10*time.Second {
		t.Fatalf("attempt 3 delay = %s, want cap 10s", got)
	}
	if got := retryDelayFor(job, 1, domain.ErrorRateLimit, adapters.InvokeResult{Headers: map[string]string{"retry-after": "1"}}); got != 2*time.Second {
		t.Fatalf("hint below min delay = %s, want 2s", got)
	}
}

func TestApplyRetryJitterIsDeterministic(t *testing.T) {
	first := applyRetryJitter(30*time.Second, 42, 2)
	second := applyRetryJitter(30*time.Second, 42, 2)

	if first != second {
		t.Fatalf("jitter = %s then %s, want deterministic", first, second)
	}
	if first == 30*time.Second {
		t.Fatal("expected non-zero jitter for this job/attempt")
	}
}

func TestFinalizePolicySkipClosesDanglingAttempt(t *testing.T) {
	db := newWorkerTestDB(t)
	handler, err := NewHandlerRegistry(Dependencies{DB: db, Adapters: adapters.MustDefaultRegistry(), ProviderSecrets: fakeSecretResolver{}})
	if err != nil {
		t.Fatalf("handler registry: %v", err)
	}
	fixture := seedWorkerRunFixture(t, db, domain.CapabilityChat)
	startedAt := time.Now().UTC().Add(-time.Minute)
	dangling := domain.Attempt{
		RunID:         fixture.RunID,
		JobID:         fixture.JobID,
		AttemptNo:     1,
		ProviderID:    fixture.ProviderID,
		ProviderKeyID: fixture.ProviderKey,
		ModelID:       fixture.ModelID,
		TestCaseID:    fixture.TestCaseID,
		Capability:    domain.CapabilityChat,
		AdapterID:     "fake",
		Status:        domain.ResultError,
		StartedAt:     startedAt,
	}
	if err := db.Create(&dangling).Error; err != nil {
		t.Fatalf("seed dangling attempt: %v", err)
	}
	if err := db.Model(&domain.Job{}).Where("id = ?", fixture.JobID).Update("attempt_count", 1).Error; err != nil {
		t.Fatalf("update job attempts: %v", err)
	}
	var job domain.Job
	if err := db.First(&job, fixture.JobID).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	finishedAt := time.Now().UTC()

	if err := handler.finalizePolicySkip(context.Background(), job, domain.CapabilityChat, "provider model circuit is open", domain.ErrorPolicySkipped, finishedAt); err != nil {
		t.Fatalf("finalizePolicySkip returned error: %v", err)
	}

	var attempts []domain.Attempt
	if err := db.Where("job_id = ?", fixture.JobID).Order("attempt_no asc").Find(&attempts).Error; err != nil {
		t.Fatalf("load attempts: %v", err)
	}
	if len(attempts) != 2 {
		t.Fatalf("attempt count = %d, want 2", len(attempts))
	}
	if attempts[0].FinishedAt == nil || attempts[0].ErrorClass == nil || *attempts[0].ErrorClass != domain.ErrorPolicySkipped {
		t.Fatalf("dangling attempt = %#v, want closed policy skipped", attempts[0])
	}
	if attempts[1].Status != domain.ResultSkipped || attempts[1].AttemptNo != 2 {
		t.Fatalf("skip attempt = %#v, want attempt 2 skipped", attempts[1])
	}
}

func TestRecordRuntimeCapabilityEvidenceUpsertsUnsupportedCapability(t *testing.T) {
	details := runtimeCapabilityEvidenceDetails(domain.ErrorCapabilityUnsupported, "unsupported", time.Unix(100, 0).UTC())
	if details["runtime_error_class"] != string(domain.ErrorCapabilityUnsupported) || details["observed_from"] != "worker" {
		t.Fatalf("details = %#v, want runtime capability evidence", details)
	}

	errorClass := domain.ErrorCapabilityUnsupported
	if err := recordRuntimeCapabilityEvidence(nil, domain.Job{}, domain.CapabilityChat, nil, "", time.Now()); err != nil {
		t.Fatalf("nil error class should be ignored: %v", err)
	}
	nonCapability := domain.ErrorValidation
	if err := recordRuntimeCapabilityEvidence(nil, domain.Job{}, domain.CapabilityChat, &nonCapability, "", time.Now()); err != nil {
		t.Fatalf("non capability error class should be ignored: %v", err)
	}

	if err := recordRuntimeCapabilityEvidence(nil, domain.Job{}, domain.CapabilityChat, &errorClass, "", time.Now()); err == nil {
		t.Fatal("capability unsupported should require a database writer")
	}
}

func TestRecordCircuitOutcomeRecordsModelScopes(t *testing.T) {
	recorder := &fakeCircuitRecorder{}
	registry := &HandlerRegistry{deps: Dependencies{CircuitRecorder: recorder}}
	errorClass := domain.ErrorUpstream5xx

	if err := registry.recordCircuitOutcome(context.Background(), 1, 2, 3, &errorClass); err != nil {
		t.Fatalf("recordCircuitOutcome returned error: %v", err)
	}

	if len(recorder.calls) != 2 {
		t.Fatalf("calls = %#v, want provider-model and key-model records", recorder.calls)
	}
	if recorder.calls[0].scope != circuit.ScopeProviderModel || recorder.calls[0].id != modelCircuitScopeID(1, 3) || recorder.calls[0].errorClass != errorClass {
		t.Fatalf("provider model call = %#v, want model-scoped upstream failure", recorder.calls[0])
	}
	if recorder.calls[1].scope != circuit.ScopeKeyModel || recorder.calls[1].id != modelCircuitScopeID(2, 3) || recorder.calls[1].errorClass != errorClass {
		t.Fatalf("key model call = %#v, want model-scoped upstream failure", recorder.calls[1])
	}
}

func TestRecordCircuitOutcomeRecordsConfigAuthAtKeyScope(t *testing.T) {
	recorder := &fakeCircuitRecorder{}
	registry := &HandlerRegistry{deps: Dependencies{CircuitRecorder: recorder}}
	errorClass := domain.ErrorConfigAuth

	if err := registry.recordCircuitOutcome(context.Background(), 1, 2, 3, &errorClass); err != nil {
		t.Fatalf("recordCircuitOutcome returned error: %v", err)
	}

	if len(recorder.calls) != 1 || recorder.calls[0].scope != circuit.ScopeKey || recorder.calls[0].id != 2 || recorder.calls[0].errorClass != errorClass {
		t.Fatalf("calls = %#v, want key-scoped config auth failure", recorder.calls)
	}
}

func TestIsRetryableDBTransactionError(t *testing.T) {
	if !isRetryableDBTransactionError(&mysqlDriver.MySQLError{Number: 1213, Message: "Deadlock found when trying to get lock"}) {
		t.Fatal("mysql deadlock should be retryable")
	}
	if !isRetryableDBTransactionError(&mysqlDriver.MySQLError{Number: 1205, Message: "Lock wait timeout exceeded"}) {
		t.Fatal("mysql lock wait timeout should be retryable")
	}
	if !isRetryableDBTransactionError(errors.New("database is locked")) {
		t.Fatal("sqlite locked error should be retryable")
	}
	if isRetryableDBTransactionError(errors.New("validation failed")) {
		t.Fatal("ordinary validation error should not be retryable")
	}
}
