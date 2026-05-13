## ADDED Requirements

### Requirement: Navigator-Style Console Layout
The management console SHALL use a compact internal-console layout inspired by the referenced Navigator project, with top navigation, secondary module tabs, Ant Design components, and high-density operational views.

#### Scenario: Open console
- **WHEN** an authenticated operator opens the application
- **THEN** the console SHALL show top-level navigation for Overview, Providers, Models, Suites, Runs, Results, Reports, and Settings

#### Scenario: Responsive layout
- **WHEN** the console is opened on a narrow viewport
- **THEN** tables and controls SHALL remain usable without incoherent overlap or horizontal page overflow

### Requirement: Overview Dashboard
The console SHALL present aggregate system health, recent run status, provider health, key issues, model coverage, cost, and failure trends.

#### Scenario: View overview
- **WHEN** an operator opens Overview
- **THEN** the UI SHALL show key metrics for active providers, active keys, available models, latest runs, pass rate, failure rate, average latency, and estimated cost

#### Scenario: Drill into failure trend
- **WHEN** an operator selects a failure trend or error class
- **THEN** the UI SHALL navigate or open a drawer with filtered result details

### Requirement: Provider And Key Pages
The console SHALL allow operators to manage providers and keys through forms, tables, status tags, action buttons, and detail drawers.

#### Scenario: Add provider from UI
- **WHEN** an operator submits the provider form
- **THEN** the UI SHALL call the provider API, show validation feedback, and refresh the provider list

#### Scenario: View key health
- **WHEN** an operator opens a key detail drawer
- **THEN** the UI SHALL show last check status, balance, quota, accessible model counts, recent failures, and audit metadata

### Requirement: Model Catalog Page
The console SHALL display model discovery results and a capability matrix with filters for provider, key, model, capability, status, and confidence.

#### Scenario: View model catalog
- **WHEN** an operator opens Models
- **THEN** the UI SHALL show model rows with provider, model ID, status, discovered time, capability summary, and key availability summary

#### Scenario: Capability matrix drill-down
- **WHEN** an operator selects a capability cell
- **THEN** the UI SHALL open a detail drawer with probe evidence, source, confidence, last run, and related results

#### Scenario: Filter models by vendor brand and series
- **WHEN** an operator filters Models by upstream vendor, brand, series, capability, and invocation mode
- **THEN** the UI SHALL show matching catalog rows and preserve those filters for suite target selection

#### Scenario: View call profile
- **WHEN** an operator opens model capability details
- **THEN** the UI SHALL show the selected model call profile, profile source, adapter ID, endpoint family, invocation mode, confidence, and override status

#### Scenario: Edit routing override
- **WHEN** an authorized operator edits a model call profile override
- **THEN** the UI SHALL validate the adapter/capability combination and warn that future runs may route differently

### Requirement: Suite And Case Management Pages
The console SHALL provide CRUD workflows for test cases, fixtures, assertions, suites, selectors, budgets, and schedules.

#### Scenario: Edit test case
- **WHEN** an operator edits a test case
- **THEN** the UI SHALL validate required fields and warn that future runs will use the new version

#### Scenario: Preview suite expansion
- **WHEN** an operator previews a suite run
- **THEN** the UI SHALL show estimated jobs, target providers, target keys, target models, capabilities, and budget estimate before starting the run

#### Scenario: Bulk select suite targets
- **WHEN** an operator configures suite targets
- **THEN** the UI SHALL provide filters for provider, vendor, brand, series or family, exact model, capability, invocation mode, key label, status, confidence, tags, and explicit excludes

#### Scenario: Review target candidates
- **WHEN** the suite preview returns target candidates
- **THEN** the UI SHALL show included and excluded rows with selected profile, profile confidence, exclusion reason, estimated cost, estimated media task count, and queue

#### Scenario: Confirm candidate snapshot
- **WHEN** an operator starts a run from preview
- **THEN** the UI SHALL submit the preview snapshot or selector version used for confirmation

### Requirement: Run Operations Page
The console SHALL show active and historical runs with progress, queue state, actions, and run-level detail.

#### Scenario: Monitor active run
- **WHEN** a run is active
- **THEN** the UI SHALL show progress counts and refresh them at a safe polling interval

#### Scenario: Cancel run
- **WHEN** an operator cancels a running run
- **THEN** the UI SHALL request cancellation and show updated job states after the API confirms the action

### Requirement: Result Drill-Down
The console SHALL allow operators to inspect result details, attempts, assertions, usage, cost, errors, stream metrics, and artifacts without exposing secrets.

#### Scenario: Open result detail
- **WHEN** an operator selects a result row
- **THEN** the UI SHALL show normalized request, normalized response, assertion summary, attempts, timings, usage, error class, trace ID, and artifact links

#### Scenario: Preview media artifacts
- **WHEN** a result contains image, audio, or video artifacts
- **THEN** the UI SHALL preview supported media through the safe artifact route and provide a download action without rendering untrusted upstream URLs directly

#### Scenario: Results grouped by run and case
- **WHEN** an operator opens Results from a run or report
- **THEN** the UI SHALL default to run/case-first grouping with case order, severity, provider, model, key, and attempt drill-down

#### Scenario: Show routing evidence
- **WHEN** an operator opens result detail
- **THEN** the UI SHALL show target candidate metadata, profile source, adapter ID, endpoint family, invocation mode, and whether routing came from override, preset, heuristic, or adapter default

#### Scenario: Secret redaction in UI
- **WHEN** result evidence includes redacted fields
- **THEN** the UI SHALL render redaction markers and SHALL not offer plaintext secret reveal controls

### Requirement: Reports And Exports Page
The console SHALL provide report filters, run comparisons, export creation, export history, and artifact downloads.

#### Scenario: Start export
- **WHEN** an operator requests an export
- **THEN** the UI SHALL enqueue the export, show export status, and provide a download action when complete

#### Scenario: Compare runs
- **WHEN** an operator selects two compatible runs
- **THEN** the UI SHALL show changed pass/fail status, latency drift, cost drift, and capability drift

#### Scenario: Export run case report
- **WHEN** an operator exports a run report
- **THEN** the UI SHALL request run/case-first ordering and include profile routing metadata when detail rows are selected
