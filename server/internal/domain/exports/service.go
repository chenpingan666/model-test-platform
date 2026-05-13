package exports

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	artifactstore "model-test-platform/server/internal/artifacts"
	"model-test-platform/server/internal/domain"
	"model-test-platform/server/internal/routing"
	"model-test-platform/server/internal/security"
)

var (
	ErrUnsupportedType = errors.New("unsupported export type")
)

type Service struct {
	db    *gorm.DB
	store artifactstore.Store
	now   func() time.Time
}

func NewService(db *gorm.DB, store artifactstore.Store) *Service {
	return &Service{
		db:    db,
		store: store,
		now:   func() time.Time { return time.Now().UTC() },
	}
}

type CreateExportInput struct {
	Type        domain.ExportType
	RequestedBy string
	RequestID   string
	Filters     datatypes.JSONMap
}

func (s *Service) CreateExport(ctx context.Context, input CreateExportInput) (domain.Export, error) {
	if s == nil || s.db == nil {
		return domain.Export{}, fmt.Errorf("exports service requires a database")
	}
	if err := validateExportType(input.Type); err != nil {
		return domain.Export{}, err
	}
	export := domain.Export{
		Type:        input.Type,
		Status:      domain.ExportPending,
		RequestedBy: input.RequestedBy,
		RequestID:   input.RequestID,
		Filters:     copyJSONMap(input.Filters),
	}
	if export.Filters == nil {
		export.Filters = datatypes.JSONMap{}
	}
	if err := s.db.WithContext(ctx).Create(&export).Error; err != nil {
		return domain.Export{}, err
	}
	return export, nil
}

func (s *Service) GenerateExport(ctx context.Context, exportID uint64) (domain.Export, error) {
	if s == nil || s.db == nil {
		return domain.Export{}, fmt.Errorf("exports service requires a database")
	}
	if exportID == 0 {
		return domain.Export{}, fmt.Errorf("export id is required")
	}

	var export domain.Export
	if err := s.db.WithContext(ctx).First(&export, exportID).Error; err != nil {
		return domain.Export{}, err
	}

	startedAt := s.now()
	if err := s.db.WithContext(ctx).Model(&domain.Export{}).Where("id = ?", export.ID).Updates(map[string]any{
		"status":        domain.ExportRunning,
		"started_at":    startedAt,
		"finished_at":   nil,
		"artifact_id":   nil,
		"error_message": "",
	}).Error; err != nil {
		return domain.Export{}, err
	}
	export.Status = domain.ExportRunning
	export.StartedAt = &startedAt
	export.FinishedAt = nil
	export.ArtifactID = nil
	export.ErrorMessage = ""

	content, mimeType, resultCount, err := s.render(ctx, export)
	if err != nil {
		return s.fail(ctx, export, err)
	}
	if s.store == nil {
		return s.fail(ctx, export, fmt.Errorf("artifact store is required"))
	}

	putResult, err := s.store.Put(ctx, artifactstore.PutRequest{
		Key:         exportObjectKey(export),
		Body:        bytes.NewReader(content),
		ContentType: mimeType,
		Metadata: map[string]string{
			"export_id": strconv.FormatUint(export.ID, 10),
			"type":      string(export.Type),
		},
	})
	if err != nil {
		return s.fail(ctx, export, fmt.Errorf("store export artifact: %w", err))
	}

	artifact := domain.Artifact{
		RunID:          runIDFromFilters(export.Filters),
		Kind:           domain.ArtifactExport,
		ObjectURI:      putResult.ObjectURI,
		MimeType:       mimeType,
		SizeBytes:      putResult.SizeBytes,
		Checksum:       putResult.Checksum,
		RedactionState: "redacted",
		Metadata: datatypes.JSONMap{
			"export_id":    export.ID,
			"export_type":  export.Type,
			"result_count": resultCount,
		},
	}

	finishedAt := s.now()
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&artifact).Error; err != nil {
			return err
		}
		return tx.Model(&domain.Export{}).Where("id = ?", export.ID).Updates(map[string]any{
			"status":        domain.ExportReady,
			"artifact_id":   artifact.ID,
			"finished_at":   finishedAt,
			"error_message": "",
		}).Error
	}); err != nil {
		return s.fail(ctx, export, fmt.Errorf("record export artifact: %w", err))
	}

	if err := s.db.WithContext(ctx).First(&export, export.ID).Error; err != nil {
		return domain.Export{}, err
	}
	return export, nil
}

func (s *Service) render(ctx context.Context, export domain.Export) ([]byte, string, int, error) {
	if err := validateExportType(export.Type); err != nil {
		return nil, "", 0, err
	}
	results, err := s.filteredResults(ctx, export.Filters)
	if err != nil {
		return nil, "", 0, err
	}
	resultCount := len(results)

	rows := make([]exportResult, 0, len(results))
	for _, result := range results {
		rows = append(rows, toExportResult(result))
	}

	switch export.Type {
	case domain.ExportJSON:
		body, err := renderJSON(export, rows)
		return body, "application/json", resultCount, err
	case domain.ExportCSV:
		body, err := renderCSV(rows)
		return body, "text/csv", resultCount, err
	case domain.ExportHTML:
		body, err := renderHTML(export, rows)
		return body, "text/html; charset=utf-8", resultCount, err
	case domain.ExportXLSX:
		body, err := renderXLSX(export, rows)
		return body, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", resultCount, err
	default:
		return nil, "", 0, fmt.Errorf("%w %q", ErrUnsupportedType, export.Type)
	}
}

func (s *Service) filteredResults(ctx context.Context, filters datatypes.JSONMap) ([]domain.Result, error) {
	query := s.db.WithContext(ctx).Model(&domain.Result{})
	var err error
	if query, err = applyFilters(query, filters); err != nil {
		return nil, err
	}

	var results []domain.Result
	if err := query.Order("created_at asc, id asc").Find(&results).Error; err != nil {
		return nil, err
	}
	return results, nil
}

func applyFilters(query *gorm.DB, filters datatypes.JSONMap) (*gorm.DB, error) {
	if filters == nil {
		return query, nil
	}
	uintFilters := []struct {
		column string
		keys   []string
	}{
		{column: "run_id", keys: []string{"run_id", "runId"}},
		{column: "provider_id", keys: []string{"provider_id", "providerId"}},
		{column: "model_id", keys: []string{"model_id", "modelId"}},
	}
	for _, item := range uintFilters {
		value, ok, err := filterUint(filters, item.keys...)
		if err != nil {
			return nil, err
		}
		if ok {
			query = query.Where(item.column+" = ?", value)
		}
	}

	if status, ok := filterString(filters, "status"); ok {
		query = query.Where("status = ?", domain.ResultStatus(status))
	}
	if capability, ok := filterString(filters, "capability"); ok {
		query = query.Where("capability = ?", domain.Capability(capability))
	}
	if errorClass, ok := filterString(filters, "error_class", "errorClass"); ok {
		query = query.Where("error_class = ?", domain.ErrorClass(errorClass))
	}
	return query, nil
}

func renderJSON(export domain.Export, rows []exportResult) ([]byte, error) {
	document := exportDocument{
		ExportID:    export.ID,
		Type:        export.Type,
		Filters:     sanitizedMap(map[string]any(export.Filters)),
		GeneratedAt: time.Now().UTC(),
		ResultCount: len(rows),
		Results:     rows,
	}
	delete(document.Filters, "_result_count")
	return json.MarshalIndent(document, "", "  ")
}

func renderCSV(rows []exportResult) ([]byte, error) {
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	header := []string{
		"id",
		"run_id",
		"job_id",
		"attempt_id",
		"provider_id",
		"provider_key_id",
		"model_id",
		"test_case_id",
		"capability",
		"adapter_id",
		"endpoint_family",
		"invocation_mode",
		"profile_source",
		"invocation_profile",
		"status",
		"error_class",
		"error_message",
		"provider_status_code",
		"latency_millis",
		"ttfb_millis",
		"output_summary",
		"assertion_summary",
		"artifact_refs",
		"created_at",
		"finished_at",
	}
	if err := writer.Write(header); err != nil {
		return nil, err
	}
	for _, row := range rows {
		record := []string{
			strconv.FormatUint(row.ID, 10),
			strconv.FormatUint(row.RunID, 10),
			strconv.FormatUint(row.JobID, 10),
			strconv.FormatUint(row.AttemptID, 10),
			strconv.FormatUint(row.ProviderID, 10),
			strconv.FormatUint(row.ProviderKeyID, 10),
			strconv.FormatUint(row.ModelID, 10),
			strconv.FormatUint(row.TestCaseID, 10),
			string(row.Capability),
			row.AdapterID,
			row.EndpointFamily,
			string(row.InvocationMode),
			row.ProfileSource,
			row.InvocationProfile,
			string(row.Status),
			errorClassString(row.ErrorClass),
			row.ErrorMessage,
			intPtrString(row.ProviderStatusCode),
			int64PtrString(row.LatencyMillis),
			int64PtrString(row.TTFBMillis),
			mustJSON(row.OutputSummary),
			mustJSON(row.AssertionSummary),
			mustJSON(row.ArtifactRefs),
			formatTime(row.CreatedAt),
			formatTimePtr(row.FinishedAt),
		}
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func renderHTML(export domain.Export, rows []exportResult) ([]byte, error) {
	viewRows := make([]htmlResult, 0, len(rows))
	for _, row := range rows {
		viewRows = append(viewRows, htmlResult{
			ID:                strconv.FormatUint(row.ID, 10),
			RunID:             strconv.FormatUint(row.RunID, 10),
			ProviderID:        strconv.FormatUint(row.ProviderID, 10),
			ModelID:           strconv.FormatUint(row.ModelID, 10),
			TestCaseID:        strconv.FormatUint(row.TestCaseID, 10),
			Capability:        string(row.Capability),
			AdapterID:         row.AdapterID,
			EndpointFamily:    row.EndpointFamily,
			InvocationMode:    string(row.InvocationMode),
			InvocationProfile: row.InvocationProfile,
			Status:            string(row.Status),
			ErrorClass:        errorClassString(row.ErrorClass),
			ErrorMessage:      row.ErrorMessage,
			LatencyMillis:     int64PtrString(row.LatencyMillis),
			OutputSummary:     mustJSON(row.OutputSummary),
			AssertionSummary:  mustJSON(row.AssertionSummary),
			ArtifactRefs:      mustJSON(row.ArtifactRefs),
			CreatedAt:         formatTime(row.CreatedAt),
			FinishedAt:        formatTimePtr(row.FinishedAt),
		})
	}
	data := htmlDocument{
		ExportID:    strconv.FormatUint(export.ID, 10),
		Type:        string(export.Type),
		GeneratedAt: formatTime(time.Now().UTC()),
		ResultCount: len(rows),
		Rows:        viewRows,
	}
	var buf bytes.Buffer
	if err := htmlReportTemplate.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func renderXLSX(export domain.Export, rows []exportResult) ([]byte, error) {
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)

	files := map[string]string{
		"[Content_Types].xml":        xlsxContentTypes,
		"_rels/.rels":                xlsxRootRels,
		"xl/workbook.xml":            xlsxWorkbook,
		"xl/_rels/workbook.xml.rels": xlsxWorkbookRels,
		"xl/styles.xml":              xlsxStyles,
		"docProps/core.xml":          renderXLSXCore(export),
		"docProps/app.xml":           xlsxApp,
		"xl/worksheets/sheet1.xml":   renderXLSXSheet(summarySheetRows(export, rows)),
		"xl/worksheets/sheet2.xml":   renderXLSXSheet(resultsSheetRows(rows)),
		"xl/worksheets/sheet3.xml":   renderXLSXSheet(errorClassSheetRows(rows)),
	}
	order := []string{
		"[Content_Types].xml",
		"_rels/.rels",
		"docProps/core.xml",
		"docProps/app.xml",
		"xl/workbook.xml",
		"xl/_rels/workbook.xml.rels",
		"xl/styles.xml",
		"xl/worksheets/sheet1.xml",
		"xl/worksheets/sheet2.xml",
		"xl/worksheets/sheet3.xml",
	}
	for _, name := range order {
		file, err := writer.Create(name)
		if err != nil {
			_ = writer.Close()
			return nil, err
		}
		if _, err := file.Write([]byte(files[name])); err != nil {
			_ = writer.Close()
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Service) fail(ctx context.Context, export domain.Export, cause error) (domain.Export, error) {
	finishedAt := s.now()
	message := cause.Error()
	if len(message) > 2048 {
		message = message[:2048]
	}
	err := s.db.WithContext(ctx).Model(&domain.Export{}).Where("id = ?", export.ID).Updates(map[string]any{
		"status":        domain.ExportFailed,
		"finished_at":   finishedAt,
		"error_message": message,
	}).Error
	if err != nil {
		return domain.Export{}, errors.Join(cause, err)
	}
	if reloadErr := s.db.WithContext(ctx).First(&export, export.ID).Error; reloadErr != nil {
		return domain.Export{}, errors.Join(cause, reloadErr)
	}
	return export, cause
}

func validateExportType(exportType domain.ExportType) error {
	switch exportType {
	case domain.ExportJSON, domain.ExportCSV, domain.ExportHTML, domain.ExportXLSX:
		return nil
	case "":
		return fmt.Errorf("export type is required")
	default:
		return fmt.Errorf("%w %q", ErrUnsupportedType, exportType)
	}
}

func toExportResult(result domain.Result) exportResult {
	return exportResult{
		ID:                 result.ID,
		RunID:              result.RunID,
		JobID:              result.JobID,
		AttemptID:          result.AttemptID,
		ProviderID:         result.ProviderID,
		ProviderKeyID:      result.ProviderKeyID,
		ModelID:            result.ModelID,
		TestCaseID:         result.TestCaseID,
		Capability:         result.Capability,
		AdapterID:          result.AdapterID,
		EndpointFamily:     result.EndpointFamily,
		InvocationMode:     result.InvocationMode,
		ProfileSource:      result.ProfileSource,
		ProfileSnapshot:    sanitizedMap(map[string]any(result.ProfileSnapshot)),
		InvocationProfile:  profileNameFromSnapshotMap(result.ProfileSnapshot),
		Status:             result.Status,
		ErrorClass:         result.ErrorClass,
		ErrorMessage:       security.RedactString(result.ErrorMessage),
		ProviderStatusCode: result.ProviderStatusCode,
		LatencyMillis:      result.LatencyMillis,
		TTFBMillis:         result.TTFBMillis,
		OutputSummary:      sanitizedMap(map[string]any(result.OutputSummary)),
		AssertionSummary:   sanitizedMap(map[string]any(result.AssertionSummary)),
		ArtifactRefs:       safeArtifactRefs(result.ArtifactRefs),
		CreatedAt:          result.CreatedAt,
		FinishedAt:         result.FinishedAt,
	}
}

func profileNameFromSnapshotMap(value datatypes.JSONMap) string {
	if snapshot, ok := routing.FromJSONMap(value); ok {
		return routing.ProfileName(snapshot)
	}
	return ""
}

type exportDocument struct {
	ExportID    uint64            `json:"export_id"`
	Type        domain.ExportType `json:"type"`
	Filters     map[string]any    `json:"filters"`
	GeneratedAt time.Time         `json:"generated_at"`
	ResultCount int               `json:"result_count"`
	Results     []exportResult    `json:"results"`
}

type exportResult struct {
	ID                 uint64                `json:"id"`
	RunID              uint64                `json:"run_id"`
	JobID              uint64                `json:"job_id"`
	AttemptID          uint64                `json:"attempt_id"`
	ProviderID         uint64                `json:"provider_id"`
	ProviderKeyID      uint64                `json:"provider_key_id"`
	ModelID            uint64                `json:"model_id"`
	TestCaseID         uint64                `json:"test_case_id"`
	Capability         domain.Capability     `json:"capability"`
	AdapterID          string                `json:"adapter_id,omitempty"`
	EndpointFamily     string                `json:"endpoint_family,omitempty"`
	InvocationMode     domain.InvocationMode `json:"invocation_mode,omitempty"`
	ProfileSource      string                `json:"profile_source,omitempty"`
	ProfileSnapshot    map[string]any        `json:"profile_snapshot,omitempty"`
	InvocationProfile  string                `json:"invocation_profile,omitempty"`
	Status             domain.ResultStatus   `json:"status"`
	ErrorClass         *domain.ErrorClass    `json:"error_class,omitempty"`
	ErrorMessage       string                `json:"error_message,omitempty"`
	ProviderStatusCode *int                  `json:"provider_status_code,omitempty"`
	LatencyMillis      *int64                `json:"latency_millis,omitempty"`
	TTFBMillis         *int64                `json:"ttfb_millis,omitempty"`
	OutputSummary      map[string]any        `json:"output_summary"`
	AssertionSummary   map[string]any        `json:"assertion_summary"`
	ArtifactRefs       []map[string]any      `json:"artifact_refs"`
	CreatedAt          time.Time             `json:"created_at"`
	FinishedAt         *time.Time            `json:"finished_at,omitempty"`
}

type htmlDocument struct {
	ExportID    string
	Type        string
	GeneratedAt string
	ResultCount int
	Rows        []htmlResult
}

type htmlResult struct {
	ID                string
	RunID             string
	ProviderID        string
	ModelID           string
	TestCaseID        string
	Capability        string
	AdapterID         string
	EndpointFamily    string
	InvocationMode    string
	InvocationProfile string
	Status            string
	ErrorClass        string
	ErrorMessage      string
	LatencyMillis     string
	OutputSummary     string
	AssertionSummary  string
	ArtifactRefs      string
	CreatedAt         string
	FinishedAt        string
}

var htmlReportTemplate = template.Must(template.New("export-report").Parse(`<!doctype html>
<html>
<head>
  <meta charset="utf-8">
  <title>Export {{.ExportID}}</title>
  <style>
    body { font-family: system-ui, sans-serif; margin: 24px; color: #1f2933; }
    table { border-collapse: collapse; width: 100%; }
    th, td { border: 1px solid #d9e2ec; padding: 8px; text-align: left; vertical-align: top; }
    th { background: #f0f4f8; }
    pre { margin: 0; white-space: pre-wrap; word-break: break-word; }
  </style>
</head>
<body>
  <h1>Export {{.ExportID}}</h1>
  <p>Type: {{.Type}} | Results: {{.ResultCount}} | Generated: {{.GeneratedAt}}</p>
  <table>
    <thead>
      <tr>
        <th>ID</th>
        <th>Run</th>
        <th>Provider</th>
        <th>Model</th>
        <th>Case</th>
		<th>Capability</th>
        <th>Adapter</th>
        <th>Endpoint</th>
        <th>Mode</th>
        <th>Profile</th>
        <th>Status</th>
        <th>Error</th>
        <th>Latency ms</th>
        <th>Output</th>
        <th>Assertions</th>
        <th>Artifacts</th>
        <th>Created</th>
        <th>Finished</th>
      </tr>
    </thead>
    <tbody>
      {{range .Rows}}
      <tr>
        <td>{{.ID}}</td>
        <td>{{.RunID}}</td>
        <td>{{.ProviderID}}</td>
        <td>{{.ModelID}}</td>
        <td>{{.TestCaseID}}</td>
        <td>{{.Capability}}</td>
        <td>{{.AdapterID}}</td>
        <td>{{.EndpointFamily}}</td>
        <td>{{.InvocationMode}}</td>
        <td>{{.InvocationProfile}}</td>
        <td>{{.Status}}</td>
        <td>{{if .ErrorClass}}{{.ErrorClass}}{{end}}{{if .ErrorMessage}} {{.ErrorMessage}}{{end}}</td>
        <td>{{.LatencyMillis}}</td>
        <td><pre>{{.OutputSummary}}</pre></td>
        <td><pre>{{.AssertionSummary}}</pre></td>
        <td><pre>{{.ArtifactRefs}}</pre></td>
        <td>{{.CreatedAt}}</td>
        <td>{{.FinishedAt}}</td>
      </tr>
      {{end}}
    </tbody>
  </table>
</body>
</html>`))

var xlsxContentTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>
  <Override PartName="/docProps/app.xml" ContentType="application/vnd.openxmlformats-officedocument.extended-properties+xml"/>
  <Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
  <Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>
  <Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
  <Override PartName="/xl/worksheets/sheet2.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
  <Override PartName="/xl/worksheets/sheet3.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
</Types>`

var xlsxRootRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>
  <Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/extended-properties" Target="docProps/app.xml"/>
</Relationships>`

var xlsxWorkbook = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets>
    <sheet name="Summary" sheetId="1" r:id="rId1"/>
    <sheet name="Results" sheetId="2" r:id="rId2"/>
    <sheet name="Error Classes" sheetId="3" r:id="rId3"/>
  </sheets>
</workbook>`

var xlsxWorkbookRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/>
  <Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet3.xml"/>
  <Relationship Id="rId4" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
</Relationships>`

var xlsxStyles = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts>
  <fills count="1"><fill><patternFill patternType="none"/></fill></fills>
  <borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>
  <cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>
  <cellXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/></cellXfs>
</styleSheet>`

var xlsxApp = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties" xmlns:vt="http://schemas.openxmlformats.org/officeDocument/2006/docPropsVTypes">
  <Application>model-test-platform</Application>
</Properties>`

func renderXLSXCore(export domain.Export) string {
	generatedAt := time.Now().UTC().Format(time.RFC3339)
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <dc:title>Export ` + escapeXML(strconv.FormatUint(export.ID, 10)) + `</dc:title>
  <dc:creator>` + escapeXML(export.RequestedBy) + `</dc:creator>
  <dcterms:created xsi:type="dcterms:W3CDTF">` + escapeXML(generatedAt) + `</dcterms:created>
  <dcterms:modified xsi:type="dcterms:W3CDTF">` + escapeXML(generatedAt) + `</dcterms:modified>
</cp:coreProperties>`
}

func summarySheetRows(export domain.Export, rows []exportResult) [][]string {
	statusCounts := map[domain.ResultStatus]int{}
	for _, row := range rows {
		statusCounts[row.Status]++
	}
	return [][]string{
		{"Metric", "Value"},
		{"Export ID", strconv.FormatUint(export.ID, 10)},
		{"Type", string(export.Type)},
		{"Result count", strconv.Itoa(len(rows))},
		{"Passed", strconv.Itoa(statusCounts[domain.ResultPassed])},
		{"Failed", strconv.Itoa(statusCounts[domain.ResultFailed])},
		{"Error", strconv.Itoa(statusCounts[domain.ResultError])},
		{"Skipped", strconv.Itoa(statusCounts[domain.ResultSkipped])},
		{"Canceled", strconv.Itoa(statusCounts[domain.ResultCanceled])},
		{"Timed out", strconv.Itoa(statusCounts[domain.ResultTimedOut])},
		{"Generated at", time.Now().UTC().Format(time.RFC3339)},
	}
}

func resultsSheetRows(rows []exportResult) [][]string {
	out := [][]string{{
		"id",
		"run_id",
		"job_id",
		"attempt_id",
		"provider_id",
		"provider_key_id",
		"model_id",
		"test_case_id",
		"capability",
		"adapter_id",
		"endpoint_family",
		"invocation_mode",
		"profile_source",
		"invocation_profile",
		"status",
		"error_class",
		"error_message",
		"provider_status_code",
		"latency_millis",
		"ttfb_millis",
		"output_summary",
		"assertion_summary",
		"artifact_refs",
		"created_at",
		"finished_at",
	}}
	for _, row := range rows {
		out = append(out, []string{
			strconv.FormatUint(row.ID, 10),
			strconv.FormatUint(row.RunID, 10),
			strconv.FormatUint(row.JobID, 10),
			strconv.FormatUint(row.AttemptID, 10),
			strconv.FormatUint(row.ProviderID, 10),
			strconv.FormatUint(row.ProviderKeyID, 10),
			strconv.FormatUint(row.ModelID, 10),
			strconv.FormatUint(row.TestCaseID, 10),
			string(row.Capability),
			row.AdapterID,
			row.EndpointFamily,
			string(row.InvocationMode),
			row.ProfileSource,
			row.InvocationProfile,
			string(row.Status),
			errorClassString(row.ErrorClass),
			row.ErrorMessage,
			intPtrString(row.ProviderStatusCode),
			int64PtrString(row.LatencyMillis),
			int64PtrString(row.TTFBMillis),
			mustJSON(row.OutputSummary),
			mustJSON(row.AssertionSummary),
			mustJSON(row.ArtifactRefs),
			formatTime(row.CreatedAt),
			formatTimePtr(row.FinishedAt),
		})
	}
	return out
}

func errorClassSheetRows(rows []exportResult) [][]string {
	counts := map[string]int{}
	for _, row := range rows {
		key := errorClassString(row.ErrorClass)
		if key == "" {
			key = "none"
		}
		counts[key]++
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := [][]string{{"error_class", "count"}}
	for _, key := range keys {
		out = append(out, []string{key, strconv.Itoa(counts[key])})
	}
	return out
}

func renderXLSXSheet(rows [][]string) string {
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	buf.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for rowIndex, row := range rows {
		buf.WriteString(`<row r="`)
		buf.WriteString(strconv.Itoa(rowIndex + 1))
		buf.WriteString(`">`)
		for columnIndex, value := range row {
			cellRef := xlsxCellRef(columnIndex+1, rowIndex+1)
			buf.WriteString(`<c r="`)
			buf.WriteString(cellRef)
			buf.WriteString(`" t="inlineStr"><is><t>`)
			buf.WriteString(escapeXML(value))
			buf.WriteString(`</t></is></c>`)
		}
		buf.WriteString(`</row>`)
	}
	buf.WriteString(`</sheetData></worksheet>`)
	return buf.String()
}

func xlsxCellRef(column int, row int) string {
	var letters []byte
	for column > 0 {
		column--
		letters = append([]byte{byte('A' + column%26)}, letters...)
		column /= 26
	}
	return string(letters) + strconv.Itoa(row)
}

func escapeXML(value string) string {
	var buf bytes.Buffer
	template.HTMLEscape(&buf, []byte(value))
	return buf.String()
}

func safeArtifactRefs(refs datatypes.JSONMap) []map[string]any {
	values := artifactRefValues(refs)
	out := make([]map[string]any, 0, len(values))
	for _, value := range values {
		raw, ok := mapFromAny(value)
		if !ok {
			continue
		}
		item := map[string]any{}
		copySafeArtifactField(item, raw, "id", "id")
		copySafeArtifactField(item, raw, "kind", "kind")
		copySafeArtifactField(item, raw, "mime_type", "mime_type")
		copySafeArtifactField(item, raw, "mimeType", "mime_type")
		copySafeArtifactField(item, raw, "size_bytes", "size_bytes")
		copySafeArtifactField(item, raw, "sizeBytes", "size_bytes")
		copySafeArtifactField(item, raw, "checksum", "checksum")
		if id, ok := safeArtifactID(item); ok {
			item["download_url"] = "/api/v1/artifacts/" + id
		}
		if len(item) > 0 {
			out = append(out, item)
		}
	}
	return out
}

func artifactRefValues(refs datatypes.JSONMap) []any {
	if len(refs) == 0 {
		return nil
	}
	for _, key := range []string{"artifacts", "items"} {
		if value, ok := refs[key]; ok {
			return sliceFromAny(value)
		}
	}
	return nil
}

func copySafeArtifactField(out map[string]any, raw map[string]any, from, to string) {
	value, ok := raw[from]
	if !ok || value == nil {
		return
	}
	out[to] = sanitizeValue(value)
}

func safeArtifactID(raw map[string]any) (string, bool) {
	value, ok := raw["id"]
	if !ok || value == nil {
		return "", false
	}
	id := strings.TrimSpace(fmt.Sprint(value))
	if id == "" {
		return "", false
	}
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return "", false
	}
	return id, true
}

func sanitizedMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range in {
		if key == "_result_count" || sensitiveExportKey(key) {
			continue
		}
		out[key] = sanitizeValue(value)
	}
	return out
}

func sanitizeValue(value any) any {
	switch typed := value.(type) {
	case datatypes.JSONMap:
		return sanitizedMap(map[string]any(typed))
	case map[string]any:
		return sanitizedMap(typed)
	case map[string]string:
		out := map[string]any{}
		for key, value := range typed {
			if sensitiveExportKey(key) {
				continue
			}
			out[key] = security.RedactString(value)
		}
		return out
	case string:
		return security.RedactString(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, sanitizeValue(item))
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, sanitizedMap(item))
		}
		return out
	case []datatypes.JSONMap:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, sanitizedMap(map[string]any(item)))
		}
		return out
	default:
		return value
	}
}

func sensitiveExportKey(key string) bool {
	normalized := strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
	switch normalized {
	case "objecturi", "rawrequest", "rawrequestkey", "requestkey", "apikey", "authorization", "keyciphertext", "keynonce", "plaintextkey":
		return true
	default:
		return false
	}
}

func filterUint(filters datatypes.JSONMap, keys ...string) (uint64, bool, error) {
	value, ok := firstFilterValue(filters, keys...)
	if !ok || value == nil {
		return 0, false, nil
	}
	parsed, err := parseUint(value)
	if err != nil {
		return 0, false, fmt.Errorf("filter %s: %w", keys[0], err)
	}
	return parsed, true, nil
}

func filterString(filters datatypes.JSONMap, keys ...string) (string, bool) {
	value, ok := firstFilterValue(filters, keys...)
	if !ok || value == nil {
		return "", false
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "" {
		return "", false
	}
	return text, true
}

func firstFilterValue(filters datatypes.JSONMap, keys ...string) (any, bool) {
	for _, key := range keys {
		if value, ok := filters[key]; ok {
			return value, true
		}
	}
	return nil, false
}

func parseUint(value any) (uint64, error) {
	switch typed := value.(type) {
	case uint64:
		return typed, nil
	case uint:
		return uint64(typed), nil
	case uint32:
		return uint64(typed), nil
	case int:
		if typed < 0 {
			return 0, fmt.Errorf("must be non-negative")
		}
		return uint64(typed), nil
	case int64:
		if typed < 0 {
			return 0, fmt.Errorf("must be non-negative")
		}
		return uint64(typed), nil
	case int32:
		if typed < 0 {
			return 0, fmt.Errorf("must be non-negative")
		}
		return uint64(typed), nil
	case float64:
		if typed < 0 || math.Trunc(typed) != typed {
			return 0, fmt.Errorf("must be a whole non-negative number")
		}
		return uint64(typed), nil
	case float32:
		if typed < 0 || math.Trunc(float64(typed)) != float64(typed) {
			return 0, fmt.Errorf("must be a whole non-negative number")
		}
		return uint64(typed), nil
	case json.Number:
		parsed, err := strconv.ParseUint(typed.String(), 10, 64)
		if err != nil {
			return 0, err
		}
		return parsed, nil
	case string:
		return strconv.ParseUint(strings.TrimSpace(typed), 10, 64)
	default:
		return 0, fmt.Errorf("unsupported value %T", value)
	}
}

func runIDFromFilters(filters datatypes.JSONMap) *uint64 {
	value, ok, err := filterUint(filters, "run_id", "runId")
	if err != nil || !ok {
		return nil
	}
	return &value
}

func copyJSONMap(in datatypes.JSONMap) datatypes.JSONMap {
	if in == nil {
		return nil
	}
	out := datatypes.JSONMap{}
	for key, value := range in {
		out[key] = value
	}
	return out
}

func exportObjectKey(export domain.Export) string {
	return fmt.Sprintf("exports/%d/results.%s", export.ID, export.Type)
}

func mapFromAny(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		return typed, true
	case datatypes.JSONMap:
		return map[string]any(typed), true
	default:
		return nil, false
	}
}

func sliceFromAny(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	case []datatypes.JSONMap:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	default:
		return nil
	}
}

func mustJSON(value any) string {
	body, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(body)
}

func errorClassString(value *domain.ErrorClass) string {
	if value == nil {
		return ""
	}
	return string(*value)
}

func intPtrString(value *int) string {
	if value == nil {
		return ""
	}
	return strconv.Itoa(*value)
}

func int64PtrString(value *int64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatInt(*value, 10)
}

func formatTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func formatTimePtr(value *time.Time) string {
	if value == nil {
		return ""
	}
	return formatTime(*value)
}
