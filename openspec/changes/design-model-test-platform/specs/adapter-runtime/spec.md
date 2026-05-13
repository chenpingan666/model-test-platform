## ADDED Requirements

### Requirement: Adapter Selection
The system SHALL select adapters by provider protocol type, endpoint capability, model capability, and optional model override rules.

#### Scenario: OpenAI-compatible chat model
- **WHEN** a job targets a chat capability on an OpenAI-compatible provider
- **THEN** the runtime SHALL select the OpenAI-compatible chat adapter and construct a normalized chat request

#### Scenario: Native Gemini model
- **WHEN** a job targets a Gemini-native provider
- **THEN** the runtime SHALL select a Gemini-native adapter and translate normalized content into Gemini request format

#### Scenario: Model override exists
- **WHEN** a model has an adapter override rule
- **THEN** the runtime SHALL apply the override before invoking the provider

### Requirement: Model Call Profile Routing
The system SHALL resolve every executable model call through a deterministic model call profile before adapter invocation.

#### Scenario: Resolve profile from suite override
- **WHEN** a run target includes a suite or run-level profile override
- **THEN** the runtime SHALL use that override before model, provider, heuristic, or adapter defaults

#### Scenario: Resolve profile from provider preset
- **WHEN** no explicit override exists and the model matches a provider preset for the requested capability
- **THEN** the runtime SHALL select the preset profile with adapter ID, endpoint family, invocation mode, request shape, timeout, and artifact policy

#### Scenario: Resolve profile from heuristic
- **WHEN** no preset exists and the model grouping or model name implies a capability route
- **THEN** the runtime SHALL create a heuristic profile and mark its confidence lower than a declared or manual profile

#### Scenario: Persist profile snapshot
- **WHEN** the scheduler creates a job
- **THEN** the job SHALL store the selected profile ID/version or an immutable profile snapshot used for retries and evidence

#### Scenario: Apply profile request defaults
- **WHEN** a persisted profile snapshot contains `request_defaults` or `requestDefaults` metadata
- **THEN** the worker SHALL apply those values as fill-only request defaults before explicit job request overrides are applied

#### Scenario: Missing routable profile
- **WHEN** no profile can route the requested model, capability, and invocation mode
- **THEN** the job SHALL fail before upstream I/O with error class `CAPABILITY_UNSUPPORTED` or `VALIDATION`

#### Scenario: Mixed protocol gateway
- **WHEN** one provider exposes OpenAI-compatible, Gemini-native pass-through, Anthropic-native pass-through, and async media endpoints
- **THEN** profile routing SHALL select the correct adapter per model/capability rather than using provider type alone

### Requirement: Synchronous Invocation
The system SHALL support synchronous invocations for capabilities whose provider responses complete within a bounded HTTP request.

#### Scenario: Sync call succeeds
- **WHEN** an adapter returns a synchronous response
- **THEN** the runtime SHALL normalize output content, usage, latency, response metadata, and assertion input fields

#### Scenario: Sync call times out
- **WHEN** a synchronous invocation exceeds its configured timeout
- **THEN** the runtime SHALL cancel the request and classify the attempt as `TRANSIENT_NETWORK` or `UPSTREAM_5XX` based on available evidence

### Requirement: Streaming Invocation
The system SHALL support streaming invocations and record stream-specific timing and partial output evidence.

#### Scenario: Streaming response succeeds
- **WHEN** a stream emits response events until completion
- **THEN** the runtime SHALL record time to first byte, time to first token, total stream duration, final content, usage if available, and event count

#### Scenario: Stream interrupted
- **WHEN** a stream terminates before a valid completion event
- **THEN** the runtime SHALL classify the attempt as `STREAM_INTERRUPTED` and preserve partial output evidence

### Requirement: Asynchronous Task Invocation
The system SHALL support asynchronous create, poll, and artifact-download lifecycles for media and long-running model tasks.

#### Scenario: Create async task
- **WHEN** an async adapter creates an upstream task
- **THEN** the runtime SHALL store upstream task ID, initial status, provider metadata, and next poll time

#### Scenario: Poll async task succeeds
- **WHEN** a poll operation returns completed status
- **THEN** the runtime SHALL finalize the job and collect provider artifacts according to adapter rules

#### Scenario: Async task exceeds deadline
- **WHEN** a task remains incomplete after its configured deadline
- **THEN** the runtime SHALL classify the result as `ASYNC_TIMEOUT`

### Requirement: Normalized Request And Response Records
The system SHALL normalize adapter input and output into stable internal records while preserving redacted raw evidence through artifacts.

#### Scenario: Store normalized response
- **WHEN** an adapter returns provider-specific JSON
- **THEN** the runtime SHALL store a normalized result and attach the redacted raw response as an artifact reference

#### Scenario: Redaction before evidence storage
- **WHEN** raw request or response evidence contains secrets or authorization headers
- **THEN** the runtime SHALL redact those fields before storing evidence

### Requirement: Adapter Extensibility
The system SHALL allow new built-in adapters to be registered without changing scheduler or result storage behavior.

#### Scenario: Register new adapter
- **WHEN** a developer adds an adapter that implements the required interfaces
- **THEN** the adapter registry SHALL expose it for provider configuration and job dispatch

#### Scenario: Adapter health check
- **WHEN** the system starts
- **THEN** it SHALL validate built-in adapter registrations and fail fast on duplicate adapter IDs
