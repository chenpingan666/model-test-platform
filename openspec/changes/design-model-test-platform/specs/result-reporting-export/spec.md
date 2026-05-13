## ADDED Requirements

### Requirement: Attempt Evidence
The system SHALL record evidence for each execution attempt, including timing, request metadata, response metadata, trace ID, adapter ID, retry reason, and artifact references.

#### Scenario: Attempt recorded
- **WHEN** a worker invokes an upstream provider
- **THEN** the system SHALL create an attempt record with run ID, job ID, attempt number, provider, key, model, capability, and trace ID

#### Scenario: Retry creates new attempt
- **WHEN** a job is retried
- **THEN** the system SHALL create a new attempt and preserve the previous attempt evidence

### Requirement: Result Normalization
The system SHALL normalize final job outcomes into passed, failed, error, skipped, canceled, or timed-out result records.

#### Scenario: Passing result
- **WHEN** a job completes and all assertions pass
- **THEN** the result SHALL be marked passed with normalized output summary

#### Scenario: Provider error result
- **WHEN** a job fails due to a provider or network error
- **THEN** the result SHALL include classified error class, provider status code where available, and redacted error message

### Requirement: Usage And Cost Recording
The system SHALL record token usage, media usage, duration, model pricing inputs, and estimated cost where available.

#### Scenario: Usage returned by provider
- **WHEN** a provider response includes usage fields
- **THEN** the system SHALL normalize and store prompt, completion, total token, and provider-specific usage details

#### Scenario: Usage unavailable
- **WHEN** a provider response lacks usage fields
- **THEN** the system SHALL mark usage as unavailable instead of inventing values

#### Scenario: Cost estimate available
- **WHEN** pricing data exists for the executed model and usage is available
- **THEN** the system SHALL compute and store estimated cost for the result

### Requirement: Artifact Storage
The system SHALL store large raw evidence and generated media as artifacts with object URI, kind, MIME type, size, checksum, and redaction status.

#### Scenario: Store raw response artifact
- **WHEN** a raw response body is larger than the inline storage threshold
- **THEN** the system SHALL store it as an artifact and reference it from the result

#### Scenario: Store generated media artifact
- **WHEN** an image, audio, video, or music test returns a downloadable asset
- **THEN** the system SHALL store or reference that asset as an artifact linked to the result

#### Scenario: Collect embedded media payload
- **WHEN** a provider returns generated media as `b64_json`, data URL, or another embedded base64 field
- **THEN** the system SHALL decode the bytes into artifact storage, persist MIME type, size, checksum, and source metadata, and keep only a truncated/redacted preview in inline raw evidence

#### Scenario: Collect URL-only media payload
- **WHEN** a provider returns generated media as an HTTP or HTTPS URL and artifact storage is available
- **THEN** the worker SHALL download the asset within bounded timeout and size limits, persist it as an artifact, and retain the upstream URL only as source metadata

#### Scenario: Download artifact safely
- **WHEN** an operator opens an artifact link from result or report details
- **THEN** the API SHALL stream the artifact through an authenticated application route without exposing internal object URIs, local file paths, signed URLs, or raw base64 payloads

### Requirement: Summary Reports
The system SHALL compute summaries by run, provider, key, model, capability, test case, error class, latency, stream metrics, and cost.

#### Scenario: Run summary
- **WHEN** a run completes
- **THEN** the system SHALL compute pass rate, failure counts, skipped counts, latency metrics, cost totals, and top error classes

#### Scenario: Provider comparison
- **WHEN** an operator views provider comparison
- **THEN** the system SHALL show success rate, average latency, p95 latency, cost, and error distribution per provider

### Requirement: Run And Case First Results
The system SHALL default result browsing, report summaries, and exports to run/case-first grouping before provider/model-first analysis.

#### Scenario: List results for a run
- **WHEN** an operator opens a run result view
- **THEN** the system SHALL group results by test case in suite snapshot order and then by capability, model, provider, key, and attempt timeline

#### Scenario: Sort result severity within case
- **WHEN** a case has mixed outcomes across targets
- **THEN** the default sort SHALL show error, failed, timed-out, canceled, skipped, and passed outcomes in that order before secondary provider/model sorting

#### Scenario: Drill from case to attempts
- **WHEN** an operator selects a case outcome row
- **THEN** the detail response SHALL include target candidate metadata, selected profile, profile source, adapter ID, endpoint family, invocation mode, assertions, usage, cost, artifacts, and attempt evidence

#### Scenario: Provider-first view requested
- **WHEN** an operator explicitly chooses provider or model comparison
- **THEN** the system MAY return provider/model-first grouping while preserving run ID and test case context for every row

### Requirement: Regression Comparison
The system SHALL compare runs and identify changed availability, changed pass/fail status, latency regression, cost regression, and capability drift.

#### Scenario: Compare two runs
- **WHEN** an operator compares a baseline run and a candidate run
- **THEN** the system SHALL list newly failing, newly passing, missing, added, slower, faster, more expensive, and cheaper result groups

#### Scenario: Match regression by run case target
- **WHEN** the system compares a baseline and candidate run
- **THEN** it SHALL match rows by test case ID/version, provider, key, model, capability, and selected profile or endpoint family

#### Scenario: Capability drift detected
- **WHEN** a previously passing capability probe fails in a later run
- **THEN** the report SHALL flag capability drift for the affected provider, key, model, and capability

### Requirement: Export
The system SHALL export filtered result and summary data as JSON, CSV, XLSX, and HTML report artifacts.

#### Scenario: Create CSV export
- **WHEN** an operator requests CSV export for a filtered result set
- **THEN** the system SHALL enqueue an export task and produce a downloadable CSV artifact

#### Scenario: Create XLSX export
- **WHEN** an operator requests XLSX export
- **THEN** the system SHALL include summary sheets, result sheets, and error-class sheets where data is available

#### Scenario: Export run case order
- **WHEN** an operator exports results scoped to a run
- **THEN** the export SHALL order rows by run, suite case order, severity, provider, model, key, and attempt number

#### Scenario: Export routing metadata
- **WHEN** an export includes result detail rows
- **THEN** the export SHALL include target candidate ID where available, profile source, adapter ID, endpoint family, and invocation mode

#### Scenario: Export redaction
- **WHEN** an export includes request or response evidence
- **THEN** the export SHALL include only redacted evidence and SHALL exclude plaintext API keys
