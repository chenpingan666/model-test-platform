## Why

The project needs a general-purpose testing platform for a New API-style AI gateway that can validate many bases, keys, models, protocols, and media task types without hard-coding one provider's behavior.

This change turns the current architecture discussion into OpenSpec artifacts so the implementation can proceed incrementally with explicit capability contracts, data ownership, scheduler behavior, and UI expectations.

## What Changes

- Add a standalone model testing platform architecture instead of embedding the first version directly into the gateway.
- Add a Go backend design using GORM, MySQL, Redis Asynq, structured logging through slog/zap, and OpenTelemetry.
- Add provider and key management for multiple `base_url` values, multiple keys per provider, encrypted secrets, balance checks, permission checks, and health state.
- Add model discovery and capability probing across OpenAI-compatible, New API-compatible, Tuzi, Gemini, Anthropic, and async media-style APIs.
- Add a capability-oriented adapter layer for synchronous calls, streaming calls, and asynchronous task lifecycle calls.
- Add test suite, test case, assertion, and fixture management for chat, stream, vision, tools, JSON, embedding, image, audio, video, music, and negative cases.
- Add a scheduler and worker execution model with provider/key/model-level rate limits, retry policy, circuit breaking, and long-running task polling.
- Add detailed result recording, artifact storage, reporting, comparison, and export.
- Add an Ant Design React management console inspired by the existing `navigator` project style.
- Add observability, audit, safety, and cost-control requirements for running potentially expensive tests.

## Capabilities

### New Capabilities

- `provider-key-management`: Manage providers, gateway bases, API keys, encryption, balance checks, health state, and key-to-model availability.
- `model-catalog-capabilities`: Discover models and maintain a verified model capability matrix with confidence and probe evidence.
- `adapter-runtime`: Normalize provider protocols and model capability calls through extensible adapters for sync, streaming, and async tasks.
- `test-suite-management`: Define reusable test suites, cases, fixtures, assertions, selectors, and coverage profiles.
- `run-scheduler-execution`: Expand suites into jobs, schedule execution, enforce concurrency/rate limits, retry safely, and poll async tasks.
- `result-reporting-export`: Persist test evidence, classify errors, compute summaries, compare regressions, and export reports.
- `management-console`: Provide the React/Ant Design control plane for configuration, catalog review, run operations, result drill-down, and exports.
- `observability-security`: Provide logging, tracing, metrics, audit trails, secret handling, request redaction, cost guardrails, and operational health checks.

### Modified Capabilities

- None. This is a new OpenSpec project with no existing product specs.

## Impact

- Creates OpenSpec design and requirement artifacts for the standalone `model-test-platform` project.
- Establishes a backend stack target: Go, GORM, MySQL, Redis Asynq, slog/zap, OpenTelemetry, and object storage for large artifacts.
- Establishes a frontend stack target: Vite, React, TypeScript, Ant Design, Jotai, axios, and `navigator`-style internal console layout.
- Introduces future external integrations with New API-compatible gateways, Tuzi API, OpenAI-compatible endpoints, Gemini native APIs, Anthropic native APIs, and media task APIs.
- Introduces operational concerns around API key security, quota use, cost limits, concurrency, retries, evidence retention, and exportable test records.
