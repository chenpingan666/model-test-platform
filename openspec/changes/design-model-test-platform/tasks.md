## 1. Project Scaffold And Infrastructure

- [x] 1.1 Create repository scaffold with `server`, `client`, `deploy`, `docs`, and `migrations` directories.
- [x] 1.2 Initialize Go module and add baseline dependencies for HTTP routing, GORM, MySQL, Redis Asynq, config loading, validation, logging, and OpenTelemetry.
- [x] 1.3 Initialize React client with Vite, TypeScript, Ant Design, React Router, Jotai, axios, Vitest, and ESLint.
- [x] 1.4 Add local development configuration for MySQL, Redis, API server, worker process, and frontend proxy.
- [x] 1.5 Add server health endpoints for API liveness, database readiness, Redis readiness, adapter registry health, and build/version metadata.
- [x] 1.6 Add migration runner and first schema migration framework with forward and rollback commands.

## 2. Backend Foundation

- [x] 2.1 Implement server configuration loading for database, Redis, encryption key, object storage, logging, tracing, and worker queues.
- [x] 2.2 Implement structured logging wrapper compatible with slog and zap-style fields.
- [x] 2.3 Implement OpenTelemetry tracing and metrics initialization for HTTP, database, Redis, worker, and outbound provider calls.
- [x] 2.4 Implement request ID middleware, error response format, validation helpers, pagination, filtering, and sorting helpers.
- [x] 2.5 Implement encrypted secret storage utility and redaction helpers for headers, keys, request payloads, responses, logs, traces, and exports.
- [x] 2.6 Implement object storage abstraction with local filesystem backend first and an interface for S3-compatible storage.

## 3. Provider And Key Management

- [x] 3.1 Create MySQL tables and GORM models for providers, provider keys, key checks, key-model availability, and audit logs.
- [x] 3.2 Implement provider CRUD API with validation for protocol type, base URL, timeout, proxy, rate policy, metadata, and status.
- [x] 3.3 Implement API key create/list/update/rotate/disable/delete workflows with encrypted storage and redacted responses.
- [x] 3.4 Implement audit logging for provider and key operations with actor, action, entity, redacted diff, timestamp, and request ID.
- [x] 3.5 Implement key check queue task and API trigger endpoint.
- [x] 3.6 Implement provider/key health state updates and UI-ready health summary API.

## 4. Adapter Runtime

- [x] 4.1 Define adapter interfaces for provider checks, model listing, probing, sync invocation, stream invocation, async task creation, polling, and artifact download.
- [x] 4.2 Implement adapter registry with startup validation for duplicate IDs and unsupported capability mappings.
- [x] 4.3 Implement OpenAI-compatible adapter for `/v1/models`, `/v1/chat/completions` sync, and `/v1/chat/completions` stream.
- [x] 4.4 Implement New API-compatible behavior overrides for common gateway response/error shapes.
- [x] 4.5 Implement Tuzi-compatible key/account check support and Tuzi-specific response normalization hooks.
- [x] 4.6 Add adapter-level unit tests with mocked HTTP servers for success, auth failure, unsupported capability, rate limit, 5xx, timeout, and stream interruption.
- [x] 4.7 Define model call profile schema and routing contract for provider protocol, endpoint family, invocation mode, adapter ID, request shape, timeout, stream support, async poll policy, and artifact policy.
- [x] 4.8 Implement automatic profile resolver with precedence for suite/run override, model override, provider preset, capability heuristic, and adapter default.
- [x] 4.9 Persist immutable profile snapshots on jobs and include adapter/profile metadata in attempt evidence.
- [x] 4.10 Apply profile `request_defaults` / `requestDefaults` during worker request construction without overwriting explicit run request overrides.

## 5. Model Catalog And Capability Matrix

- [x] 5.1 Create MySQL tables and GORM models for models, discovery runs, model capabilities, capability history, and model pricing metadata.
- [x] 5.2 Implement model discovery service that calls adapter model listing and upserts normalized model records.
- [x] 5.3 Implement manual model definition workflow for providers without model-list support.
- [x] 5.4 Implement capability seeding from provider presets and model-name heuristics.
- [x] 5.5 Implement active probe workflow for selected capabilities and keys.
- [x] 5.6 Implement capability matrix API with filters for provider, key, model, capability, source, confidence, and probe status.
- [x] 5.7 Implement discovery history API with added, removed, stale, changed, and failed discovery summaries.
- [ ] 5.8 Add normalized vendor, brand, series/family, modality, and alias metadata for bulk model selection.
- [ ] 5.9 Extend discovery, manual model editing, and capability probes to maintain grouping metadata and profile defaults.
- [ ] 5.10 Add catalog filters for vendor, brand, series, capability, invocation mode, confidence, key availability, and profile routability.

## 6. Test Suites, Cases, Fixtures, And Assertions

- [x] 6.1 Create MySQL tables and GORM models for fixtures, test cases, test case versions, suites, suite versions, assertions, selectors, schedules, and budget policies.
- [x] 6.2 Implement fixture storage for text, URL, image, audio, video, and file fixtures through the artifact storage abstraction.
- [x] 6.3 Implement test case CRUD with capability, request template, fixture references, assertions, timeout, tags, and cost weight.
- [x] 6.4 Implement request template rendering with model, provider, key, fixture, suite, and runtime variables.
- [x] 6.5 Implement deterministic assertion engine for contains, regex, JSON path, JSON schema, usage fields, artifact existence, status code, and error class.
- [x] 6.6 Implement suite CRUD with case selection, target selectors, schedules, concurrency policy, and budget policy.
- [x] 6.7 Implement suite expansion preview API that estimates target jobs, model coverage, media tasks, and approximate cost.
- [ ] 6.8 Extend suite selectors to support provider vendor, brand, series/family, capability, invocation mode, key label, model status, confidence, and explicit include/exclude rules.
- [x] 6.9 Persist suite target candidates with selector snapshot, selected profile, include/exclude status, exclusion reason, estimated queue, estimated media task count, and estimated cost.
- [ ] 6.10 Require run creation to use an approved candidate preview snapshot or an equivalent selector version.
- [x] 6.11 Add capability-specific default `runtime.input` values so media and embedding cases do not inherit a chat-only prompt.
- [x] 6.12 Default image, audio, video, and async media console assertions to artifact existence checks.

## 7. Scheduler And Worker Execution

- [x] 7.1 Create MySQL tables and GORM models for runs, jobs, attempts, result summaries, circuit state, and scheduler locks.
- [x] 7.2 Implement run creation service that expands suites into durable jobs and enqueues Asynq tasks.
- [x] 7.3 Implement Asynq queues for `critical`, `default`, `media`, `poll`, and `export`.
- [x] 7.4 Implement worker handler for synchronous jobs with attempt creation, rate limit checks, adapter invocation, assertion evaluation, and result finalization.
- [x] 7.5 Implement worker handler for streaming jobs with stream metrics, partial output preservation, and stream interruption classification.
- [x] 7.6 Implement retry policy for rate limits, transient network failures, upstream 5xx, and non-retryable configuration/capability/assertion failures.
- [x] 7.7 Implement provider and key-level token bucket or semaphore rate enforcement backed by Redis.
- [x] 7.8 Implement circuit breaker updates for repeated provider 5xx and key authentication failures.
- [x] 7.9 Implement run cancel, pause, resume, and progress aggregation APIs.
- [x] 7.10 Expand runs from target candidate snapshots and preserve candidate/profile linkage on every job.
- [x] 7.11 Update worker dispatch to route sync, stream, and async invocations through the persisted model call profile.

## 8. Async Media And Long-Running Tasks

- [x] 8.1 Implement async task state tables and GORM models for upstream task ID, poll status, next poll time, deadline, and provider metadata.
- [x] 8.2 Extend adapter runtime with async create, poll, and artifact download handlers.
- [x] 8.3 Implement poll queue worker with provider-specific intervals, backoff, deadlines, and terminal-state handling.
- [x] 8.4 Implement artifact collection for image, audio, video, and music results with checksum, MIME type, size, and source URL metadata.
- [x] 8.5 Implement async timeout, upstream failure, artifact download failure, and partial artifact result classification.
- [x] 8.6 Add smoke tests for at least one mocked async media adapter lifecycle.

## 9. Results, Reporting, And Exports

- [x] 9.1 Create MySQL tables and GORM models for results, artifacts, usage records, cost estimates, exports, and aggregate report snapshots.
- [x] 9.2 Implement normalized result storage for passed, failed, error, skipped, canceled, and timed-out outcomes.
- [x] 9.3 Implement usage normalization for token, media, duration, and provider-specific usage details.
- [x] 9.4 Implement cost estimate service using model pricing metadata where available and explicit unavailable states where not available.
- [x] 9.5 Implement result query API with filters for run, provider, key, model, capability, case, status, error class, latency, and time range.
- [x] 9.6 Implement run summary and provider/model/capability comparison APIs.
- [x] 9.7 Implement regression comparison API for newly failing, newly passing, missing, added, latency drift, cost drift, and capability drift groups.
- [x] 9.8 Implement export workers for JSON, CSV, XLSX, and HTML report artifacts with redacted evidence only.
- [ ] 9.9 Add run/case-first result query and export ordering with case order, severity bucket, provider, model, and key as default sort.
- [ ] 9.10 Include target candidate, profile source, adapter ID, endpoint family, and invocation mode in result detail, comparison, and export payloads.

## 10. Management Console

- [x] 10.1 Build the console shell with Navigator-style top navigation, secondary module tabs, Ant Design theme tokens, axios client, request ID handling, and error feedback.
- [x] 10.2 Implement Overview dashboard with provider health, key issues, model coverage, latest runs, pass rate, failure rate, latency, cost, and failure trends.
- [x] 10.3 Implement Providers page with provider CRUD, key management, key health drawer, provider health actions, and audit metadata.
- [x] 10.4 Implement Models page with catalog table, capability matrix, discovery history, probe trigger, and capability evidence drawer.
- [x] 10.5 Implement Test Suites page with case editor, fixture manager, assertion editor, suite editor, budget settings, and suite expansion preview.
- [x] 10.6 Implement Runs page with active run progress, historical run table, cancel/pause/resume actions, job table, and run detail drawer.
- [x] 10.7 Implement Results page with filters, result table, attempt timeline, assertions, usage, cost, stream metrics, error evidence, and artifact preview.
- [x] 10.8 Implement Reports page with run comparison, export creation, export history, and download actions.
- [x] 10.9 Add frontend tests for API clients, critical forms, suite preview, run actions, result detail rendering, and redaction behavior.
- [ ] 10.10 Add bulk model selector UI for provider, vendor, brand, series/family, capability, invocation mode, key label, confidence, and explicit excludes.
- [ ] 10.11 Add suite target candidate preview UI showing included/excluded rows, selected profile, exclusion reason, estimated cost, media task count, and confirmation snapshot.
- [ ] 10.12 Update Results and Reports pages to default to run/case-first grouping and expose profile routing metadata in drill-down drawers.
- [x] 10.13 Add a suite run input modal that lets operators override `runtime.input` while preserving the selected preview snapshot.

## 11. Observability, Security, And Operations

- [ ] 11.1 Add metrics for API latency, job throughput, queue depth, active workers, retries, provider latency, error classes, cost, and artifact operations.
- [ ] 11.2 Add audit APIs and UI surfaces for sensitive operations and export history.
- [ ] 11.3 Add cost guardrail enforcement for suite preview confirmation, run budget pause/stop, and media task concurrency caps.
- [ ] 11.4 Add scheduled maintenance jobs for stale discovery, old artifact retention, abandoned async tasks, and run aggregate repair.
- [ ] 11.5 Add role/permission placeholders for future multi-user deployment even if MVP uses a simple admin mode.
- [x] 11.6 Add production deployment notes for environment variables, MySQL migrations, Redis, object storage, workers, tracing exporters, and backup strategy.

## 12. Verification And Release Readiness

- [ ] 12.1 Add backend unit tests for domain services, adapter mocks, assertion engine, scheduler expansion, retry policy, and redaction.
- [ ] 12.2 Add backend integration tests with MySQL and Redis for provider onboarding, run execution, result recording, and export generation.
- [x] 12.3 Add frontend build and test CI commands.
- [x] 12.4 Run OpenSpec validation before implementation handoff.
- [x] 12.5 Create initial operator documentation for provider setup, key checks, model discovery, suite creation, run monitoring, result interpretation, and export.
- [ ] 12.6 Create first smoke suite covering OpenAI-compatible model list, chat sync, chat stream, unsupported model, invalid key, and rate-limit mock cases.
