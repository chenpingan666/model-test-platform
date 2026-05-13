## ADDED Requirements

### Requirement: Test Case Definition
The system SHALL allow operators to define reusable test cases with capability, request template, fixture references, assertions, timeout, tags, and cost weight.

#### Scenario: Create test case
- **WHEN** an operator creates a valid test case
- **THEN** the system SHALL persist it and make it selectable by compatible suites

#### Scenario: Reject invalid assertion
- **WHEN** an operator submits a test case with invalid assertion syntax
- **THEN** the system SHALL reject the test case with validation details

### Requirement: Request Templates
The system SHALL support parameterized request templates that can render provider-neutral test inputs for adapters.

#### Scenario: Render chat template
- **WHEN** a chat test case is scheduled for a specific model
- **THEN** the system SHALL render the template with model, capability, fixture, and runtime variables

#### Scenario: Use capability-specific runtime input
- **WHEN** an operator starts a suite run without overriding `runtime.input`
- **THEN** the worker SHALL use a capability-specific default input rather than a chat-only prompt for media, embedding, or async cases

#### Scenario: Override runtime input at run start
- **WHEN** an operator starts a suite run from the console
- **THEN** the console SHALL allow overriding `runtime.input` for that run while preserving the selected preview snapshot ID

#### Scenario: Missing template variable
- **WHEN** a required template variable is not available
- **THEN** the job SHALL fail with error class `VALIDATION` before making an upstream request

### Requirement: Fixtures
The system SHALL manage reusable text, image, audio, video, file, and URL fixtures for tests.

#### Scenario: Use image fixture
- **WHEN** a vision or image-edit test references an image fixture
- **THEN** the runtime SHALL provide the fixture in the format required by the selected adapter

#### Scenario: Fixture unavailable
- **WHEN** a test fixture cannot be loaded
- **THEN** the job SHALL fail with error class `VALIDATION` and record the fixture ID

### Requirement: Assertions
The system SHALL evaluate deterministic assertions over normalized responses, usage, metadata, artifacts, and error classes.

#### Scenario: Content contains assertion
- **WHEN** a response content contains the expected value
- **THEN** the assertion SHALL pass and be included in the result summary

#### Scenario: JSON schema assertion
- **WHEN** a response is expected to match a JSON schema
- **THEN** the assertion engine SHALL validate the normalized output against that schema

#### Scenario: Assertion fails
- **WHEN** one or more assertions fail
- **THEN** the result SHALL be marked failed with error class `ASSERTION_FAILED`

#### Scenario: Media artifact assertion default
- **WHEN** an operator creates an image, audio, video, or async media test case in the console
- **THEN** the default assertion SHALL validate that a matching artifact exists instead of only checking HTTP status

### Requirement: Test Suite Definition
The system SHALL allow operators to define suites that select test cases and target providers, keys, models, capabilities, tags, and budgets.

#### Scenario: Create smoke suite
- **WHEN** an operator creates a suite with a small set of low-cost cases
- **THEN** the suite SHALL be runnable manually against selected providers and models

#### Scenario: Suite selector expands targets
- **WHEN** a suite is run with provider and capability selectors
- **THEN** the scheduler SHALL expand the suite into jobs matching selected keys, models, capabilities, and cases

### Requirement: Bulk Target Selectors
The system SHALL allow suite target selectors to choose models in bulk by provider, upstream vendor, brand, series or family, capability, invocation mode, model status, confidence, key labels, tags, and explicit include/exclude rules.

#### Scenario: Select models by brand and capability
- **WHEN** an operator selects brand `Claude`, series `Sonnet`, and capability `chat`
- **THEN** the suite preview SHALL include matching chat-capable Claude Sonnet models across selected providers and keys

#### Scenario: Select media models by capability
- **WHEN** an operator selects capability `video_generation` with async invocation mode
- **THEN** the suite preview SHALL include only candidates with routable async task profiles for video generation

#### Scenario: Explicit exclude wins
- **WHEN** a broad selector includes a model but an explicit exclude also references that model
- **THEN** the target candidate SHALL be excluded and SHALL record exclusion reason `explicit_exclude`

#### Scenario: Disabled target excluded
- **WHEN** a selector matches a disabled provider, key, or model
- **THEN** the candidate SHALL be excluded unless the run request includes an explicit administrative override

### Requirement: Suite Target Candidates
The system SHALL generate previewable suite target candidates before durable jobs are created.

#### Scenario: Preview target candidates
- **WHEN** an operator previews a suite run
- **THEN** the system SHALL return included and excluded candidate rows with provider, key, model, capability, test case, selected profile, estimated queue, estimated media task count, estimated cost, confidence, and exclusion reason

#### Scenario: Candidate missing profile
- **WHEN** a model and case match the selector but no call profile can route the requested capability
- **THEN** the candidate SHALL be excluded with reason `missing_profile`

#### Scenario: Candidate blocked by budget
- **WHEN** the estimated candidate cost exceeds suite or run budget policy
- **THEN** the preview SHALL mark the candidate or run as budget blocked before run creation

#### Scenario: Create run from candidate snapshot
- **WHEN** an operator starts a run from a preview
- **THEN** the scheduler SHALL create jobs from the approved candidate snapshot or an equivalent selector version

#### Scenario: Preview and run diverge
- **WHEN** the selector, catalog, profile, or budget version changes after preview
- **THEN** run creation SHALL require a refreshed preview or SHALL record the exact snapshot used for expansion

### Requirement: Suite Versioning
The system SHALL retain enough suite and case version metadata to interpret historical results after cases are edited.

#### Scenario: Edit test case after run
- **WHEN** an operator edits a test case after previous runs exist
- **THEN** historical results SHALL continue referencing the case version that was executed

#### Scenario: Compare runs with changed suite
- **WHEN** an operator compares two runs from different suite versions
- **THEN** the report SHALL indicate suite or case version differences
