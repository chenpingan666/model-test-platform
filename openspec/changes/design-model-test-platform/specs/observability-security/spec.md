## ADDED Requirements

### Requirement: Structured Logging
The system SHALL emit structured logs for API requests, worker jobs, adapter invocations, retries, errors, audits, and exports through a logging wrapper compatible with slog and zap.

#### Scenario: API request log
- **WHEN** an API request completes
- **THEN** the system SHALL log method, route, status, duration, request ID, actor where available, and error summary where applicable

#### Scenario: Worker job log
- **WHEN** a worker starts and finishes a job
- **THEN** the system SHALL log run ID, job ID, attempt number, provider ID, key prefix, model ID, capability, status, duration, and error class where applicable

### Requirement: OpenTelemetry Tracing
The system SHALL create OpenTelemetry traces across HTTP APIs, database operations, Redis Asynq tasks, adapter invocations, and artifact storage.

#### Scenario: Trace provider call
- **WHEN** a worker calls an upstream provider
- **THEN** the trace SHALL include adapter ID, provider ID, model ID, capability, attempt ID, sanitized endpoint, and outcome

#### Scenario: Trace correlation in result
- **WHEN** a job attempt is stored
- **THEN** the attempt record SHALL include the trace ID for later investigation

### Requirement: Metrics
The system SHALL expose operational metrics for API latency, job throughput, queue depth, provider latency, error classes, run outcomes, retries, costs, and artifact operations.

#### Scenario: Queue metrics
- **WHEN** workers are running
- **THEN** metrics SHALL expose queue depth, active workers, completed jobs, failed jobs, retried jobs, and oldest queued task age

#### Scenario: Provider metrics
- **WHEN** provider calls complete
- **THEN** metrics SHALL record latency, status, error class, capability, and provider labels without plaintext keys

### Requirement: Secret Handling
The system SHALL protect API keys and sensitive request material through encryption, redaction, access controls, and safe logging rules.

#### Scenario: Store secret
- **WHEN** a key is saved
- **THEN** the system SHALL encrypt it before persistence and SHALL store only redacted display metadata outside the encrypted field

#### Scenario: Log redaction
- **WHEN** a log or trace is emitted
- **THEN** authorization headers, plaintext keys, and known secret fields SHALL be redacted

#### Scenario: Export redaction
- **WHEN** a report is exported
- **THEN** the export SHALL exclude plaintext keys and include only redacted request/response evidence

### Requirement: Audit Trail
The system SHALL maintain audit records for sensitive configuration changes, run operations, manual overrides, exports, and destructive actions.

#### Scenario: Manual capability override
- **WHEN** an operator manually changes a model capability
- **THEN** the system SHALL record actor, action, entity, previous value summary, new value summary, timestamp, and request ID

#### Scenario: Export created
- **WHEN** an export is requested
- **THEN** the system SHALL record who requested it, filter scope, export type, and resulting artifact ID

### Requirement: Cost And Safety Guardrails
The system SHALL provide guardrails that prevent accidental high-cost or high-volume test execution.

#### Scenario: High-cost suite confirmation
- **WHEN** a suite preview estimates cost above the confirmation threshold
- **THEN** the system SHALL require explicit operator confirmation before creating the run

#### Scenario: Budget stop
- **WHEN** a running suite reaches its configured budget limit
- **THEN** the scheduler SHALL stop or pause remaining jobs according to policy and record the guardrail event

### Requirement: Health Checks
The system SHALL expose health endpoints for API readiness, database connectivity, Redis connectivity, worker liveness, adapter registry validity, and object storage connectivity.

#### Scenario: API readiness
- **WHEN** a readiness probe is requested
- **THEN** the system SHALL report database and Redis readiness and return non-ready if critical dependencies are unavailable

#### Scenario: Adapter registry health
- **WHEN** the system starts
- **THEN** it SHALL validate adapter registrations and expose the registry status through health diagnostics
