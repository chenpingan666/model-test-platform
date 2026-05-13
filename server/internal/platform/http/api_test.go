package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/datatypes"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"model-test-platform/server/internal/adapters"
	artifactstore "model-test-platform/server/internal/artifacts"
	"model-test-platform/server/internal/domain"
	"model-test-platform/server/internal/security"
	"model-test-platform/server/internal/workers"
)

type fakeExportEnqueuer struct {
	called    bool
	exportID  uint64
	requestID string
	err       error
}

type fakeHTTPKeyCheckEnqueuer struct {
	called        bool
	providerID    uint64
	providerKeyID uint64
	err           error
}

type fakeHTTPRunJobEnqueuer struct {
	calls []uint64
}

func (f *fakeHTTPRunJobEnqueuer) EnqueueRunJob(_ context.Context, _ uint64, jobID uint64, _ string) error {
	f.calls = append(f.calls, jobID)
	return nil
}

type fakeHTTPArtifactStore struct {
	puts []artifactstore.PutRequest
	body string
}

func (f *fakeHTTPArtifactStore) Put(_ context.Context, req artifactstore.PutRequest) (artifactstore.PutResult, error) {
	f.puts = append(f.puts, req)
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return artifactstore.PutResult{}, err
	}
	return artifactstore.PutResult{
		ObjectURI: "memory://" + req.Key,
		SizeBytes: int64(len(data)),
		Checksum:  fmt.Sprintf("checksum-%d", len(data)),
	}, nil
}

func (f *fakeHTTPArtifactStore) Get(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(f.body)), nil
}

func (f *fakeHTTPKeyCheckEnqueuer) EnqueueKeyCheck(_ context.Context, providerID uint64, providerKeyID uint64) error {
	f.called = true
	f.providerID = providerID
	f.providerKeyID = providerKeyID
	return f.err
}

func (f *fakeExportEnqueuer) EnqueueExport(_ context.Context, exportID uint64, requestID string) error {
	f.called = true
	f.exportID = exportID
	f.requestID = requestID
	return f.err
}

func TestResultDTOsProjectAssertionUsageAndArtifactSummaries(t *testing.T) {
	totalTokens := int64(12)
	result := domain.Result{
		ID:               10,
		RunID:            20,
		ProviderID:       30,
		ModelID:          40,
		TestCaseID:       50,
		Capability:       domain.CapabilityChat,
		Status:           domain.ResultPassed,
		AssertionSummary: datatypes.JSONMap{"passed": 2, "total": 3},
		ArtifactRefs: datatypes.JSONMap{
			"artifacts": []any{
				map[string]any{
					"id":         "1",
					"kind":       "raw_response",
					"object_uri": "local://private/raw-response.json",
				},
			},
		},
	}

	costAmount := 0.25
	out := resultDTOs([]domain.Result{result}, map[uint64]domain.UsageRecord{
		result.ID: {
			ID:          99,
			ResultID:    &result.ID,
			TotalTokens: &totalTokens,
			ProviderDetails: datatypes.JSONMap{
				"cache_hit": true,
			},
		},
	}, map[uint64]domain.CostEstimate{
		result.ID: {
			ID:       100,
			ResultID: &result.ID,
			Currency: "USD",
			Amount:   &costAmount,
		},
	}, resultEnrichment{})

	if len(out) != 1 {
		t.Fatalf("len(out) = %d, want 1", len(out))
	}
	if out[0].AssertionsPassed != 2 || out[0].AssertionsTotal != 3 {
		t.Fatalf("assertion counts = %d/%d, want 2/3", out[0].AssertionsPassed, out[0].AssertionsTotal)
	}
	if out[0].Usage["totalTokens"] != totalTokens {
		t.Fatalf("usage totalTokens = %v, want %d", out[0].Usage["totalTokens"], totalTokens)
	}
	if len(out[0].Artifacts) != 1 {
		t.Fatalf("artifact count = %d, want 1", len(out[0].Artifacts))
	}
	if out[0].CostUSD == nil || *out[0].CostUSD != costAmount {
		t.Fatalf("costUsd = %v, want %f", out[0].CostUSD, costAmount)
	}
	artifact := out[0].Artifacts[0].(map[string]any)
	if _, ok := artifact["object_uri"]; ok {
		t.Fatalf("artifact projection leaked object_uri: %#v", artifact)
	}
	if artifact["downloadUrl"] != "/api/v1/artifacts/1" {
		t.Fatalf("artifact downloadUrl = %#v, want safe artifact route", artifact["downloadUrl"])
	}
}

func TestResultDTOsUseLatestUpstreamAttemptMetadata(t *testing.T) {
	result := domain.Result{
		ID:               10,
		RunID:            20,
		JobID:            30,
		ProviderID:       40,
		ModelID:          50,
		TestCaseID:       60,
		Capability:       domain.CapabilityImage,
		Status:           domain.ResultSkipped,
		AssertionSummary: datatypes.JSONMap{"status": "not_evaluated"},
		OutputSummary:    datatypes.JSONMap{"policy_reason": "provider circuit opened"},
	}
	upstreamClass := domain.ErrorUpstream5xx
	skipClass := domain.ErrorPolicySkipped
	attempts := []domain.Attempt{
		{
			ID:               1,
			RunID:            result.RunID,
			JobID:            result.JobID,
			AttemptNo:        1,
			ProviderID:       result.ProviderID,
			ModelID:          result.ModelID,
			TestCaseID:       result.TestCaseID,
			Capability:       result.Capability,
			Status:           domain.ResultError,
			ErrorClass:       &upstreamClass,
			ErrorMessage:     "Bad Gateway",
			RequestMetadata:  datatypes.JSONMap{"endpoint": "https://example.test/v1/images/generations"},
			ResponseMetadata: datatypes.JSONMap{"status_code": 502, "body": "<html>502 Bad Gateway</html>", "headers": map[string]any{"Server": "nginx"}},
			StartedAt:        time.Unix(10, 0).UTC(),
		},
		{
			ID:               2,
			RunID:            result.RunID,
			JobID:            result.JobID,
			AttemptNo:        2,
			ProviderID:       result.ProviderID,
			ModelID:          result.ModelID,
			TestCaseID:       result.TestCaseID,
			Capability:       result.Capability,
			Status:           domain.ResultSkipped,
			ErrorClass:       &skipClass,
			ErrorMessage:     "provider circuit opened",
			RequestMetadata:  datatypes.JSONMap{"policy_skip": true},
			ResponseMetadata: datatypes.JSONMap{},
			StartedAt:        time.Unix(20, 0).UTC(),
		},
	}

	out := resultDTOs([]domain.Result{result}, nil, nil, resultEnrichment{
		attemptsByJob: map[uint64][]domain.Attempt{result.JobID: attempts},
	})

	if len(out) != 1 {
		t.Fatalf("len(out) = %d, want 1", len(out))
	}
	if out[0].RawResponse["status_code"] != 502 || out[0].RawResponse["body"] == nil {
		t.Fatalf("raw response = %#v, want upstream 502 attempt metadata", out[0].RawResponse)
	}
	if out[0].RawRequest["endpoint"] == nil {
		t.Fatalf("raw request = %#v, want paired upstream request metadata", out[0].RawRequest)
	}
}

func TestDownloadArtifactStreamsStoredObject(t *testing.T) {
	db := newHTTPTestDB(t)
	artifact := domain.Artifact{
		Kind:           domain.ArtifactImage,
		ObjectURI:      "memory://runs/1/image.png",
		MimeType:       "image/png",
		SizeBytes:      int64(len("png-bytes")),
		RedactionState: "safe",
	}
	if err := db.Create(&artifact).Error; err != nil {
		t.Fatalf("seed artifact: %v", err)
	}
	router := APIHandlers{DB: db, ArtifactStore: &fakeHTTPArtifactStore{body: "png-bytes"}}.Routes()
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/artifacts/%d", artifact.ID), nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("content type = %q", rec.Header().Get("Content-Type"))
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline;") {
		t.Fatalf("content disposition = %q", rec.Header().Get("Content-Disposition"))
	}
	if rec.Body.String() != "png-bytes" {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestRunActionCancelUsesRunServiceAndCancelsQueuedJobs(t *testing.T) {
	db := newHTTPTestDB(t)
	run := domain.Run{
		SuiteID:        1,
		SuiteVersionID: 1,
		Name:           "run",
		Status:         domain.RunRunning,
		TotalJobs:      2,
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatalf("seed run: %v", err)
	}
	jobs := []domain.Job{
		httpTestJob(run.ID, 1, domain.JobQueued),
		httpTestJob(run.ID, 2, domain.JobRunning),
	}
	if err := db.Create(&jobs).Error; err != nil {
		t.Fatalf("seed jobs: %v", err)
	}

	router := RequestIDMiddleware(APIHandlers{DB: db}.Routes())
	request := httptest.NewRequest(http.MethodPost, "/runs/1/cancel", nil)
	request.Header.Set(RequestIDHeader, "req-cancel")
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s, want 200", response.Code, response.Body.String())
	}
	var body runDTO
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode run response: %v", err)
	}
	if body.Status != domain.RunCanceled || body.Queued != 0 {
		t.Fatalf("body status/queued = %s/%d, want canceled/0", body.Status, body.Queued)
	}
	var canceled domain.Job
	if err := db.First(&canceled, jobs[0].ID).Error; err != nil {
		t.Fatalf("load canceled job: %v", err)
	}
	if canceled.Status != domain.JobCanceled || !strings.Contains(canceled.PolicyReason, "req-cancel") {
		t.Fatalf("job status/reason = %s/%q, want canceled with request id", canceled.Status, canceled.PolicyReason)
	}
	var running domain.Job
	if err := db.First(&running, jobs[1].ID).Error; err != nil {
		t.Fatalf("load running job: %v", err)
	}
	if running.Status != domain.JobRunning {
		t.Fatalf("running job status = %s, want running", running.Status)
	}
}

func TestListRunsOmitsJobsAndGetRunLoadsLimitedJobs(t *testing.T) {
	db := newHTTPTestDB(t)
	run := domain.Run{
		SuiteID:        1,
		SuiteVersionID: 1,
		Name:           "large-run",
		Status:         domain.RunRunning,
		TotalJobs:      3,
		QueuedJobs:     3,
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatalf("seed run: %v", err)
	}
	jobs := []domain.Job{
		httpTestJob(run.ID, 10, domain.JobQueued),
		httpTestJob(run.ID, 11, domain.JobQueued),
		httpTestJob(run.ID, 12, domain.JobQueued),
	}
	for i := range jobs {
		jobs[i].IdempotencyKey = fmt.Sprintf("run-list-job-%d", i)
	}
	if err := db.Create(&jobs).Error; err != nil {
		t.Fatalf("seed jobs: %v", err)
	}

	router := RequestIDMiddleware(APIHandlers{DB: db}.Routes())
	listReq := httptest.NewRequest(http.MethodGet, "/runs", nil)
	listResp := httptest.NewRecorder()
	router.ServeHTTP(listResp, listReq)
	if listResp.Code != http.StatusOK {
		t.Fatalf("list status = %d body = %s, want 200", listResp.Code, listResp.Body.String())
	}
	var listed []runDTO
	if err := json.Unmarshal(listResp.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode runs response: %v", err)
	}
	if len(listed) != 1 || len(listed[0].Jobs) != 0 {
		t.Fatalf("listed runs = %#v, want summary without jobs", listed)
	}

	detailReq := httptest.NewRequest(http.MethodGet, "/runs/"+fmt.Sprint(run.ID)+"?job_limit=2", nil)
	detailResp := httptest.NewRecorder()
	router.ServeHTTP(detailResp, detailReq)
	if detailResp.Code != http.StatusOK {
		t.Fatalf("detail status = %d body = %s, want 200", detailResp.Code, detailResp.Body.String())
	}
	var detail runDTO
	if err := json.Unmarshal(detailResp.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode run detail: %v", err)
	}
	if detail.ID != fmt.Sprint(run.ID) || len(detail.Jobs) != 2 || detail.TotalJobs != 3 {
		t.Fatalf("detail = %#v, want run detail with two limited jobs and total 3", detail)
	}
}

func TestListResultsAppliesFiltersPaginationAndHeaders(t *testing.T) {
	db := newHTTPTestDB(t)
	latencyLow := int64(50)
	latencyHigh := int64(250)
	now := time.Date(2026, 5, 9, 10, 0, 0, 0, time.UTC)
	results := []domain.Result{
		{
			RunID:            1,
			JobID:            1,
			AttemptID:        1,
			ProviderID:       1,
			ProviderKeyID:    1,
			ModelID:          11,
			TestCaseID:       1,
			Capability:       domain.CapabilityChat,
			Status:           domain.ResultPassed,
			LatencyMillis:    &latencyLow,
			FinishedAt:       &now,
			Timestamped:      domain.Timestamped{CreatedAt: now.Add(-time.Hour)},
			OutputSummary:    datatypes.JSONMap{"content": "old"},
			AssertionSummary: datatypes.JSONMap{"passed": 1, "total": 1},
		},
		{
			RunID:            2,
			JobID:            2,
			AttemptID:        2,
			ProviderID:       1,
			ProviderKeyID:    1,
			ModelID:          22,
			TestCaseID:       2,
			Capability:       domain.CapabilityChat,
			Status:           domain.ResultFailed,
			LatencyMillis:    &latencyHigh,
			FinishedAt:       &now,
			Timestamped:      domain.Timestamped{CreatedAt: now},
			OutputSummary:    datatypes.JSONMap{"content": "new"},
			AssertionSummary: datatypes.JSONMap{"passed": 0, "total": 1},
		},
	}
	if err := db.Create(&results).Error; err != nil {
		t.Fatalf("seed results: %v", err)
	}
	totalTokens := int64(3)
	if err := db.Create(&domain.UsageRecord{
		RunID:       results[1].RunID,
		JobID:       results[1].JobID,
		AttemptID:   results[1].AttemptID,
		ResultID:    &results[1].ID,
		ProviderID:  results[1].ProviderID,
		ModelID:     results[1].ModelID,
		TotalTokens: &totalTokens,
	}).Error; err != nil {
		t.Fatalf("seed usage: %v", err)
	}

	router := APIHandlers{DB: db, Adapters: adapters.MustDefaultRegistry()}.Routes()
	request := httptest.NewRequest(http.MethodGet, "/results?status=failed&model_id=22&latency_min=100&limit=10", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s, want 200", response.Code, response.Body.String())
	}
	if response.Header().Get("X-Total-Count") != "1" || response.Header().Get("X-Limit") != "10" || response.Header().Get("X-Offset") != "0" {
		t.Fatalf("pagination headers = total %q limit %q offset %q, want 1/10/0", response.Header().Get("X-Total-Count"), response.Header().Get("X-Limit"), response.Header().Get("X-Offset"))
	}
	var body []resultDTO
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode results response: %v", err)
	}
	if len(body) != 1 || body[0].ID != "2" || body[0].Status != domain.ResultFailed {
		t.Fatalf("body = %#v, want failed result 2", body)
	}
	if body[0].Usage["totalTokens"] != float64(totalTokens) {
		t.Fatalf("usage total tokens = %v, want %d", body[0].Usage["totalTokens"], totalTokens)
	}
}

func TestCreateProviderAndKeyUseServiceEncryptionAndQueueCheck(t *testing.T) {
	db := newHTTPTestDB(t)
	cipher := newHTTPTestCipher(t)
	keyEnqueuer := &fakeHTTPKeyCheckEnqueuer{}
	router := RequestIDMiddleware(APIHandlers{DB: db, Cipher: cipher, KeyCheckEnqueuer: keyEnqueuer}.Routes())

	providerReq := httptest.NewRequest(http.MethodPost, "/providers", strings.NewReader(`{"name":"New API West","kind":"newapi-compatible","baseUrl":"https://gateway.example.test/v1","timeoutMs":45000,"ratePolicy":"300 rpm"}`))
	providerReq.Header.Set("Content-Type", "application/json")
	providerReq.Header.Set(RequestIDHeader, "req-provider")
	providerResp := httptest.NewRecorder()
	router.ServeHTTP(providerResp, providerReq)
	if providerResp.Code != http.StatusCreated {
		t.Fatalf("provider status = %d body = %s, want 201", providerResp.Code, providerResp.Body.String())
	}
	var provider providerDTO
	if err := json.Unmarshal(providerResp.Body.Bytes(), &provider); err != nil {
		t.Fatalf("decode provider: %v", err)
	}

	keyReq := httptest.NewRequest(http.MethodPost, "/providers/"+provider.ID+"/keys", strings.NewReader(`{"name":"primary","secret":"sk-test-secret123456","owner":"ops"}`))
	keyReq.Header.Set("Content-Type", "application/json")
	keyReq.Header.Set(RequestIDHeader, "req-key")
	keyResp := httptest.NewRecorder()
	router.ServeHTTP(keyResp, keyReq)
	if keyResp.Code != http.StatusCreated {
		t.Fatalf("key status = %d body = %s, want 201", keyResp.Code, keyResp.Body.String())
	}
	if !keyEnqueuer.called {
		t.Fatal("key check was not enqueued")
	}
	var keyBody keyDTO
	if err := json.Unmarshal(keyResp.Body.Bytes(), &keyBody); err != nil {
		t.Fatalf("decode key: %v", err)
	}
	if strings.Contains(keyResp.Body.String(), "sk-test-secret123456") || keyBody.KeyPreview == "" {
		t.Fatalf("key response leaked secret or missing preview: %s", keyResp.Body.String())
	}
	var key domain.ProviderKey
	if err := db.First(&key, keyEnqueuer.providerKeyID).Error; err != nil {
		t.Fatalf("load key: %v", err)
	}
	if string(key.KeyCiphertext) == "sk-test-secret123456" || key.KeyFingerprint == "" {
		t.Fatalf("stored key leaked plaintext or missing fingerprint: %#v", key)
	}
}

func TestProviderAndKeyAPIsValidateUpdateAndHideDeleted(t *testing.T) {
	db := newHTTPTestDB(t)
	cipher := newHTTPTestCipher(t)
	router := RequestIDMiddleware(APIHandlers{DB: db, Cipher: cipher}.Routes())

	invalidReq := httptest.NewRequest(http.MethodPost, "/providers", strings.NewReader(`{"name":"bad","kind":"openai-compatible","baseUrl":"ftp://bad.example"}`))
	invalidReq.Header.Set("Content-Type", "application/json")
	invalidResp := httptest.NewRecorder()
	router.ServeHTTP(invalidResp, invalidReq)
	if invalidResp.Code != http.StatusBadRequest {
		t.Fatalf("invalid provider status = %d body = %s, want 400", invalidResp.Code, invalidResp.Body.String())
	}

	providerReq := httptest.NewRequest(http.MethodPost, "/providers", strings.NewReader(`{"name":"Provider CRUD","kind":"openai-compatible","baseUrl":"https://api.example.test/v1","timeoutMs":30000,"metadata":{"owner":"ops","create_path":"/v1/tasks","poll_path":"/v1/tasks/{task_id}","task_id_path":"data.id","status_path":"data.status","artifact_urls_path":"data.artifacts[*].url","poll_interval_ms":1500,"deadline_ms":120000},"budgetPolicy":{"maxCost":10}}`))
	providerReq.Header.Set("Content-Type", "application/json")
	providerResp := httptest.NewRecorder()
	router.ServeHTTP(providerResp, providerReq)
	if providerResp.Code != http.StatusCreated {
		t.Fatalf("provider status = %d body = %s, want 201", providerResp.Code, providerResp.Body.String())
	}
	var provider providerDTO
	if err := json.Unmarshal(providerResp.Body.Bytes(), &provider); err != nil {
		t.Fatalf("decode provider: %v", err)
	}
	if provider.Owner != "ops" {
		t.Fatalf("provider owner = %q, want ops", provider.Owner)
	}
	createdMetadata := map[string]any{
		"owner":              "ops",
		"create_path":        "/v1/tasks",
		"poll_path":          "/v1/tasks/{task_id}",
		"task_id_path":       "data.id",
		"status_path":        "data.status",
		"artifact_urls_path": "data.artifacts[*].url",
		"poll_interval_ms":   float64(1500),
		"deadline_ms":        float64(120000),
	}
	if len(provider.Metadata) != len(createdMetadata) {
		t.Fatalf("provider metadata = %#v, want complete metadata %#v", provider.Metadata, createdMetadata)
	}
	assertProviderMetadata(t, provider.Metadata, createdMetadata)

	updateProviderReq := httptest.NewRequest(http.MethodPut, "/providers/"+provider.ID, strings.NewReader(`{"name":"Provider CRUD","kind":"async-media","baseUrl":"https://api.example.test/v1","timeoutMs":30000,"metadata":{"owner":"media","create_path":"/v2/media/jobs","poll_path":"/v2/media/jobs/{task_id}","task_id_path":"job.id","status_path":"job.state","artifact_urls_path":"job.outputs[*].url","poll_interval_ms":2500,"deadline_ms":300000},"budgetPolicy":{"maxCost":20}}`))
	updateProviderReq.Header.Set("Content-Type", "application/json")
	updateProviderResp := httptest.NewRecorder()
	router.ServeHTTP(updateProviderResp, updateProviderReq)
	if updateProviderResp.Code != http.StatusOK {
		t.Fatalf("update provider status = %d body = %s, want 200", updateProviderResp.Code, updateProviderResp.Body.String())
	}
	var updatedProvider providerDTO
	if err := json.Unmarshal(updateProviderResp.Body.Bytes(), &updatedProvider); err != nil {
		t.Fatalf("decode updated provider: %v", err)
	}
	if updatedProvider.Owner != "media" {
		t.Fatalf("updated provider owner = %q, want media", updatedProvider.Owner)
	}
	updatedMetadata := map[string]any{
		"create_path":        "/v2/media/jobs",
		"poll_path":          "/v2/media/jobs/{task_id}",
		"task_id_path":       "job.id",
		"status_path":        "job.state",
		"artifact_urls_path": "job.outputs[*].url",
		"poll_interval_ms":   float64(2500),
		"deadline_ms":        float64(300000),
	}
	assertProviderMetadata(t, updatedProvider.Metadata, updatedMetadata)

	keyReq := httptest.NewRequest(http.MethodPost, "/providers/"+provider.ID+"/keys", strings.NewReader(`{"name":"primary","secret":"sk-test-secret123456","owner":"ops"}`))
	keyReq.Header.Set("Content-Type", "application/json")
	keyResp := httptest.NewRecorder()
	router.ServeHTTP(keyResp, keyReq)
	if keyResp.Code != http.StatusCreated {
		t.Fatalf("key status = %d body = %s, want 201", keyResp.Code, keyResp.Body.String())
	}
	var key keyDTO
	if err := json.Unmarshal(keyResp.Body.Bytes(), &key); err != nil {
		t.Fatalf("decode key: %v", err)
	}

	updateReq := httptest.NewRequest(http.MethodPut, "/provider-keys/"+key.ID, strings.NewReader(`{"name":"primary-prod","owner":"platform","labels":{"tier":"prod"}}`))
	updateReq.Header.Set("Content-Type", "application/json")
	updateResp := httptest.NewRecorder()
	router.ServeHTTP(updateResp, updateReq)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update key status = %d body = %s, want 200", updateResp.Code, updateResp.Body.String())
	}
	var updated keyDTO
	if err := json.Unmarshal(updateResp.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated key: %v", err)
	}
	if updated.Label != "primary-prod" || updated.Owner != "platform" {
		t.Fatalf("updated key = %#v, want metadata update", updated)
	}

	deleteKeyReq := httptest.NewRequest(http.MethodDelete, "/provider-keys/"+key.ID, nil)
	deleteKeyResp := httptest.NewRecorder()
	router.ServeHTTP(deleteKeyResp, deleteKeyReq)
	if deleteKeyResp.Code != http.StatusNoContent {
		t.Fatalf("delete key status = %d body = %s, want 204", deleteKeyResp.Code, deleteKeyResp.Body.String())
	}
	listKeysReq := httptest.NewRequest(http.MethodGet, "/providers/"+provider.ID+"/keys", nil)
	listKeysResp := httptest.NewRecorder()
	router.ServeHTTP(listKeysResp, listKeysReq)
	var keys []keyDTO
	if err := json.Unmarshal(listKeysResp.Body.Bytes(), &keys); err != nil {
		t.Fatalf("decode listed keys: %v", err)
	}
	if len(keys) != 0 {
		t.Fatalf("listed deleted keys = %#v, want none", keys)
	}
	checkDeletedReq := httptest.NewRequest(http.MethodPost, "/provider-keys/"+key.ID+"/check", nil)
	checkDeletedResp := httptest.NewRecorder()
	router.ServeHTTP(checkDeletedResp, checkDeletedReq)
	if checkDeletedResp.Code != http.StatusNotFound {
		t.Fatalf("check deleted key status = %d body = %s, want 404", checkDeletedResp.Code, checkDeletedResp.Body.String())
	}

	listProvidersReq := httptest.NewRequest(http.MethodGet, "/providers", nil)
	listProvidersResp := httptest.NewRecorder()
	router.ServeHTTP(listProvidersResp, listProvidersReq)
	var providers []providerDTO
	if err := json.Unmarshal(listProvidersResp.Body.Bytes(), &providers); err != nil {
		t.Fatalf("decode providers: %v", err)
	}
	if len(providers) != 1 || providers[0].ID != provider.ID {
		t.Fatalf("listed providers = %#v, want updated provider", providers)
	}
	assertProviderMetadata(t, providers[0].Metadata, updatedMetadata)

	deleteProviderReq := httptest.NewRequest(http.MethodDelete, "/providers/"+provider.ID, nil)
	deleteProviderResp := httptest.NewRecorder()
	router.ServeHTTP(deleteProviderResp, deleteProviderReq)
	if deleteProviderResp.Code != http.StatusNoContent {
		t.Fatalf("delete provider status = %d body = %s, want 204", deleteProviderResp.Code, deleteProviderResp.Body.String())
	}
	listDeletedProvidersReq := httptest.NewRequest(http.MethodGet, "/providers", nil)
	listDeletedProvidersResp := httptest.NewRecorder()
	router.ServeHTTP(listDeletedProvidersResp, listDeletedProvidersReq)
	var deletedProviders []providerDTO
	if err := json.Unmarshal(listDeletedProvidersResp.Body.Bytes(), &deletedProviders); err != nil {
		t.Fatalf("decode providers after delete: %v", err)
	}
	if len(deletedProviders) != 0 {
		t.Fatalf("listed deleted providers = %#v, want none", deletedProviders)
	}
}

func assertProviderMetadata(t *testing.T, got map[string]any, want map[string]any) {
	t.Helper()
	for key, wantValue := range want {
		if got[key] != wantValue {
			t.Fatalf("provider metadata[%q] = %#v, want %#v; metadata = %#v", key, got[key], wantValue, got)
		}
	}
}

func TestCreateKeyReturnsErrorWhenQueueFails(t *testing.T) {
	db := newHTTPTestDB(t)
	cipher := newHTTPTestCipher(t)
	keyEnqueuer := &fakeHTTPKeyCheckEnqueuer{err: context.Canceled}
	router := RequestIDMiddleware(APIHandlers{DB: db, Cipher: cipher, KeyCheckEnqueuer: keyEnqueuer}.Routes())
	provider := domain.Provider{Name: "queue-provider", DisplayName: "Provider", Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.example.test/v1", TimeoutMillis: 30000, Status: domain.StatusActive}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/providers/%d/keys", provider.ID), strings.NewReader(`{"name":"primary","secret":"sk-test-secret123456"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d body = %s, want 500", response.Code, response.Body.String())
	}
}

func TestCheckProviderKeyQueuesThroughService(t *testing.T) {
	db := newHTTPTestDB(t)
	cipher := newHTTPTestCipher(t)
	keyEnqueuer := &fakeHTTPKeyCheckEnqueuer{}
	provider := domain.Provider{Name: "provider-check", DisplayName: "Provider", Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.example.test/v1", TimeoutMillis: 30000, Status: domain.StatusActive}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{ProviderID: provider.ID, Name: "key", KeyCiphertext: []byte("cipher"), KeyNonce: []byte("nonce"), KeyFingerprint: "fp-check", Status: domain.StatusActive}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	router := RequestIDMiddleware(APIHandlers{DB: db, Cipher: cipher, KeyCheckEnqueuer: keyEnqueuer}.Routes())
	request := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/provider-keys/%d/check", key.ID), nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d body = %s, want 202", response.Code, response.Body.String())
	}
	if !keyEnqueuer.called || keyEnqueuer.providerKeyID != key.ID {
		t.Fatalf("enqueuer = %#v, want key check queued", keyEnqueuer)
	}
	var updated domain.ProviderKey
	if err := db.First(&updated, key.ID).Error; err != nil {
		t.Fatalf("load key: %v", err)
	}
	if updated.LastCheckStatus != "queued" {
		t.Fatalf("last check status = %q, want queued", updated.LastCheckStatus)
	}
}

func TestDiscoverProviderModelsAndCapabilityMatrix(t *testing.T) {
	db := newHTTPTestDB(t)
	cipher := newHTTPTestCipher(t)
	secret := "sk-test-secret123456"
	encrypted, err := cipher.Encrypt(secret, []byte("provider:1"))
	if err != nil {
		t.Fatalf("encrypt key: %v", err)
	}
	provider := domain.Provider{ID: 1, Name: "provider-discovery", DisplayName: "Provider", Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.example.test/v1", TimeoutMillis: 30000, Status: domain.StatusActive}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{ProviderID: provider.ID, Name: "key", KeyCiphertext: encrypted.Ciphertext, KeyNonce: encrypted.Nonce, KeyFingerprint: "fp-discovery", Status: domain.StatusActive}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	registry, err := adapters.NewRegistry(httpFakeCatalogAdapter{})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	router := APIHandlers{
		DB:             db,
		Adapters:       registry,
		Cipher:         cipher,
		SecretResolver: workers.GormSecretResolver{DB: db, Cipher: cipher},
	}.Routes()

	request := httptest.NewRequest(http.MethodPost, "/providers/1/models/discover", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("discover status = %d body = %s, want 202", response.Code, response.Body.String())
	}

	matrixReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/models/capabilities?capability=vision&provider_key_id=%d&confidence=heuristic", key.ID), nil)
	matrixResp := httptest.NewRecorder()
	router.ServeHTTP(matrixResp, matrixReq)
	if matrixResp.Code != http.StatusOK {
		t.Fatalf("matrix status = %d body = %s, want 200", matrixResp.Code, matrixResp.Body.String())
	}
	var rows []capabilityMatrixDTO
	if err := json.Unmarshal(matrixResp.Body.Bytes(), &rows); err != nil {
		t.Fatalf("decode matrix: %v", err)
	}
	if len(rows) != 1 || rows[0].ExternalModelID != "gpt-4o-mini" || rows[0].Capability != domain.CapabilityVision || rows[0].KeyAvailability["available"] != 1 {
		t.Fatalf("matrix rows = %#v, want vision row with availability", rows)
	}
	if rows[0].Source != domain.CapabilitySourceHeuristic {
		t.Fatalf("matrix source = %s, want heuristic for vision", rows[0].Source)
	}

	historyReq := httptest.NewRequest(http.MethodGet, "/models/discovery-runs?provider_id=1", nil)
	historyResp := httptest.NewRecorder()
	router.ServeHTTP(historyResp, historyReq)
	if historyResp.Code != http.StatusOK {
		t.Fatalf("history status = %d body = %s, want 200", historyResp.Code, historyResp.Body.String())
	}
	var history []discoveryRunDTO
	if err := json.Unmarshal(historyResp.Body.Bytes(), &history); err != nil {
		t.Fatalf("decode history: %v", err)
	}
	if len(history) != 1 || history[0].ProviderKeyID != fmt.Sprint(key.ID) || history[0].Discovered != 1 || history[0].AdapterID != "http-fake-catalog" {
		t.Fatalf("history = %#v, want discovered run details", history)
	}
}

func TestTriggerProbeUpdatesCapabilityAndAvailability(t *testing.T) {
	db := newHTTPTestDB(t)
	cipher := newHTTPTestCipher(t)
	secret := "sk-test-secret123456"
	encrypted, err := cipher.Encrypt(secret, []byte("provider:1"))
	if err != nil {
		t.Fatalf("encrypt key: %v", err)
	}
	provider := domain.Provider{ID: 1, Name: "provider-probe", DisplayName: "Provider", Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.example.test/v1", TimeoutMillis: 30000, Status: domain.StatusActive}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := domain.ProviderKey{ProviderID: provider.ID, Name: "key", KeyCiphertext: encrypted.Ciphertext, KeyNonce: encrypted.Nonce, KeyFingerprint: "fp-probe", Status: domain.StatusActive}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	model := domain.Model{ProviderID: provider.ID, ExternalID: "gpt-4o-mini", DisplayName: "GPT", Status: domain.StatusActive}
	if err := db.Create(&model).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	registry, err := adapters.NewRegistry(httpFakeCatalogAdapter{})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	router := APIHandlers{DB: db, Adapters: registry, SecretResolver: workers.GormSecretResolver{DB: db, Cipher: cipher}}.Routes()
	request := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/models/%d/probe", model.ID), strings.NewReader(fmt.Sprintf(`{"providerKeyId":%d,"capability":"chat"}`, key.ID)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusAccepted {
		t.Fatalf("probe status = %d body = %s, want 202", response.Code, response.Body.String())
	}
	var body modelDTO
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode model: %v", err)
	}
	if len(body.Capabilities) != 1 || body.Capabilities[0].Capability != domain.CapabilityChat || !body.Capabilities[0].Supported {
		t.Fatalf("body capabilities = %#v, want supported chat", body.Capabilities)
	}
	var availability domain.KeyModelAvailability
	if err := db.Where("provider_key_id = ? AND model_id = ?", key.ID, model.ID).First(&availability).Error; err != nil {
		t.Fatalf("load availability: %v", err)
	}
	if !availability.Available || availability.Status != domain.ProbePassed {
		t.Fatalf("availability = %#v, want available/passed", availability)
	}
}

func TestSuiteTargetCandidatesFilterByNumericQuerySelectors(t *testing.T) {
	db := newHTTPTestDB(t)
	firstProvider, _, firstModel := seedHTTPPreviewTarget(t, db)
	secondProvider := domain.Provider{
		Name:          "provider-filter-second",
		DisplayName:   "Second Provider",
		Protocol:      domain.ProtocolOpenAICompatible,
		BaseURL:       "https://second.example.test/v1",
		TimeoutMillis: 30000,
		Status:        domain.StatusActive,
		HealthStatus:  domain.HealthHealthy,
	}
	if err := db.Create(&secondProvider).Error; err != nil {
		t.Fatalf("seed second provider: %v", err)
	}
	secondKey := domain.ProviderKey{ProviderID: secondProvider.ID, Name: "key", KeyCiphertext: []byte("cipher"), KeyNonce: []byte("nonce"), KeyFingerprint: "fp-filter-second", Status: domain.StatusActive, HealthStatus: domain.HealthHealthy}
	if err := db.Create(&secondKey).Error; err != nil {
		t.Fatalf("seed second key: %v", err)
	}
	secondModel := domain.Model{ProviderID: secondProvider.ID, ExternalID: "second-filter-model", DisplayName: "Second Filter Model", DiscoverySource: "manual", Status: domain.StatusActive}
	if err := db.Create(&secondModel).Error; err != nil {
		t.Fatalf("seed second model: %v", err)
	}
	if err := db.Create(&domain.ModelCapability{
		ProviderID:  secondProvider.ID,
		ModelID:     secondModel.ID,
		Capability:  domain.CapabilityChat,
		Source:      domain.CapabilitySourceManual,
		Confidence:  string(domain.CapabilitySourceManual),
		ProbeStatus: domain.ProbePassed,
	}).Error; err != nil {
		t.Fatalf("seed second capability: %v", err)
	}
	if err := db.Model(&domain.Model{}).Where("id = ?", firstModel.ID).Update("external_id", "first-filter-model").Error; err != nil {
		t.Fatalf("rename first model: %v", err)
	}
	router := APIHandlers{DB: db, Adapters: adapters.MustDefaultRegistry()}.Routes()

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/suites/target-candidates?provider_id=%d&capability=chat&runnable=true", firstProvider.ID), nil)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("target candidates status = %d body = %s, want 200", resp.Code, resp.Body.String())
	}
	var body suiteTargetCandidatesDTO
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode target candidates: %v", err)
	}
	if len(body.Models) != 1 || body.Models[0].ProviderID != fmt.Sprint(firstProvider.ID) || body.Models[0].ModelID != "first-filter-model" {
		t.Fatalf("target candidates = %#v, want only provider %d", body.Models, firstProvider.ID)
	}
	if body.Models[0].ProviderID == fmt.Sprint(secondProvider.ID) {
		t.Fatalf("target candidates leaked provider %d", secondProvider.ID)
	}
}

func TestManualModelCreateAndUpdateAPIsPersistCapabilitiesAndPricing(t *testing.T) {
	db := newHTTPTestDB(t)
	provider := domain.Provider{
		Name:          "manual-provider",
		DisplayName:   "Manual Provider",
		Protocol:      domain.ProtocolOpenAICompatible,
		BaseURL:       "https://api.example.test/v1",
		TimeoutMillis: 30000,
		Status:        domain.StatusActive,
	}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	router := APIHandlers{DB: db}.Routes()

	createReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/providers/%d/models", provider.ID), strings.NewReader(`{
		"externalModelId":"manual-chat-1",
		"displayName":"Manual Chat",
		"owner":"ops",
		"family":"manual",
		"status":"active",
		"contextWindow":8192,
		"modalities":["text"],
		"metadata":{"tier":"gold"},
		"capabilities":["chat","vision"],
		"pricing":{"currency":"USD","inputTokenUnitPrice":0.001,"outputTokenUnitPrice":0.002}
	}`))
	createReq.Header.Set("Content-Type", "application/json")
	createResp := httptest.NewRecorder()
	router.ServeHTTP(createResp, createReq)
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create model status = %d body = %s, want 201", createResp.Code, createResp.Body.String())
	}
	var created modelDTO
	if err := json.Unmarshal(createResp.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created model: %v", err)
	}
	if created.ModelID != "manual-chat-1" || created.DisplayName != "Manual Chat" || len(created.Capabilities) != 2 {
		t.Fatalf("created model = %#v, want manual model with capabilities", created)
	}

	var model domain.Model
	if err := db.Where("external_id = ?", "manual-chat-1").First(&model).Error; err != nil {
		t.Fatalf("load manual model: %v", err)
	}
	if model.DiscoverySource != "manual" || fmt.Sprint(model.Metadata["context_window"]) != "8192" || model.Metadata["definition_source"] != "manual" {
		t.Fatalf("model = %#v, want manual metadata", model)
	}
	var capabilities int64
	if err := db.Model(&domain.ModelCapability{}).Where("model_id = ? AND source = ?", model.ID, domain.CapabilitySourceManual).Count(&capabilities).Error; err != nil {
		t.Fatalf("count capabilities: %v", err)
	}
	if capabilities != 2 {
		t.Fatalf("manual capabilities = %d, want 2", capabilities)
	}
	var pricing domain.ModelPricing
	if err := db.Where("model_id = ?", model.ID).First(&pricing).Error; err != nil {
		t.Fatalf("load pricing: %v", err)
	}
	if pricing.InputTokenUnitPrice == nil || *pricing.InputTokenUnitPrice != 0.001 || pricing.OutputTokenUnitPrice == nil || *pricing.OutputTokenUnitPrice != 0.002 {
		t.Fatalf("pricing = %#v, want token prices", pricing)
	}

	updateReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/models/%d", model.ID), strings.NewReader(`{
		"externalModelId":"manual-chat-2",
		"displayName":"Manual Chat 2",
		"status":"disabled",
		"contextWindow":16384,
		"capabilities":["chat"],
		"pricing":{"currency":"USD","inputTokenUnitPrice":0.003,"outputTokenUnitPrice":0.004}
	}`))
	updateReq.Header.Set("Content-Type", "application/json")
	updateResp := httptest.NewRecorder()
	router.ServeHTTP(updateResp, updateReq)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update model status = %d body = %s, want 200", updateResp.Code, updateResp.Body.String())
	}
	var updated modelDTO
	if err := json.Unmarshal(updateResp.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated model: %v", err)
	}
	if updated.ModelID != "manual-chat-2" || updated.DisplayName != "Manual Chat 2" {
		t.Fatalf("updated model = %#v, want changed model identity", updated)
	}
	if err := db.First(&model, model.ID).Error; err != nil {
		t.Fatalf("reload model: %v", err)
	}
	if fmt.Sprint(model.Metadata["context_window"]) != "16384" || model.Status != domain.StatusDisabled {
		t.Fatalf("reloaded model = %#v, want disabled with updated context", model)
	}
	if err := db.Where("model_id = ?", model.ID).First(&pricing).Error; err != nil {
		t.Fatalf("reload pricing: %v", err)
	}
	if pricing.InputTokenUnitPrice == nil || *pricing.InputTokenUnitPrice != 0.003 || pricing.OutputTokenUnitPrice == nil || *pricing.OutputTokenUnitPrice != 0.004 {
		t.Fatalf("updated pricing = %#v, want updated token prices", pricing)
	}
}

func TestFixtureCRUDAPIsCreateListUpdateAndHideDeleted(t *testing.T) {
	db := newHTTPTestDB(t)
	router := APIHandlers{DB: db}.Routes()

	createReq := httptest.NewRequest(http.MethodPost, "/fixtures", strings.NewReader(`{"name":"Prompt text","kind":"text","content":"hello fixture","metadata":{"group":"smoke"}}`))
	createReq.Header.Set("Content-Type", "application/json")
	createResp := httptest.NewRecorder()
	router.ServeHTTP(createResp, createReq)
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create fixture status = %d body = %s, want 201", createResp.Code, createResp.Body.String())
	}
	var created fixtureDTO
	if err := json.Unmarshal(createResp.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if created.ID == "" || created.Name != "Prompt text" || created.Kind != "text" || created.Content != "hello fixture" {
		t.Fatalf("created fixture = %#v, want text fixture", created)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/fixtures?kind=text", nil)
	listResp := httptest.NewRecorder()
	router.ServeHTTP(listResp, listReq)
	if listResp.Code != http.StatusOK {
		t.Fatalf("list fixture status = %d body = %s, want 200", listResp.Code, listResp.Body.String())
	}
	var listed []fixtureDTO
	if err := json.Unmarshal(listResp.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode fixtures: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("listed fixtures = %#v, want created fixture", listed)
	}

	updateReq := httptest.NewRequest(http.MethodPut, "/fixtures/"+created.ID, strings.NewReader(`{"name":"Updated prompt","kind":"text","content":{"text":"updated"},"sourceUrl":"https://example.test/prompt.txt","checksum":"sha256-test"}`))
	updateReq.Header.Set("Content-Type", "application/json")
	updateResp := httptest.NewRecorder()
	router.ServeHTTP(updateResp, updateReq)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update fixture status = %d body = %s, want 200", updateResp.Code, updateResp.Body.String())
	}
	var updated fixtureDTO
	if err := json.Unmarshal(updateResp.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated fixture: %v", err)
	}
	content, ok := updated.Content.(map[string]any)
	if updated.Name != "Updated prompt" || updated.SourceURL == "" || updated.Checksum != "sha256-test" || !ok || content["text"] != "updated" {
		t.Fatalf("updated fixture = %#v, want updated metadata/content", updated)
	}

	deleteReq := httptest.NewRequest(http.MethodDelete, "/fixtures/"+created.ID, nil)
	deleteResp := httptest.NewRecorder()
	router.ServeHTTP(deleteResp, deleteReq)
	if deleteResp.Code != http.StatusNoContent {
		t.Fatalf("delete fixture status = %d body = %s, want 204", deleteResp.Code, deleteResp.Body.String())
	}
	getDeletedReq := httptest.NewRequest(http.MethodGet, "/fixtures/"+created.ID, nil)
	getDeletedResp := httptest.NewRecorder()
	router.ServeHTTP(getDeletedResp, getDeletedReq)
	if getDeletedResp.Code != http.StatusNotFound {
		t.Fatalf("get deleted fixture status = %d body = %s, want 404", getDeletedResp.Code, getDeletedResp.Body.String())
	}
}

func TestFixtureMultipartUploadStoresArtifact(t *testing.T) {
	db := newHTTPTestDB(t)
	store := &fakeHTTPArtifactStore{}
	router := APIHandlers{DB: db, ArtifactStore: store}.Routes()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	fields := map[string]string{
		"name":        "Image prompt",
		"kind":        "image",
		"metadata":    `{"group":"media"}`,
		"contentType": "image/png",
	}
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatalf("write field %s: %v", name, err)
		}
	}
	part, err := writer.CreateFormFile("file", "prompt.png")
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := part.Write([]byte("image-bytes")); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/fixtures", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("upload fixture status = %d body = %s, want 201", response.Code, response.Body.String())
	}
	var created fixtureDTO
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if created.ArtifactID == "" || created.Checksum != "checksum-11" || created.Kind != "image" {
		t.Fatalf("created fixture = %#v, want image fixture artifact", created)
	}
	if len(store.puts) != 1 || store.puts[0].ContentType != "image/png" {
		t.Fatalf("store puts = %#v, want one image/png put", store.puts)
	}
	var artifact domain.Artifact
	if err := db.First(&artifact, created.ArtifactID).Error; err != nil {
		t.Fatalf("load artifact: %v", err)
	}
	if artifact.ObjectURI != "memory://prompt.png" || artifact.SizeBytes != int64(len("image-bytes")) || artifact.Kind != domain.ArtifactImage {
		t.Fatalf("artifact = %#v, want stored image artifact", artifact)
	}
}

func TestTestCaseRenderAPIUsesModelProviderSuiteRuntimeAndFixtures(t *testing.T) {
	db := newHTTPTestDB(t)
	provider, key, model := seedHTTPPreviewTarget(t, db)
	router := APIHandlers{DB: db}.Routes()

	fixtureReq := httptest.NewRequest(http.MethodPost, "/fixtures", strings.NewReader(`{"name":"Prompt fixture","kind":"text","content":"fixture body"}`))
	fixtureReq.Header.Set("Content-Type", "application/json")
	fixtureResp := httptest.NewRecorder()
	router.ServeHTTP(fixtureResp, fixtureReq)
	if fixtureResp.Code != http.StatusCreated {
		t.Fatalf("fixture status = %d body = %s, want 201", fixtureResp.Code, fixtureResp.Body.String())
	}
	var fixture fixtureDTO
	if err := json.Unmarshal(fixtureResp.Body.Bytes(), &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}

	caseReq := httptest.NewRequest(http.MethodPost, "/test-cases", strings.NewReader(fmt.Sprintf(`{
		"name":"render case",
		"capability":"chat",
		"requestTemplate":{
			"model":"{{ model.external_id }}",
			"provider":"{{ provider.name }}",
			"keyOwner":"{{ key.owner }}",
			"input":"{{ fixture.prompt.text }}",
			"suite":"{{ suite.name }}",
			"trace":"{{ runtime.trace_id }}"
		},
		"fixtureRefs":{"prompt":{"id":%s,"kind":"text"}},
		"assertions":[{"kind":"contains","path":"content","expected":"ok"}]
	}`, fixture.ID)))
	caseReq.Header.Set("Content-Type", "application/json")
	caseResp := httptest.NewRecorder()
	router.ServeHTTP(caseResp, caseReq)
	if caseResp.Code != http.StatusCreated {
		t.Fatalf("case status = %d body = %s, want 201", caseResp.Code, caseResp.Body.String())
	}
	var testCase testCaseDTO
	if err := json.Unmarshal(caseResp.Body.Bytes(), &testCase); err != nil {
		t.Fatalf("decode test case: %v", err)
	}

	suiteReq := httptest.NewRequest(http.MethodPost, "/suites", strings.NewReader(fmt.Sprintf(`{"name":"render suite","cases":[{"testCaseId":%s}]}`, testCase.ID)))
	suiteReq.Header.Set("Content-Type", "application/json")
	suiteResp := httptest.NewRecorder()
	router.ServeHTTP(suiteResp, suiteReq)
	if suiteResp.Code != http.StatusCreated {
		t.Fatalf("suite status = %d body = %s, want 201", suiteResp.Code, suiteResp.Body.String())
	}
	var suite suiteDTO
	if err := json.Unmarshal(suiteResp.Body.Bytes(), &suite); err != nil {
		t.Fatalf("decode suite: %v", err)
	}

	renderReq := httptest.NewRequest(http.MethodPost, "/test-case-versions/"+testCase.CurrentVersionID+"/render", strings.NewReader(fmt.Sprintf(`{"modelId":%d,"providerId":%d,"providerKeyId":%d,"suiteId":%s,"runtime":{"trace_id":"trace-123"}}`, model.ID, provider.ID, key.ID, suite.ID)))
	renderReq.Header.Set("Content-Type", "application/json")
	renderResp := httptest.NewRecorder()
	router.ServeHTTP(renderResp, renderReq)
	if renderResp.Code != http.StatusOK {
		t.Fatalf("render status = %d body = %s, want 200", renderResp.Code, renderResp.Body.String())
	}
	var body struct {
		RenderedRequest map[string]any `json:"renderedRequest"`
	}
	if err := json.Unmarshal(renderResp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode render response: %v", err)
	}
	if body.RenderedRequest["model"] != model.ExternalID || body.RenderedRequest["provider"] != provider.Name || body.RenderedRequest["keyOwner"] != key.Owner || body.RenderedRequest["input"] != "fixture body" || body.RenderedRequest["suite"] != "render suite" || body.RenderedRequest["trace"] != "trace-123" {
		t.Fatalf("rendered request = %#v, want resolved model/provider/key/fixture/suite/runtime", body.RenderedRequest)
	}
}

func TestSuiteCRUDListPreviewAndVersionUpdateAPIs(t *testing.T) {
	db := newHTTPTestDB(t)
	provider, key, model := seedHTTPPreviewTarget(t, db)
	inputPrice := 0.001
	outputPrice := 0.004
	if err := db.Create(&domain.ModelPricing{ProviderID: provider.ID, ModelID: model.ID, Currency: "USD", InputTokenUnitPrice: &inputPrice, OutputTokenUnitPrice: &outputPrice}).Error; err != nil {
		t.Fatalf("seed pricing: %v", err)
	}
	router := APIHandlers{DB: db, Adapters: adapters.MustDefaultRegistry()}.Routes()

	createCase := func(name string, costWeight float64) testCaseDTO {
		req := httptest.NewRequest(http.MethodPost, "/test-cases", strings.NewReader(fmt.Sprintf(`{"name":%q,"capability":"chat","requestTemplate":{"message":"ok"},"assertions":[{"kind":"contains","path":"content","expected":"ok"}],"costWeight":%g}`, name, costWeight)))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != http.StatusCreated {
			t.Fatalf("create case %s status = %d body = %s, want 201", name, resp.Code, resp.Body.String())
		}
		var dto testCaseDTO
		if err := json.Unmarshal(resp.Body.Bytes(), &dto); err != nil {
			t.Fatalf("decode case %s: %v", name, err)
		}
		return dto
	}
	first := createCase("first suite case", 2)
	second := createCase("second suite case", 1)

	suiteReq := httptest.NewRequest(http.MethodPost, "/suites", strings.NewReader(fmt.Sprintf(`{
		"name":"smoke suite",
		"description":"initial",
		"cases":[{"testCaseId":%s},{"testCaseId":%s}],
		"targetSelectors":{"provider_ids":[%d]},
		"concurrencyPolicy":{"maxConcurrency":2},
		"budgetPolicy":{"maxCost":10},
		"schedule":{"cron":"0 * * * *","timezone":"UTC"},
		"tags":{"smoke":true}
	}`, first.ID, second.ID, provider.ID)))
	suiteReq.Header.Set("Content-Type", "application/json")
	suiteResp := httptest.NewRecorder()
	router.ServeHTTP(suiteResp, suiteReq)
	if suiteResp.Code != http.StatusCreated {
		t.Fatalf("create suite status = %d body = %s, want 201", suiteResp.Code, suiteResp.Body.String())
	}
	var suite suiteDTO
	if err := json.Unmarshal(suiteResp.Body.Bytes(), &suite); err != nil {
		t.Fatalf("decode suite: %v", err)
	}
	if suite.Version != 1 || len(suite.Cases) != 2 || suite.Concurrency != 2 || suite.BudgetUSD != 10 {
		t.Fatalf("suite = %#v, want version 1 with two cases and policies", suite)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/suites", nil)
	listResp := httptest.NewRecorder()
	router.ServeHTTP(listResp, listReq)
	if listResp.Code != http.StatusOK {
		t.Fatalf("list suites status = %d body = %s, want 200", listResp.Code, listResp.Body.String())
	}
	var suites []suiteDTO
	if err := json.Unmarshal(listResp.Body.Bytes(), &suites); err != nil {
		t.Fatalf("decode suites: %v", err)
	}
	if len(suites) != 1 || suites[0].ID != suite.ID || len(suites[0].Cases) != 2 {
		t.Fatalf("listed suites = %#v, want created suite", suites)
	}

	previewReq := httptest.NewRequest(http.MethodPost, "/suites/"+suite.ID+"/preview", strings.NewReader(fmt.Sprintf(`{"targetSelectors":{"provider_key_ids":[%d]}}`, key.ID)))
	previewReq.Header.Set("Content-Type", "application/json")
	previewResp := httptest.NewRecorder()
	router.ServeHTTP(previewResp, previewReq)
	if previewResp.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s, want 200", previewResp.Code, previewResp.Body.String())
	}
	var preview suitePreviewDTO
	if err := json.Unmarshal(previewResp.Body.Bytes(), &preview); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if preview.Jobs != 2 || preview.TargetProviders != 1 || preview.TargetKeys != 1 || preview.TargetModels != 1 || preview.EstimatedCostUSD != 0.015 {
		t.Fatalf("preview = %#v, want two chat jobs with estimated cost", preview)
	}
	if len(preview.SampleJobs) != 2 || preview.SampleJobs[0]["providerKeyId"] != fmt.Sprint(key.ID) {
		t.Fatalf("sample jobs = %#v, want key-scoped samples", preview.SampleJobs)
	}
	if preview.SampleJobs[0]["modelRecordId"] != fmt.Sprint(model.ID) || preview.SampleJobs[0]["modelId"] != model.ExternalID {
		t.Fatalf("sample job model = %#v, want record id and external model id", preview.SampleJobs[0])
	}

	updateReq := httptest.NewRequest(http.MethodPut, "/suites/"+suite.ID, strings.NewReader(fmt.Sprintf(`{
		"name":"smoke suite v2",
		"cases":[{"testCaseId":%s}],
		"targetSelectors":{"provider_ids":[%d],"capabilities":["chat"]},
		"concurrencyPolicy":{"maxConcurrency":1},
		"budgetPolicy":{"maxCost":5}
	}`, first.ID, provider.ID)))
	updateReq.Header.Set("Content-Type", "application/json")
	updateResp := httptest.NewRecorder()
	router.ServeHTTP(updateResp, updateReq)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update suite status = %d body = %s, want 200", updateResp.Code, updateResp.Body.String())
	}
	var updated suiteDTO
	if err := json.Unmarshal(updateResp.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated suite: %v", err)
	}
	if updated.Version != 2 || updated.Name != "smoke suite v2" || len(updated.Cases) != 1 || updated.Concurrency != 1 || updated.BudgetUSD != 5 {
		t.Fatalf("updated suite = %#v, want version 2 with one case and updated policies", updated)
	}
	var versionCount int64
	if err := db.Model(&domain.SuiteVersion{}).Where("suite_id = ?", suite.ID).Count(&versionCount).Error; err != nil {
		t.Fatalf("count suite versions: %v", err)
	}
	if versionCount != 2 {
		t.Fatalf("suite versions = %d, want 2", versionCount)
	}
}

func TestCreateSuiteRunExpandsPreviewTargetsAndEnqueuesJobs(t *testing.T) {
	db := newHTTPTestDB(t)
	provider, key, _ := seedHTTPPreviewTarget(t, db)
	enqueuer := &fakeHTTPRunJobEnqueuer{}
	router := RequestIDMiddleware(APIHandlers{DB: db, Adapters: adapters.MustDefaultRegistry(), RunJobEnqueuer: enqueuer}.Routes())

	caseReq := httptest.NewRequest(http.MethodPost, "/test-cases", strings.NewReader(`{"name":"run case","capability":"chat","requestTemplate":{"messages":[{"role":"user","content":"ok"}]}}`))
	caseReq.Header.Set("Content-Type", "application/json")
	caseResp := httptest.NewRecorder()
	router.ServeHTTP(caseResp, caseReq)
	if caseResp.Code != http.StatusCreated {
		t.Fatalf("create case status = %d body = %s, want 201", caseResp.Code, caseResp.Body.String())
	}
	var testCase testCaseDTO
	if err := json.Unmarshal(caseResp.Body.Bytes(), &testCase); err != nil {
		t.Fatalf("decode case: %v", err)
	}
	suiteReq := httptest.NewRequest(http.MethodPost, "/suites", strings.NewReader(fmt.Sprintf(`{
		"name":"runnable suite",
		"cases":[{"testCaseId":%s}],
		"targetSelectors":{"provider_ids":[%d]},
		"budgetPolicy":{"maxCost":3}
	}`, testCase.ID, provider.ID)))
	suiteReq.Header.Set("Content-Type", "application/json")
	suiteResp := httptest.NewRecorder()
	router.ServeHTTP(suiteResp, suiteReq)
	if suiteResp.Code != http.StatusCreated {
		t.Fatalf("create suite status = %d body = %s, want 201", suiteResp.Code, suiteResp.Body.String())
	}
	var suite suiteDTO
	if err := json.Unmarshal(suiteResp.Body.Bytes(), &suite); err != nil {
		t.Fatalf("decode suite: %v", err)
	}

	runReq := httptest.NewRequest(http.MethodPost, "/suites/"+suite.ID+"/runs", strings.NewReader(fmt.Sprintf(`{
		"name":"manual smoke run",
		"initiatedBy":"tester",
		"targetSelectors":{"provider_key_ids":[%d]},
		"runtime":{"locale":"zh-CN"}
	}`, key.ID)))
	runReq.Header.Set("Content-Type", "application/json")
	runReq.Header.Set(RequestIDHeader, "req-run")
	runResp := httptest.NewRecorder()
	router.ServeHTTP(runResp, runReq)
	if runResp.Code != http.StatusCreated {
		t.Fatalf("create run status = %d body = %s, want 201", runResp.Code, runResp.Body.String())
	}
	var run runDTO
	if err := json.Unmarshal(runResp.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if run.ID == "" || run.TotalJobs != 1 || run.Queued != 1 || run.InitiatedBy != "tester" || len(run.Jobs) != 1 {
		t.Fatalf("run = %#v, want queued one-job run", run)
	}
	if len(enqueuer.calls) != 1 {
		t.Fatalf("enqueued jobs = %#v, want one job", enqueuer.calls)
	}
	var persisted domain.Run
	if err := db.First(&persisted, run.ID).Error; err != nil {
		t.Fatalf("load run: %v", err)
	}
	if persisted.RequestID != "req-run" || fmt.Sprint(persisted.BudgetPolicy["maxCost"]) != "3" {
		t.Fatalf("persisted run = %#v, want request id and suite budget", persisted)
	}
	var job domain.Job
	if err := db.Where("run_id = ?", persisted.ID).First(&job).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if job.ProviderKeyID != key.ID || job.Queue != "default" || job.ExecutionHints["locale"] != "zh-CN" {
		t.Fatalf("job = %#v, want key scoped default queue with runtime hint", job)
	}
}

func TestCreateSuiteRunUsesLatestFollowedCaseVersion(t *testing.T) {
	db := newHTTPTestDB(t)
	provider, key, _ := seedHTTPPreviewTarget(t, db)
	enqueuer := &fakeHTTPRunJobEnqueuer{}
	router := RequestIDMiddleware(APIHandlers{DB: db, Adapters: adapters.MustDefaultRegistry(), RunJobEnqueuer: enqueuer}.Routes())

	caseReq := httptest.NewRequest(http.MethodPost, "/test-cases", strings.NewReader(`{"name":"mutable case","capability":"chat","requestTemplate":{"messages":[{"role":"user","content":"old"}]}}`))
	caseReq.Header.Set("Content-Type", "application/json")
	caseResp := httptest.NewRecorder()
	router.ServeHTTP(caseResp, caseReq)
	if caseResp.Code != http.StatusCreated {
		t.Fatalf("create case status = %d body = %s, want 201", caseResp.Code, caseResp.Body.String())
	}
	var testCase testCaseDTO
	if err := json.Unmarshal(caseResp.Body.Bytes(), &testCase); err != nil {
		t.Fatalf("decode case: %v", err)
	}

	suiteReq := httptest.NewRequest(http.MethodPost, "/suites", strings.NewReader(fmt.Sprintf(`{
		"name":"follow latest suite",
		"cases":[{"testCaseId":%s}],
		"targetSelectors":{"provider_key_ids":[%d]}
	}`, testCase.ID, key.ID)))
	suiteReq.Header.Set("Content-Type", "application/json")
	suiteResp := httptest.NewRecorder()
	router.ServeHTTP(suiteResp, suiteReq)
	if suiteResp.Code != http.StatusCreated {
		t.Fatalf("create suite status = %d body = %s, want 201", suiteResp.Code, suiteResp.Body.String())
	}
	var suite suiteDTO
	if err := json.Unmarshal(suiteResp.Body.Bytes(), &suite); err != nil {
		t.Fatalf("decode suite: %v", err)
	}

	updateReq := httptest.NewRequest(http.MethodPut, "/test-cases/"+testCase.ID, strings.NewReader(`{"name":"mutable case","capability":"chat","requestTemplate":{"messages":[{"role":"user","content":"new"}]}}`))
	updateReq.Header.Set("Content-Type", "application/json")
	updateResp := httptest.NewRecorder()
	router.ServeHTTP(updateResp, updateReq)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update case status = %d body = %s, want 200", updateResp.Code, updateResp.Body.String())
	}
	var updatedCase testCaseDTO
	if err := json.Unmarshal(updateResp.Body.Bytes(), &updatedCase); err != nil {
		t.Fatalf("decode updated case: %v", err)
	}
	if updatedCase.CurrentVersionID == "" || updatedCase.CurrentVersionID == testCase.CurrentVersionID {
		t.Fatalf("updated case version id = %q, original = %q, want new version", updatedCase.CurrentVersionID, testCase.CurrentVersionID)
	}

	runReq := httptest.NewRequest(http.MethodPost, "/suites/"+suite.ID+"/runs", strings.NewReader(`{"name":"manual follow latest run","initiatedBy":"tester"}`))
	runReq.Header.Set("Content-Type", "application/json")
	runResp := httptest.NewRecorder()
	router.ServeHTTP(runResp, runReq)
	if runResp.Code != http.StatusCreated {
		t.Fatalf("create run status = %d body = %s, want 201", runResp.Code, runResp.Body.String())
	}
	var job domain.Job
	if err := db.Order("id desc").First(&job).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if fmt.Sprint(job.TestCaseVersionID) != updatedCase.CurrentVersionID {
		t.Fatalf("job case version = %d, want latest %s", job.TestCaseVersionID, updatedCase.CurrentVersionID)
	}
	if job.ProviderKeyID != key.ID || job.ProviderID != provider.ID {
		t.Fatalf("job target = %#v, want selected provider/key", job)
	}
}

func TestCreateSuiteRunRefreshesStalePreviewCaseVersion(t *testing.T) {
	db := newHTTPTestDB(t)
	_, key, _ := seedHTTPPreviewTarget(t, db)
	enqueuer := &fakeHTTPRunJobEnqueuer{}
	router := RequestIDMiddleware(APIHandlers{DB: db, Adapters: adapters.MustDefaultRegistry(), RunJobEnqueuer: enqueuer}.Routes())

	caseReq := httptest.NewRequest(http.MethodPost, "/test-cases", strings.NewReader(`{"name":"preview case","capability":"chat","requestTemplate":{"messages":[{"role":"user","content":"old"}]}}`))
	caseReq.Header.Set("Content-Type", "application/json")
	caseResp := httptest.NewRecorder()
	router.ServeHTTP(caseResp, caseReq)
	if caseResp.Code != http.StatusCreated {
		t.Fatalf("create case status = %d body = %s, want 201", caseResp.Code, caseResp.Body.String())
	}
	var testCase testCaseDTO
	if err := json.Unmarshal(caseResp.Body.Bytes(), &testCase); err != nil {
		t.Fatalf("decode case: %v", err)
	}

	suiteReq := httptest.NewRequest(http.MethodPost, "/suites", strings.NewReader(fmt.Sprintf(`{
		"name":"stale preview suite",
		"cases":[{"testCaseId":%s}],
		"targetSelectors":{"provider_key_ids":[%d]}
	}`, testCase.ID, key.ID)))
	suiteReq.Header.Set("Content-Type", "application/json")
	suiteResp := httptest.NewRecorder()
	router.ServeHTTP(suiteResp, suiteReq)
	if suiteResp.Code != http.StatusCreated {
		t.Fatalf("create suite status = %d body = %s, want 201", suiteResp.Code, suiteResp.Body.String())
	}
	var suite suiteDTO
	if err := json.Unmarshal(suiteResp.Body.Bytes(), &suite); err != nil {
		t.Fatalf("decode suite: %v", err)
	}

	previewReq := httptest.NewRequest(http.MethodPost, "/suites/"+suite.ID+"/preview", strings.NewReader(`{"previewId":"stale-preview"}`))
	previewReq.Header.Set("Content-Type", "application/json")
	previewResp := httptest.NewRecorder()
	router.ServeHTTP(previewResp, previewReq)
	if previewResp.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s, want 200", previewResp.Code, previewResp.Body.String())
	}

	updateReq := httptest.NewRequest(http.MethodPut, "/test-cases/"+testCase.ID, strings.NewReader(`{"name":"preview case","capability":"chat","requestTemplate":{"messages":[{"role":"user","content":"new"}]}}`))
	updateReq.Header.Set("Content-Type", "application/json")
	updateResp := httptest.NewRecorder()
	router.ServeHTTP(updateResp, updateReq)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update case status = %d body = %s, want 200", updateResp.Code, updateResp.Body.String())
	}
	var updatedCase testCaseDTO
	if err := json.Unmarshal(updateResp.Body.Bytes(), &updatedCase); err != nil {
		t.Fatalf("decode updated case: %v", err)
	}

	runReq := httptest.NewRequest(http.MethodPost, "/suites/"+suite.ID+"/runs", strings.NewReader(`{"name":"manual stale preview run","previewId":"stale-preview"}`))
	runReq.Header.Set("Content-Type", "application/json")
	runResp := httptest.NewRecorder()
	router.ServeHTTP(runResp, runReq)
	if runResp.Code != http.StatusCreated {
		t.Fatalf("create run status = %d body = %s, want 201", runResp.Code, runResp.Body.String())
	}
	var job domain.Job
	if err := db.Order("id desc").First(&job).Error; err != nil {
		t.Fatalf("load job: %v", err)
	}
	if fmt.Sprint(job.TestCaseVersionID) != updatedCase.CurrentVersionID {
		t.Fatalf("job case version = %d, want refreshed latest %s", job.TestCaseVersionID, updatedCase.CurrentVersionID)
	}
}

func TestSuitePreviewAndRunCreationExcludeRuntimeUnsupportedTargets(t *testing.T) {
	db := newHTTPTestDB(t)
	provider, key, _ := seedHTTPPreviewTarget(t, db)
	audioModel := domain.Model{
		ProviderID:      provider.ID,
		ExternalID:      "audio-http-test",
		DisplayName:     "Audio HTTP Test",
		DiscoverySource: "manual",
		Status:          domain.StatusActive,
	}
	if err := db.Create(&audioModel).Error; err != nil {
		t.Fatalf("seed audio model: %v", err)
	}
	if err := db.Create(&domain.ModelCapability{
		ProviderID:  provider.ID,
		ModelID:     audioModel.ID,
		Capability:  domain.CapabilityAudio,
		Source:      domain.CapabilitySourceManual,
		Confidence:  string(domain.CapabilitySourceManual),
		ProbeStatus: domain.ProbePassed,
	}).Error; err != nil {
		t.Fatalf("seed audio capability: %v", err)
	}
	if err := db.Create(&domain.KeyModelAvailability{
		ProviderID:      provider.ID,
		ProviderKeyID:   key.ID,
		ModelID:         audioModel.ID,
		ExternalModelID: audioModel.ExternalID,
		Available:       true,
		Status:          domain.ProbePassed,
	}).Error; err != nil {
		t.Fatalf("seed audio availability: %v", err)
	}
	router := RequestIDMiddleware(APIHandlers{DB: db, Adapters: adapters.MustDefaultRegistry(), RunJobEnqueuer: &fakeHTTPRunJobEnqueuer{}}.Routes())

	createCase := func(name string, capability domain.Capability) testCaseDTO {
		req := httptest.NewRequest(http.MethodPost, "/test-cases", strings.NewReader(fmt.Sprintf(`{"name":%q,"capability":%q}`, name, capability)))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != http.StatusCreated {
			t.Fatalf("create case %s status = %d body = %s, want 201", name, resp.Code, resp.Body.String())
		}
		var out testCaseDTO
		if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode case: %v", err)
		}
		return out
	}
	chatCase := createCase("runtime chat", domain.CapabilityChat)
	audioCase := createCase("runtime audio", domain.CapabilityAudio)
	suiteReq := httptest.NewRequest(http.MethodPost, "/suites", strings.NewReader(fmt.Sprintf(`{
		"name":"runtime filtered suite",
		"cases":[{"testCaseId":%s},{"testCaseId":%s}],
		"targetSelectors":{"provider_ids":[%d]}
	}`, chatCase.ID, audioCase.ID, provider.ID)))
	suiteReq.Header.Set("Content-Type", "application/json")
	suiteResp := httptest.NewRecorder()
	router.ServeHTTP(suiteResp, suiteReq)
	if suiteResp.Code != http.StatusCreated {
		t.Fatalf("create suite status = %d body = %s, want 201", suiteResp.Code, suiteResp.Body.String())
	}
	var suite suiteDTO
	if err := json.Unmarshal(suiteResp.Body.Bytes(), &suite); err != nil {
		t.Fatalf("decode suite: %v", err)
	}

	previewReq := httptest.NewRequest(http.MethodGet, "/suites/"+suite.ID+"/preview", nil)
	previewResp := httptest.NewRecorder()
	router.ServeHTTP(previewResp, previewReq)
	if previewResp.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s, want 200", previewResp.Code, previewResp.Body.String())
	}
	var preview suitePreviewDTO
	if err := json.Unmarshal(previewResp.Body.Bytes(), &preview); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if preview.RawJobs != 2 || preview.Jobs != 1 || preview.BlockedJobs != 1 || len(preview.BlockedTargets) != 1 {
		t.Fatalf("preview = %#v, want one runnable and one blocked runtime target", preview)
	}
	if preview.PreviewID == "" || len(preview.SampleJobs) != 1 || preview.SampleJobs[0]["targetCandidateId"] == "" {
		t.Fatalf("preview = %#v, want preview id and included target candidate id", preview)
	}
	blocked := preview.BlockedTargets[0]
	if blocked["caseName"] != audioCase.Name || blocked["modelId"] != audioModel.ExternalID || blocked["providerBaseUrl"] != provider.BaseURL {
		t.Fatalf("blocked target = %#v, want enriched case/model/provider details", blocked)
	}
	var previewCandidates []domain.SuiteTargetCandidate
	if err := db.Where("preview_id = ?", preview.PreviewID).Order("id asc").Find(&previewCandidates).Error; err != nil {
		t.Fatalf("load preview candidates: %v", err)
	}
	if len(previewCandidates) != 2 || previewCandidates[0].Status != domain.TargetCandidateIncluded || previewCandidates[1].Status != domain.TargetCandidateExcluded {
		t.Fatalf("preview candidates = %#v, want included and excluded rows", previewCandidates)
	}
	if previewCandidates[0].AdapterID == "" || previewCandidates[0].EndpointFamily == "" || previewCandidates[0].ProfileSource == "" {
		t.Fatalf("included candidate = %#v, want route metadata", previewCandidates[0])
	}
	if previewCandidates[1].ExclusionReason == "" || previewCandidates[1].ModelID != audioModel.ID {
		t.Fatalf("excluded candidate = %#v, want exclusion reason and model linkage", previewCandidates[1])
	}

	runReq := httptest.NewRequest(http.MethodPost, "/suites/"+suite.ID+"/runs", strings.NewReader(fmt.Sprintf(`{"initiatedBy":"tester","previewId":%q}`, preview.PreviewID)))
	runReq.Header.Set("Content-Type", "application/json")
	runResp := httptest.NewRecorder()
	router.ServeHTTP(runResp, runReq)
	if runResp.Code != http.StatusCreated {
		t.Fatalf("create run status = %d body = %s, want 201", runResp.Code, runResp.Body.String())
	}
	var run runDTO
	if err := json.Unmarshal(runResp.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if run.TotalJobs != 1 || len(run.Jobs) != 1 || run.Jobs[0].Capability != domain.CapabilityChat {
		t.Fatalf("run = %#v, want only chat job", run)
	}
	if run.Jobs[0].TargetCandidateID == "" {
		t.Fatalf("run job = %#v, want target candidate id", run.Jobs[0])
	}
	if run.Jobs[0].TargetCandidateID != fmt.Sprint(previewCandidates[0].ID) {
		t.Fatalf("run job candidate = %s, want preview candidate %d", run.Jobs[0].TargetCandidateID, previewCandidates[0].ID)
	}
	var job domain.Job
	if err := db.Where("run_id = ?", run.ID).First(&job).Error; err != nil {
		t.Fatalf("load run job: %v", err)
	}
	if job.TargetCandidateID == nil || *job.TargetCandidateID != previewCandidates[0].ID {
		t.Fatalf("persisted job = %#v, want candidate linkage", job)
	}
}

func TestSuitePreviewAndRunCreationBlockUnsupportedInvocationProfile(t *testing.T) {
	db := newHTTPTestDB(t)
	provider, _, model := seedHTTPPreviewTarget(t, db)
	if err := db.Model(&domain.Model{}).Where("id = ?", model.ID).Update("metadata", datatypes.JSONMap{"invocation_profile": "gemini.generate_content"}).Error; err != nil {
		t.Fatalf("set invocation profile: %v", err)
	}
	router := RequestIDMiddleware(APIHandlers{DB: db, Adapters: adapters.MustDefaultRegistry(), RunJobEnqueuer: &fakeHTTPRunJobEnqueuer{}}.Routes())

	testCase := createHTTPTestCase(t, router, "profile blocked chat", domain.CapabilityChat)
	suite := createHTTPSuite(t, router, "profile blocked suite", testCase.ID, provider.ID)

	preview := previewHTTPSuite(t, router, suite.ID)
	if preview.RawJobs != 1 || preview.Jobs != 0 || preview.BlockedJobs != 1 || len(preview.BlockedTargets) != 1 {
		t.Fatalf("preview = %#v, want one blocked job due to unsupported profile", preview)
	}
	if !strings.Contains(fmt.Sprint(preview.BlockedTargets[0]["reason"]), "invocation profile ") {
		t.Fatalf("blocked target = %#v, want invocation profile reason", preview.BlockedTargets[0])
	}

	runReq := httptest.NewRequest(http.MethodPost, "/suites/"+suite.ID+"/runs", strings.NewReader(`{"initiatedBy":"tester"}`))
	runReq.Header.Set("Content-Type", "application/json")
	runResp := httptest.NewRecorder()
	router.ServeHTTP(runResp, runReq)
	if runResp.Code != http.StatusBadRequest {
		t.Fatalf("create run status = %d body = %s, want 400", runResp.Code, runResp.Body.String())
	}
	var errorBody ErrorResponse
	if err := json.Unmarshal(runResp.Body.Bytes(), &errorBody); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if errorBody.Error.Code != "EMPTY_RUN_TARGETS" {
		t.Fatalf("error = %#v, want EMPTY_RUN_TARGETS", errorBody)
	}
	var runCount int64
	if err := db.Model(&domain.Run{}).Count(&runCount).Error; err != nil {
		t.Fatalf("count runs: %v", err)
	}
	if runCount != 0 {
		t.Fatalf("run count = %d, want 0", runCount)
	}
}

func TestSuitePreviewAndRunCreationFailClosedWithoutAdapterRegistry(t *testing.T) {
	db := newHTTPTestDB(t)
	provider, _, _ := seedHTTPPreviewTarget(t, db)
	enqueuer := &fakeHTTPRunJobEnqueuer{}
	router := RequestIDMiddleware(APIHandlers{DB: db, RunJobEnqueuer: enqueuer}.Routes())

	testCase := createHTTPTestCase(t, router, "registry missing chat", domain.CapabilityChat)
	suite := createHTTPSuite(t, router, "registry missing suite", testCase.ID, provider.ID)

	preview := previewHTTPSuite(t, router, suite.ID)
	if preview.RawJobs != 1 || preview.Jobs != 0 || preview.BlockedJobs != 1 || len(preview.BlockedTargets) != 1 {
		t.Fatalf("preview = %#v, want fail-closed blocked job", preview)
	}
	if !strings.Contains(fmt.Sprint(preview.BlockedTargets[0]["reason"]), "adapter registry is not configured") {
		t.Fatalf("blocked target = %#v, want registry reason", preview.BlockedTargets[0])
	}
	if preview.BlockedTargets[0]["caseName"] != testCase.Name {
		t.Fatalf("blocked target = %#v, want case name", preview.BlockedTargets[0])
	}

	runReq := httptest.NewRequest(http.MethodPost, "/suites/"+suite.ID+"/runs", strings.NewReader(`{"initiatedBy":"tester"}`))
	runReq.Header.Set("Content-Type", "application/json")
	runResp := httptest.NewRecorder()
	router.ServeHTTP(runResp, runReq)
	if runResp.Code != http.StatusBadRequest {
		t.Fatalf("create run status = %d body = %s, want 400", runResp.Code, runResp.Body.String())
	}
	if len(enqueuer.calls) != 0 {
		t.Fatalf("enqueued jobs = %#v, want none", enqueuer.calls)
	}
	var jobCount int64
	if err := db.Model(&domain.Job{}).Count(&jobCount).Error; err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if jobCount != 0 {
		t.Fatalf("job count = %d, want 0", jobCount)
	}
}

func TestCreateExportPersistsFiltersAndEnqueuesTask(t *testing.T) {
	db := newHTTPTestDB(t)
	enqueuer := &fakeExportEnqueuer{}
	router := RequestIDMiddleware(APIHandlers{DB: db, ExportEnqueuer: enqueuer}.Routes())
	request := httptest.NewRequest(http.MethodPost, "/exports", strings.NewReader(`{"name":"Run 7 XLSX","format":"xlsx","scope":"run:7"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(RequestIDHeader, "req-export")
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d body = %s, want 201", response.Code, response.Body.String())
	}
	if !enqueuer.called || enqueuer.exportID == 0 || enqueuer.requestID != "req-export" {
		t.Fatalf("enqueuer = called %v export %d request %q, want called export id req-export", enqueuer.called, enqueuer.exportID, enqueuer.requestID)
	}
	var export domain.Export
	if err := db.First(&export, enqueuer.exportID).Error; err != nil {
		t.Fatalf("load export: %v", err)
	}
	if export.Type != domain.ExportXLSX || export.Status != domain.ExportPending || fmt.Sprint(export.Filters["run_id"]) != "7" {
		t.Fatalf("export = %#v, want pending xlsx with run_id 7", export)
	}
	var body exportDTO
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode export response: %v", err)
	}
	if body.ID == "" || body.Format != domain.ExportXLSX || body.Status != domain.ExportPending || body.Scope != "run:7" {
		t.Fatalf("body = %#v, want queued xlsx export DTO", body)
	}
}

func TestListReportsComparesRunsAndIncludesExportArtifact(t *testing.T) {
	db := newHTTPTestDB(t)
	latencyBase := int64(100)
	latencyCandidate := int64(150)
	errorClass := domain.ErrorRateLimit
	artifact := domain.Artifact{
		Kind:           domain.ArtifactExport,
		ObjectURI:      "file:///tmp/export.json",
		MimeType:       "application/json",
		SizeBytes:      123,
		RedactionState: "redacted",
	}
	if err := db.Create(&artifact).Error; err != nil {
		t.Fatalf("seed artifact: %v", err)
	}
	export := domain.Export{
		Type:        domain.ExportJSON,
		Status:      domain.ExportReady,
		RequestedBy: "console",
		Filters:     datatypes.JSONMap{"name": "json run", "scope": "run:2"},
		ArtifactID:  &artifact.ID,
	}
	if err := db.Create(&export).Error; err != nil {
		t.Fatalf("seed export: %v", err)
	}
	results := []domain.Result{
		{RunID: 1, JobID: 1, AttemptID: 1, ProviderID: 10, ProviderKeyID: 20, ModelID: 30, TestCaseID: 40, Capability: domain.CapabilityChat, Status: domain.ResultPassed, LatencyMillis: &latencyBase},
		{RunID: 2, JobID: 2, AttemptID: 2, ProviderID: 10, ProviderKeyID: 20, ModelID: 30, TestCaseID: 40, Capability: domain.CapabilityChat, Status: domain.ResultError, ErrorClass: &errorClass, LatencyMillis: &latencyCandidate},
	}
	if err := db.Create(&results).Error; err != nil {
		t.Fatalf("seed results: %v", err)
	}
	router := APIHandlers{DB: db}.Routes()
	request := httptest.NewRequest(http.MethodGet, "/reports?base_run_id=1&compare_run_id=2", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s, want 200", response.Code, response.Body.String())
	}
	var body struct {
		Exports    []exportDTO    `json:"exports"`
		Comparison map[string]any `json:"comparison"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode reports response: %v", err)
	}
	if len(body.Exports) != 1 || body.Exports[0].Artifact == nil {
		t.Fatalf("exports = %#v, want export with artifact", body.Exports)
	}
	artifactMap := body.Exports[0].Artifact.(map[string]any)
	if artifactMap["uri"] != nil {
		t.Fatalf("export artifact leaked uri: %#v", artifactMap)
	}
	if artifactMap["downloadUrl"] != "/api/v1/artifacts/1" {
		t.Fatalf("export artifact downloadUrl = %#v", artifactMap["downloadUrl"])
	}
	if body.Comparison["baseRunId"] != "1" || body.Comparison["compareRunId"] != "2" || body.Comparison["newlyFailing"] != float64(1) {
		t.Fatalf("comparison = %#v, want run ids and one newly failing", body.Comparison)
	}
}

func TestRunProgressReturnsAggregatedCounts(t *testing.T) {
	db := newHTTPTestDB(t)
	startedAt := time.Date(2026, 5, 9, 9, 0, 0, 0, time.UTC)
	run := domain.Run{
		SuiteID:        1,
		SuiteVersionID: 1,
		Name:           "progress",
		Status:         domain.RunRunning,
		TotalJobs:      4,
		QueuedJobs:     1,
		RunningJobs:    1,
		PassedJobs:     1,
		FailedJobs:     1,
		StartedAt:      &startedAt,
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatalf("seed run: %v", err)
	}
	router := APIHandlers{DB: db}.Routes()
	request := httptest.NewRequest(http.MethodGet, "/runs/1/progress", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s, want 200", response.Code, response.Body.String())
	}
	var body runProgressDTO
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode progress response: %v", err)
	}
	if body.RunID != "1" || body.TotalJobs != 4 || body.QueuedJobs != 1 || body.RunningJobs != 1 || body.PassedJobs != 1 || body.FailedJobs != 1 {
		t.Fatalf("progress body = %#v, want run 1 counts 4/1/1/1/1", body)
	}
	if body.CompletedJobs != 2 || body.ProgressPct != 50 {
		t.Fatalf("completed/pct = %d/%d, want 2/50", body.CompletedJobs, body.ProgressPct)
	}
}

func newHTTPTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(domain.AllModels()...); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	// Match the hand-written migration semantics for version uniqueness.
	_ = db.Migrator().DropIndex(&domain.TestCaseVersion{}, "idx_case_version")
	if err := db.Exec("CREATE UNIQUE INDEX idx_case_version ON test_case_versions(test_case_id, version)").Error; err != nil {
		t.Fatalf("create test case version index: %v", err)
	}
	return db
}

func seedHTTPPreviewTarget(t *testing.T, db *gorm.DB) (domain.Provider, domain.ProviderKey, domain.Model) {
	t.Helper()
	suffix := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
	provider := domain.Provider{
		Name:          "provider-" + suffix,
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
		KeyFingerprint:  "fp-" + suffix,
		Owner:           "ops",
		Status:          domain.StatusActive,
		HealthStatus:    domain.HealthHealthy,
		LastCheckStatus: "passed",
	}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	model := domain.Model{
		ProviderID:      provider.ID,
		ExternalID:      "gpt-http-test",
		DisplayName:     "GPT HTTP Test",
		DiscoverySource: "manual",
		Status:          domain.StatusActive,
	}
	if err := db.Create(&model).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	capability := domain.ModelCapability{
		ProviderID:  provider.ID,
		ModelID:     model.ID,
		Capability:  domain.CapabilityChat,
		Source:      domain.CapabilitySourceManual,
		Confidence:  string(domain.CapabilitySourceManual),
		ProbeStatus: domain.ProbePassed,
	}
	if err := db.Create(&capability).Error; err != nil {
		t.Fatalf("seed capability: %v", err)
	}
	availability := domain.KeyModelAvailability{
		ProviderID:         provider.ID,
		ProviderKeyID:      key.ID,
		ModelID:            model.ID,
		ExternalModelID:    model.ExternalID,
		Available:          true,
		Status:             domain.ProbePassed,
		EvidenceArtifactID: nil,
	}
	if err := db.Create(&availability).Error; err != nil {
		t.Fatalf("seed availability: %v", err)
	}
	return provider, key, model
}

func createHTTPTestCase(t *testing.T, router http.Handler, name string, capability domain.Capability) testCaseDTO {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/test-cases", strings.NewReader(fmt.Sprintf(`{"name":%q,"capability":%q}`, name, capability)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("create case %s status = %d body = %s, want 201", name, resp.Code, resp.Body.String())
	}
	var out testCaseDTO
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode case: %v", err)
	}
	return out
}

func createHTTPSuite(t *testing.T, router http.Handler, name string, testCaseID string, providerID uint64) suiteDTO {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/suites", strings.NewReader(fmt.Sprintf(`{
		"name":%q,
		"cases":[{"testCaseId":%s}],
		"targetSelectors":{"provider_ids":[%d]}
	}`, name, testCaseID, providerID)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("create suite status = %d body = %s, want 201", resp.Code, resp.Body.String())
	}
	var out suiteDTO
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode suite: %v", err)
	}
	return out
}

func previewHTTPSuite(t *testing.T, router http.Handler, suiteID string) suitePreviewDTO {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/suites/"+suiteID+"/preview", nil)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s, want 200", resp.Code, resp.Body.String())
	}
	var out suitePreviewDTO
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	return out
}

type httpFakeCatalogAdapter struct{}

func (httpFakeCatalogAdapter) ID() string { return "http-fake-catalog" }
func (httpFakeCatalogAdapter) Protocols() []domain.ProtocolType {
	return []domain.ProtocolType{domain.ProtocolOpenAICompatible}
}
func (httpFakeCatalogAdapter) Capabilities() []domain.Capability {
	return []domain.Capability{domain.CapabilityChat, domain.CapabilityChatStream}
}
func (httpFakeCatalogAdapter) CheckKey(context.Context, adapters.KeyCheckRequest) (adapters.KeyCheckResult, error) {
	return adapters.KeyCheckResult{}, nil
}
func (httpFakeCatalogAdapter) ListModels(context.Context, adapters.ListModelsRequest) (adapters.ListModelsResult, error) {
	return adapters.ListModelsResult{Models: []adapters.ListedModel{{ExternalID: "gpt-4o-mini", DisplayName: "GPT 4o mini", Owner: "openai"}}}, nil
}
func (httpFakeCatalogAdapter) Probe(context.Context, adapters.ProbeRequest) (adapters.ProbeResult, error) {
	return adapters.ProbeResult{Supported: true, Status: domain.ProbePassed, RawEvidence: map[string]any{"source": "http-test"}}, nil
}

func newHTTPTestCipher(t *testing.T) *security.SecretCipher {
	t.Helper()
	cipher, err := security.NewSecretCipherFromString("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	return cipher
}

func httpTestJob(runID uint64, id uint64, status domain.JobStatus) domain.Job {
	return domain.Job{
		RunID:             runID,
		SuiteID:           1,
		SuiteVersionID:    1,
		TestCaseID:        id,
		TestCaseVersionID: id,
		ProviderID:        1,
		ProviderKeyID:     1,
		ModelID:           1,
		Capability:        domain.CapabilityChat,
		Status:            status,
		Queue:             "default",
		IdempotencyKey:    "http-test-job-" + strconvFormatUint(id),
	}
}

func strconvFormatUint(value uint64) string {
	return fmt.Sprintf("%d", value)
}
