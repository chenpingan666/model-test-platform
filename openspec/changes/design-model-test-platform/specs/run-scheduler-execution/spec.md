## ADDED Requirements

### Requirement: Run Creation
The system SHALL create runs from suites and selectors, then expand them into durable jobs before execution.

#### Scenario: Manual run creation
- **WHEN** an operator starts a suite run
- **THEN** the system SHALL create a run, expand matching jobs, persist them, and enqueue executable tasks

#### Scenario: Empty target set
- **WHEN** a suite selector matches no provider, key, model, capability, or test case targets
- **THEN** the system SHALL reject run creation with a clear validation result

### Requirement: Job Lifecycle
The system SHALL track each job through pending, queued, running, retrying, polling, passed, failed, skipped, canceled, and timed-out states.

#### Scenario: Job passes
- **WHEN** a worker completes a job with passing assertions
- **THEN** the job SHALL be marked passed and the run aggregate SHALL be updated

#### Scenario: Job skipped by policy
- **WHEN** a budget, disabled provider, disabled key, or unavailable capability prevents execution
- **THEN** the job SHALL be marked skipped with a policy reason

#### Scenario: Run canceled
- **WHEN** an operator cancels a run
- **THEN** queued jobs SHALL be canceled and running jobs SHALL be allowed to finish or cancel according to adapter support

### Requirement: Rate Limit Enforcement
The scheduler and workers SHALL enforce provider, key, capability, and media concurrency limits before invoking upstream APIs.

#### Scenario: Key concurrency limit reached
- **WHEN** a key has reached its active concurrency limit
- **THEN** additional jobs for that key SHALL wait or be requeued without invoking upstream APIs

#### Scenario: Media queue limit reached
- **WHEN** media task concurrency is exhausted
- **THEN** media jobs SHALL remain queued until capacity is available

### Requirement: Retry Policy
The system SHALL retry only retryable failures according to classified error type, retry count, backoff, jitter, and provider retry hints.

#### Scenario: Rate limit retry
- **WHEN** an upstream call fails with a retryable rate-limit response
- **THEN** the worker SHALL respect retry hints where available and retry within configured bounds

#### Scenario: Unsupported capability no retry
- **WHEN** a job fails with `CAPABILITY_UNSUPPORTED`
- **THEN** the worker SHALL not retry the job and SHALL update capability evidence where applicable

#### Scenario: Partial stream no retry
- **WHEN** a stream is interrupted after content has been received
- **THEN** the worker SHALL record partial output and SHALL not automatically retry unless the suite policy explicitly allows it

### Requirement: Circuit Breaking
The system SHALL temporarily reduce or stop job execution for a provider or key after repeated upstream or authentication failures.

#### Scenario: Provider repeated 5xx
- **WHEN** a provider returns repeated retryable upstream errors beyond threshold
- **THEN** the system SHALL open a provider circuit and delay new jobs for that provider

#### Scenario: Key repeated auth failures
- **WHEN** a key returns repeated authentication failures
- **THEN** the system SHALL mark the key unhealthy and stop scheduling new jobs for it

### Requirement: Async Polling
The system SHALL schedule and execute async task polling with provider-specific intervals, backoff, and deadlines.

#### Scenario: Poll task requeued
- **WHEN** an upstream async task is still processing
- **THEN** the poll worker SHALL schedule the next poll at the computed next poll time

#### Scenario: Poll task failed upstream
- **WHEN** an upstream async task reaches failed status
- **THEN** the job SHALL be finalized as failed with upstream error evidence

### Requirement: Progress Aggregation
The system SHALL maintain run-level counts and progress suitable for dashboard polling.

#### Scenario: Fetch run progress
- **WHEN** the UI requests run progress
- **THEN** the API SHALL return total, queued, running, polling, passed, failed, skipped, canceled, and timed-out counts

#### Scenario: Progress updates after job completion
- **WHEN** a job reaches a terminal state
- **THEN** the run aggregate SHALL be updated transactionally with the job result
