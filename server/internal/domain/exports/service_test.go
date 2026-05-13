package exports

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"gorm.io/datatypes"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	artifactstore "model-test-platform/server/internal/artifacts"
	"model-test-platform/server/internal/domain"
)

func TestGenerateExportJSONFiltersResultsAndRedactsEvidence(t *testing.T) {
	db := newExportsTestDB(t)
	store := &fakeArtifactStore{}
	service := NewService(db, store)
	now := time.Date(2026, 5, 9, 12, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }

	errorClass := domain.ErrorRateLimit
	match := seedExportResult(t, db, exportResultSeed{
		RunID:        7,
		JobID:        1,
		ProviderID:   8,
		ModelID:      9,
		Capability:   domain.CapabilityVision,
		Status:       domain.ResultError,
		ErrorClass:   &errorClass,
		ErrorMessage: "provider echoed Bearer sk-test-secret123456",
		Output:       datatypes.JSONMap{"text": "safe sk-test-secret123456", "object_uri": "s3://secret", "raw_request_key": "sk-secret"},
		Assertions:   datatypes.JSONMap{"passed": 0, "total": 1},
		ArtifactRef:  true,
	})
	seedExportResult(t, db, exportResultSeed{RunID: 7, JobID: 2, ProviderID: 8, ModelID: 9, Capability: domain.CapabilityVision, Status: domain.ResultPassed})
	seedExportResult(t, db, exportResultSeed{RunID: 42, JobID: 3, ProviderID: 8, ModelID: 9, Capability: domain.CapabilityVision, Status: domain.ResultError, ErrorClass: &errorClass})

	export, err := service.CreateExport(context.Background(), CreateExportInput{
		Type:        domain.ExportJSON,
		RequestedBy: "tester",
		RequestID:   "req-json",
		Filters: datatypes.JSONMap{
			"run_id":      float64(7),
			"status":      string(domain.ResultError),
			"capability":  string(domain.CapabilityVision),
			"provider_id": float64(8),
			"model_id":    float64(9),
			"error_class": string(errorClass),
		},
	})
	if err != nil {
		t.Fatalf("CreateExport returned error: %v", err)
	}

	export, err = service.GenerateExport(context.Background(), export.ID)
	if err != nil {
		t.Fatalf("GenerateExport returned error: %v", err)
	}
	if export.Status != domain.ExportReady {
		t.Fatalf("export status = %s, want ready", export.Status)
	}
	if export.ArtifactID == nil {
		t.Fatal("export artifact id is nil")
	}
	if export.StartedAt == nil || export.FinishedAt == nil {
		t.Fatalf("export times = started %v finished %v, want both set", export.StartedAt, export.FinishedAt)
	}

	var artifact domain.Artifact
	if err := db.First(&artifact, *export.ArtifactID).Error; err != nil {
		t.Fatalf("load artifact: %v", err)
	}
	if artifact.Kind != domain.ArtifactExport || artifact.RunID == nil || *artifact.RunID != 7 {
		t.Fatalf("artifact = %#v, want export artifact for run 7", artifact)
	}
	if artifact.MimeType != "application/json" || artifact.RedactionState != "redacted" {
		t.Fatalf("artifact mime/redaction = %q/%q, want application/json/redacted", artifact.MimeType, artifact.RedactionState)
	}

	body := store.bodyForKey(t, "exports/1/results.json")
	assertDoesNotContain(t, body, "object_uri")
	assertDoesNotContain(t, body, "raw_request_key")
	assertDoesNotContain(t, body, "s3://secret")
	assertDoesNotContain(t, body, "sk-secret")
	assertDoesNotContain(t, body, "sk-test-secret123456")

	var document struct {
		ResultCount int `json:"result_count"`
		Results     []struct {
			ID            uint64           `json:"id"`
			OutputSummary map[string]any   `json:"output_summary"`
			ArtifactRefs  []map[string]any `json:"artifact_refs"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(body), &document); err != nil {
		t.Fatalf("unmarshal json export: %v\n%s", err, body)
	}
	if document.ResultCount != 1 || len(document.Results) != 1 || document.Results[0].ID != match.ID {
		t.Fatalf("json results = %#v, want only result %d", document, match.ID)
	}
	if document.Results[0].OutputSummary["text"] != "safe [REDACTED]" {
		t.Fatalf("output summary = %#v, want redacted safe text", document.Results[0].OutputSummary)
	}
	if len(document.Results[0].ArtifactRefs) != 1 {
		t.Fatalf("artifact refs = %#v, want one safe ref", document.Results[0].ArtifactRefs)
	}
	if _, ok := document.Results[0].ArtifactRefs[0]["checksum"]; !ok {
		t.Fatalf("artifact ref = %#v, want checksum retained", document.Results[0].ArtifactRefs[0])
	}
	if document.Results[0].ArtifactRefs[0]["object_uri"] != nil {
		t.Fatalf("artifact ref = %#v, object_uri should be redacted", document.Results[0].ArtifactRefs[0])
	}
	if document.Results[0].ArtifactRefs[0]["download_url"] != "/api/v1/artifacts/1" {
		t.Fatalf("artifact ref = %#v, want safe download url", document.Results[0].ArtifactRefs[0])
	}
}

func TestGenerateExportCSV(t *testing.T) {
	db := newExportsTestDB(t)
	store := &fakeArtifactStore{}
	service := NewService(db, store)

	kept := seedExportResult(t, db, exportResultSeed{
		RunID:       11,
		JobID:       10,
		ProviderID:  2,
		ModelID:     3,
		Capability:  domain.CapabilityChat,
		Status:      domain.ResultPassed,
		Output:      datatypes.JSONMap{"content": "hello"},
		Assertions:  datatypes.JSONMap{"passed": 1, "total": 1},
		ArtifactRef: true,
	})
	seedExportResult(t, db, exportResultSeed{RunID: 12, JobID: 11, ProviderID: 2, ModelID: 3, Status: domain.ResultPassed})

	export, err := service.CreateExport(context.Background(), CreateExportInput{
		Type:    domain.ExportCSV,
		Filters: datatypes.JSONMap{"run_id": "11"},
	})
	if err != nil {
		t.Fatalf("CreateExport returned error: %v", err)
	}
	export, err = service.GenerateExport(context.Background(), export.ID)
	if err != nil {
		t.Fatalf("GenerateExport returned error: %v", err)
	}
	if export.Status != domain.ExportReady || export.ArtifactID == nil {
		t.Fatalf("export = %#v, want ready with artifact", export)
	}

	body := store.bodyForKey(t, "exports/1/results.csv")
	assertDoesNotContain(t, body, "object_uri")
	reader := csv.NewReader(strings.NewReader(body))
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("read csv: %v\n%s", err, body)
	}
	if len(records) != 2 {
		t.Fatalf("csv rows = %d, want header + 1\n%s", len(records), body)
	}
	if records[0][0] != "id" || records[0][20] != "output_summary" {
		t.Fatalf("csv header = %#v", records[0])
	}
	if records[1][0] != fmt.Sprint(kept.ID) || records[1][1] != "11" || records[1][14] != string(domain.ResultPassed) {
		t.Fatalf("csv data row = %#v, want kept result", records[1])
	}
}

func TestGenerateExportHTML(t *testing.T) {
	db := newExportsTestDB(t)
	store := &fakeArtifactStore{}
	service := NewService(db, store)

	seedExportResult(t, db, exportResultSeed{
		RunID:      21,
		JobID:      20,
		Capability: domain.CapabilityEmbedding,
		Status:     domain.ResultFailed,
		Output:     datatypes.JSONMap{"message": "<unsafe but escaped>", "object_uri": "file:///private"},
		Assertions: datatypes.JSONMap{"passed": 0, "total": 2},
	})
	export, err := service.CreateExport(context.Background(), CreateExportInput{
		Type:    domain.ExportHTML,
		Filters: datatypes.JSONMap{"run_id": uint64(21), "status": string(domain.ResultFailed)},
	})
	if err != nil {
		t.Fatalf("CreateExport returned error: %v", err)
	}
	export, err = service.GenerateExport(context.Background(), export.ID)
	if err != nil {
		t.Fatalf("GenerateExport returned error: %v", err)
	}
	if export.Status != domain.ExportReady || export.ArtifactID == nil {
		t.Fatalf("export = %#v, want ready with artifact", export)
	}

	body := store.bodyForKey(t, "exports/1/results.html")
	if !strings.Contains(body, "<table>") || !strings.Contains(body, "embedding") || !strings.Contains(body, "unsafe but escaped") {
		t.Fatalf("html export missing expected report content:\n%s", body)
	}
	assertDoesNotContain(t, body, "<unsafe but escaped>")
	assertDoesNotContain(t, body, "object_uri")
	assertDoesNotContain(t, body, "file:///private")
}

func TestGenerateExportXLSXCreatesWorkbookWithSummaryResultsAndErrors(t *testing.T) {
	db := newExportsTestDB(t)
	store := &fakeArtifactStore{}
	service := NewService(db, store)

	errorClass := domain.ErrorValidation
	seedExportResult(t, db, exportResultSeed{
		RunID:      31,
		JobID:      30,
		Capability: domain.CapabilityChat,
		Status:     domain.ResultError,
		ErrorClass: &errorClass,
		Output:     datatypes.JSONMap{"object_uri": "s3://private", "text": "visible"},
	})
	export, err := service.CreateExport(context.Background(), CreateExportInput{
		Type:    domain.ExportXLSX,
		Filters: datatypes.JSONMap{"run_id": uint64(31)},
	})
	if err != nil {
		t.Fatalf("CreateExport returned error: %v", err)
	}
	export, err = service.GenerateExport(context.Background(), export.ID)
	if err != nil {
		t.Fatalf("GenerateExport returned error: %v", err)
	}
	if export.Status != domain.ExportReady || export.ArtifactID == nil {
		t.Fatalf("export = %#v, want ready with artifact", export)
	}
	body := store.bodyForKey(t, "exports/1/results.xlsx")
	reader, err := zip.NewReader(bytes.NewReader([]byte(body)), int64(len(body)))
	if err != nil {
		t.Fatalf("read xlsx zip: %v", err)
	}
	contents := map[string]string{}
	for _, file := range reader.File {
		handle, err := file.Open()
		if err != nil {
			t.Fatalf("open xlsx part %s: %v", file.Name, err)
		}
		part, err := io.ReadAll(handle)
		_ = handle.Close()
		if err != nil {
			t.Fatalf("read xlsx part %s: %v", file.Name, err)
		}
		contents[file.Name] = string(part)
	}
	for _, name := range []string{"xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml", "xl/worksheets/sheet3.xml"} {
		if contents[name] == "" {
			t.Fatalf("missing xlsx sheet %s; got parts %#v", name, contents)
		}
	}
	if !strings.Contains(contents["xl/worksheets/sheet1.xml"], "Result count") || !strings.Contains(contents["xl/worksheets/sheet2.xml"], "visible") || !strings.Contains(contents["xl/worksheets/sheet3.xml"], string(errorClass)) {
		t.Fatalf("xlsx sheets missing expected data: %#v", contents)
	}
	assertDoesNotContain(t, body, "object_uri")
	assertDoesNotContain(t, body, "s3://private")
}

type fakeArtifactStore struct {
	objects map[string]fakeObject
	err     error
}

type fakeObject struct {
	body        []byte
	contentType string
}

func (f *fakeArtifactStore) Put(_ context.Context, req artifactstore.PutRequest) (artifactstore.PutResult, error) {
	if f.err != nil {
		return artifactstore.PutResult{}, f.err
	}
	if f.objects == nil {
		f.objects = map[string]fakeObject{}
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return artifactstore.PutResult{}, err
	}
	f.objects[req.Key] = fakeObject{body: body, contentType: req.ContentType}
	return artifactstore.PutResult{
		ObjectURI: fmt.Sprintf("artifact://test/%s", req.Key),
		SizeBytes: int64(len(body)),
		Checksum:  fmt.Sprintf("sha256:%d", len(body)),
	}, nil
}

func (f *fakeArtifactStore) Get(_ context.Context, objectURI string) (io.ReadCloser, error) {
	for key, object := range f.objects {
		if objectURI == fmt.Sprintf("artifact://test/%s", key) {
			return io.NopCloser(bytes.NewReader(object.body)), nil
		}
	}
	return nil, fmt.Errorf("not found")
}

func (f *fakeArtifactStore) bodyForKey(t *testing.T, key string) string {
	t.Helper()
	object, ok := f.objects[key]
	if !ok {
		t.Fatalf("missing object %q; got keys %#v", key, f.objects)
	}
	if object.contentType == "" {
		t.Fatalf("object %q missing content type", key)
	}
	return string(object.body)
}

func newExportsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&domain.Result{}, &domain.Artifact{}, &domain.Export{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

type exportResultSeed struct {
	RunID        uint64
	JobID        uint64
	ProviderID   uint64
	ModelID      uint64
	Capability   domain.Capability
	Status       domain.ResultStatus
	ErrorClass   *domain.ErrorClass
	ErrorMessage string
	Output       datatypes.JSONMap
	Assertions   datatypes.JSONMap
	ArtifactRef  bool
}

func seedExportResult(t *testing.T, db *gorm.DB, seed exportResultSeed) domain.Result {
	t.Helper()
	if seed.RunID == 0 {
		seed.RunID = 1
	}
	if seed.JobID == 0 {
		seed.JobID = uint64(time.Now().UnixNano())
	}
	if seed.ProviderID == 0 {
		seed.ProviderID = 1
	}
	if seed.ModelID == 0 {
		seed.ModelID = 1
	}
	if seed.Capability == "" {
		seed.Capability = domain.CapabilityChat
	}
	if seed.Status == "" {
		seed.Status = domain.ResultPassed
	}
	if seed.Output == nil {
		seed.Output = datatypes.JSONMap{}
	}
	if seed.Assertions == nil {
		seed.Assertions = datatypes.JSONMap{}
	}
	latency := int64(seed.JobID * 10)
	finished := time.Date(2026, 5, 9, 11, 0, 0, 0, time.UTC).Add(time.Duration(seed.JobID) * time.Minute)
	result := domain.Result{
		RunID:            seed.RunID,
		JobID:            seed.JobID,
		AttemptID:        seed.JobID,
		ProviderID:       seed.ProviderID,
		ProviderKeyID:    seed.ProviderID + 100,
		ModelID:          seed.ModelID,
		TestCaseID:       seed.JobID + 1000,
		Capability:       seed.Capability,
		Status:           seed.Status,
		ErrorClass:       seed.ErrorClass,
		ErrorMessage:     seed.ErrorMessage,
		OutputSummary:    seed.Output,
		AssertionSummary: seed.Assertions,
		LatencyMillis:    &latency,
		FinishedAt:       &finished,
	}
	if seed.ArtifactRef {
		result.ArtifactRefs = datatypes.JSONMap{
			"artifacts": []any{
				map[string]any{
					"id":              "1",
					"kind":            string(domain.ArtifactImage),
					"mime_type":       "image/png",
					"size_bytes":      float64(12),
					"checksum":        "abc",
					"object_uri":      "s3://bucket/private.png",
					"raw_request_key": "sk-private",
				},
			},
		}
	}
	result.CreatedAt = time.Date(2026, 5, 9, 10, 0, 0, 0, time.UTC).Add(time.Duration(seed.JobID) * time.Minute)
	if err := db.Create(&result).Error; err != nil {
		t.Fatalf("seed result: %v", err)
	}
	return result
}

func assertDoesNotContain(t *testing.T, body, forbidden string) {
	t.Helper()
	if strings.Contains(body, forbidden) {
		t.Fatalf("export body leaked %q:\n%s", forbidden, body)
	}
}
