## Context

The target system is a standalone model testing platform for a New API-style AI gateway. It must handle many provider bases, many keys, heterogeneous model protocols, synchronous text calls, streaming calls, asynchronous media tasks, and detailed evidence retention.

The current workspace is empty, so this design establishes the initial architecture rather than modifying an existing codebase. The frontend style should follow the nearby `navigator` project: Vite, React, TypeScript, Ant Design, Jotai, axios, a compact internal-console layout, high-density tables, drill-down drawers, and operational dashboards.

The backend target stack is Go with GORM, MySQL, Redis Asynq, slog/zap-compatible structured logging, and OpenTelemetry. Provider integrations include OpenAI-compatible/New API gateways, Tuzi-style multi-protocol APIs, Gemini native APIs, Anthropic native APIs, and async media/task APIs.

## Goals / Non-Goals

**Goals:**

- Provide a standalone control plane for providers, bases, keys, models, capabilities, suites, runs, results, reports, and exports.
- Use provider/key/model/capability abstractions so the same test system can run against New API, Tuzi, OpenAI-compatible, Gemini, Anthropic, and media task endpoints.
- Support both synchronous and asynchronous execution, including streaming measurements and long-running task polling.
- Record repeatable evidence for every test attempt, including request/response summaries, redacted raw payload references, usage, cost estimates, latency, TTFB, artifacts, and classified errors.
- Use MySQL as the system of record, Redis Asynq as the job queue, object storage for large payloads/artifacts, and OpenTelemetry for traces and metrics.
- Build the first implementation as a modular monolith with separately runnable API and worker processes, while preserving boundaries for later distributed execution.

**Non-Goals:**

- Do not replace the New API gateway or become a model gateway itself in the first version.
- Do not expose raw API keys to the browser or store plaintext keys in the database.
- Do not implement third-party untrusted adapter plugins in-process for the first version.
- Do not attempt semantic benchmark scoring for every model in the first version; deterministic protocol/capability assertions come first.
- Do not run high-cost media tests automatically without explicit budget and concurrency guardrails.

## Decisions

### Decision: Build A Standalone Platform First

The platform will run outside the gateway and call configured bases through provider adapters.

Rationale: this keeps testing, retries, cost controls, and result storage isolated from production traffic. It also allows the same system to test multiple gateways and direct provider APIs.

Alternatives considered:

- Embed directly in New API: tighter integration but couples experiments to gateway availability and schema.
- Use scripts only: faster initially but poor at multi-key management, evidence retention, scheduling, and UI workflows.

### Decision: Use A Modular Go Monolith With API And Worker Modes

One Go repository will contain domain modules and can start as `api`, `worker`, or `scheduler` mode.

Core packages:

- `internal/config`: environment, secrets, provider defaults.
- `internal/httpapi`: REST routes, middleware, validation.
- `internal/domain/providers`: provider and key management.
- `internal/domain/catalog`: model discovery and capability registry.
- `internal/domain/adapters`: adapter interfaces and registry.
- `internal/domain/suites`: test suites, cases, fixtures, assertions.
- `internal/domain/runs`: run and job lifecycle.
- `internal/domain/results`: attempts, results, artifacts, summaries.
- `internal/workers`: Asynq handlers, rate limiters, pollers.
- `internal/observability`: logging, tracing, metrics, audit.

Rationale: it is fast to build and deploy, but the API/worker boundary can later move into separate services.

Alternatives considered:

- Microservices from day one: cleaner scaling but much more operational overhead.
- Temporal-first workflow service: excellent for complex workflows but heavy before the exact workload is proven.

### Decision: MySQL + GORM For Persistence

MySQL stores providers, keys, model catalog, capabilities, suites, runs, jobs, attempts, results, exports, audit logs, and aggregate snapshots. GORM handles schema models and transaction boundaries.

Rationale: MySQL aligns with the referenced `navigator` ecosystem and common New API deployments. GORM speeds initial delivery and still supports explicit SQL for critical reports if needed.

Alternatives considered:

- PostgreSQL/River: elegant queue persistence, but the requested stack prefers MySQL and Redis Asynq.
- sqlc only: stronger compile-time SQL guarantees, but slower for the initial broad schema.

### Decision: Redis Asynq For Job Execution

Asynq manages queued test jobs, retries, delayed tasks, async polling, and worker concurrency. MySQL remains the source of truth; Asynq carries job references and execution metadata.

Queue names:

- `critical`: manual smoke tests and key checks.
- `default`: normal model capability tests.
- `media`: image, audio, video, music, and long-running tasks.
- `poll`: async task polling and artifact collection.
- `export`: report/export generation.

Rationale: Asynq is a mature Go queue, Redis is operationally simple, and task-level retries fit provider call execution.

Alternatives considered:

- In-process goroutines: simple but not durable.
- NATS/Temporal: stronger distributed workflows but heavier for MVP.

### Decision: Capability-Oriented Adapter Runtime

Adapters are selected by protocol and capability, not by model name alone.

Interfaces:

```go
type ProviderAdapter interface {
    Kind() string
    CheckKey(ctx context.Context, req KeyCheckRequest) (KeyCheckResult, error)
    ListModels(ctx context.Context, req ListModelsRequest) (ListModelsResult, error)
    Probe(ctx context.Context, req ProbeRequest) (ProbeResult, error)
}

type SyncInvoker interface {
    Invoke(ctx context.Context, req InvokeRequest) (InvokeResult, error)
}

type StreamInvoker interface {
    InvokeStream(ctx context.Context, req InvokeRequest, events StreamEventSink) (InvokeResult, error)
}

type AsyncTaskInvoker interface {
    CreateTask(ctx context.Context, req InvokeRequest) (TaskCreateResult, error)
    PollTask(ctx context.Context, req TaskPollRequest) (TaskPollResult, error)
    DownloadArtifacts(ctx context.Context, req ArtifactRequest) ([]ArtifactResult, error)
}
```

Built-in adapter families:

- `openai-compatible`: `/v1/models`, `/v1/chat/completions`, `/v1/embeddings`, `/v1/images/*`, `/v1/audio/*`, `/v1/responses` where available.
- `newapi-compatible`: OpenAI-compatible calls plus New API-specific gateway behaviors and response wrapping.
- `tuzi-compatible`: Tuzi account/key endpoints, OpenAI-compatible endpoints, Google/Anthropic pass-through, and async media task formats.
- `gemini-native`: `generateContent`, streaming generation, media inputs.
- `anthropic-native`: Messages API and streaming events.
- `async-media`: task create/poll/download patterns for video, music, image task providers.

Rationale: capability-based dispatch prevents a giant provider switch and makes model-specific quirks data-driven.

Alternatives considered:

- One generic HTTP template runner: flexible, but hard to normalize streaming, usage, errors, and async task state.
- One adapter per model: accurate but too much duplication.

### Decision: Route Model Calls Through Profiles

Every executable target resolves a `model_call_profile` before adapter dispatch. A profile is a data record that binds provider protocol, base URL, key scope, model external ID, normalized capability, endpoint family, invocation mode, request shape, timeout, stream setting, async poll policy, artifact policy, rate policy hints, and adapter override rules.

Profile sources, in precedence order:

1. Explicit suite/run override.
2. Model-level override maintained in the catalog.
3. Provider family preset.
4. Capability heuristic from model name or endpoint family.
5. Adapter default for provider protocol and capability.

The scheduler persists the selected `profile_id` or immutable profile snapshot on each job so retries, exports, and historical comparisons can explain why a model was called through a specific endpoint.

Rationale: New API-style gateways can expose the same external model ID through different call paths, such as chat completions, responses, native Gemini pass-through, Anthropic pass-through, or async media task APIs. Profiles keep automatic routing deterministic and auditable while allowing operator overrides.

Alternatives considered:

- Select adapter only from provider type: simple but fails when one provider exposes mixed protocols.
- Put routing logic inside each test case: flexible but duplicates operational policy across suites.
- Infer endpoint on every attempt without persistence: convenient but makes result forensics and regression comparison weak.

### Decision: Use Model Discovery Plus Active Probes

`/v1/models` output is treated as a catalog seed, not a capability source of truth. Model capabilities come from provider presets, naming heuristics, key permissions, and real probe tests.

Capability confidence values:

- `declared`: provider or docs say the capability exists.
- `heuristic`: inferred from model name/family.
- `probed`: verified by a successful probe.
- `failed`: probe shows unsupported or unavailable.
- `manual`: operator override.

Rationale: gateways often list models without exact per-key permissions or per-model capability metadata.

### Decision: Expand Suites Through Target Candidates

Suite execution uses a two-stage target process:

1. `suite_target_candidates` are resolved from provider, key, brand, series/family, model, capability, tag, status, cost, and availability selectors.
2. Candidates are validated against case capability requirements, key-model availability, budget guardrails, profile routability, and operator include/exclude rules before jobs are created.

Candidates are first-class preview objects with exclusion reasons, estimated queue, estimated media task count, estimated cost, selected profile, and confidence. A run may be created only from a preview snapshot or an equivalent selector version so that the UI preview and actual job expansion cannot silently diverge.

Rationale: operators need bulk selection by vendor/brand/family/capability without manually enumerating every model. Candidate preview also prevents expensive or unsupported model calls from being hidden until worker execution.

### Decision: Support Bulk Model Selection By Vendor, Brand, Series, And Capability

The model catalog stores normalized grouping metadata:

- `provider_vendor`: organization or upstream provider, such as OpenAI, Google, Anthropic, Tuzi, or gateway-local.
- `brand`: commercial model brand, such as GPT, Gemini, Claude, DALL-E, Imagen, Kling, Suno, or custom gateway brand.
- `series`: model family or generation, such as GPT-4.1, Claude Sonnet, Gemini 2.5, or provider-specific media series.
- `capability`: normalized execution capability, such as chat, stream, vision, embeddings, image generation, video generation, music generation, speech, or rerank.

Selectors may combine these dimensions with explicit model IDs, tags, key labels, status, and confidence thresholds. Explicit excludes always win over broad includes.

Rationale: large gateways commonly contain hundreds of models where the operational question is "run all Claude Sonnet chat models with streaming" or "test every image generation model on this provider", not "pick one row at a time".

### Decision: Prioritize Results By Run And Case

Result APIs and UI views default to run/case-first grouping. The primary reading path is:

1. Run summary.
2. Case outcome within the run.
3. Candidate/model/provider/key attempts for that case.
4. Attempt evidence and artifacts.

Flat model/provider views remain available for catalog and provider analysis, but result pages, report exports, and regression comparison prioritize "what happened in this run for this test case" before provider-centric grouping.

Rationale: operators usually debug a suite by asking which cases failed in a run, then drilling into the affected targets. This ordering keeps retries, target expansion, and per-case evidence understandable.

### Decision: Separate Jobs, Attempts, Results, And Artifacts

A run expands into jobs. Each job may have multiple attempts. Attempts create results and artifacts.

State ownership:

- `runs`: aggregate lifecycle and user intent.
- `jobs`: one model/key/case execution target.
- `attempts`: each try with request metadata and retry lineage.
- `results`: final normalized test outcome.
- `artifacts`: redacted raw payloads, generated images/audio/video, exported reports.

Rationale: this preserves evidence without confusing retried transient errors with final test results.

### Decision: Normalize Error Classes

The runtime classifies failures before storing them:

- `CONFIG_AUTH`
- `MODEL_UNAVAILABLE`
- `CAPABILITY_UNSUPPORTED`
- `VALIDATION`
- `RATE_LIMIT`
- `QUOTA_EXHAUSTED`
- `TRANSIENT_NETWORK`
- `UPSTREAM_5XX`
- `STREAM_INTERRUPTED`
- `ASYNC_TIMEOUT`
- `ASSERTION_FAILED`
- `ARTIFACT_DOWNLOAD_FAILED`
- `UNKNOWN`

Rationale: operators need to distinguish configuration failures, true model unsupported cases, temporary upstream problems, and failed assertions.

### Decision: Frontend Uses Navigator-Style Ant Design Console

The UI uses:

- Top navigation shell, admin-style secondary tabs, and white content panels.
- Tables for providers, keys, models, suites, runs, results, and exports.
- Drawers for details, raw evidence, attempts, and artifact preview.
- Statistic cards, progress bars, tags, and trend strips for dashboards.
- Modal forms for creation and editing, with draft preservation for complex forms.

Rationale: the domain is operational and data-heavy, so a restrained internal console is better than a marketing-style interface.

## Data Model

Primary tables:

- `providers`: provider identity, type, base URL, proxy, timeout, status, rate policy, metadata.
- `provider_keys`: encrypted key material, key prefix/suffix, owner, status, provider binding, labels.
- `key_checks`: balance, quota, permission summary, last check status, raw evidence artifact.
- `models`: provider model IDs, display name, owner, discovered source, status.
- `model_capabilities`: capability, source, confidence, probe status, details JSON.
- `model_groupings`: vendor, brand, series/family, modality, tags, normalized aliases.
- `model_call_profiles`: provider protocol, endpoint family, invocation mode, normalized capability, adapter ID, request shape, timeout, streaming, async poll policy, artifact policy, override source.
- `test_cases`: capability, request template, fixture references, assertions, timeout, cost weight, tags.
- `test_suites`: suite metadata, selectors, schedule, concurrency policy, budget policy.
- `suite_target_candidates`: preview/run expansion candidates, selector snapshot, include/exclude reason, selected profile, cost estimate, confidence.
- `runs`: suite run metadata, status, totals, initiated by, started/finished timestamps.
- `jobs`: run target tuple, status, priority, queue, idempotency key, attempt count.
- `attempts`: request metadata, response metadata, timing, retry reason, trace ID.
- `results`: pass/fail/error status, usage, cost, assertion summary, error class, artifact links.
- `artifacts`: object storage URI, kind, MIME type, size, checksum, redaction state.
- `exports`: export type, filter, status, file artifact, requester.
- `audit_logs`: operator action, actor, entity, diff summary, request ID.

Key indexes:

- `(provider_id, external_id)` on `models`.
- `(provider_id, status)` on `provider_keys`.
- `(provider_id, brand, series)` on `model_groupings`.
- `(provider_id, model_id, capability, invocation_mode)` on `model_call_profiles`.
- `(suite_id, selector_hash, status)` on `suite_target_candidates`.
- `(run_id, status, priority)` on `jobs`.
- `(job_id, attempt_no)` on `attempts`.
- `(run_id, test_case_id, status)` on `results`.
- `(provider_id, model_id, capability, created_at)` on `results`.
- `(error_class, created_at)` on `results`.

## Execution Flow

### Provider And Key Onboarding

1. Operator creates provider with protocol type, base URL, timeout, proxy, and rate policy.
2. Operator adds one or more API keys.
3. API encrypts keys before storing.
4. A `critical` queue job runs key check.
5. Adapter checks account/key metadata where supported, otherwise performs safe low-cost probes.
6. Provider/key health is updated with evidence.

### Model Discovery

1. Operator or schedule triggers model discovery.
2. Adapter calls list-model endpoint where available.
3. Catalog service upserts models.
4. Capability registry seeds capabilities from presets and heuristics.
5. Optional probes verify selected capabilities.

### Suite Execution

1. Operator selects a suite and target selector.
2. Scheduler resolves target candidates by provider, key, vendor, brand, series, model, capability, tag, and availability filters.
3. Scheduler validates each candidate against case requirements, key-model access, budget policy, profile routability, and explicit excludes.
4. Scheduler persists a preview snapshot with selected call profile, estimated queue, estimated cost, and exclusion reasons.
5. Run creation expands the approved candidate snapshot into jobs by provider, key, model, capability, profile, and case.
6. Scheduler writes jobs to MySQL and enqueues Asynq tasks.
7. Worker claims a task, checks rate/budget/circuit state, creates an attempt, and invokes the adapter through the persisted profile.
8. Worker stores result evidence, artifacts, usage, cost, error class, and status.
9. Aggregator updates run totals and report snapshots.

### Profile Routing

1. Job preflight loads the immutable target tuple and profile snapshot.
2. Runtime verifies the model/key/capability is still allowed unless the run was configured for strict preview replay.
3. Adapter registry selects the adapter by profile adapter ID, provider protocol, endpoint family, capability, and invocation mode.
4. Request renderer builds a provider-neutral input from the case template and fixtures.
5. Adapter translator converts the input to provider-specific HTTP request shape.
6. The selected sync, stream, or async invoker executes the call and returns normalized output.

Routing failures before upstream I/O are classified as `VALIDATION` or `CAPABILITY_UNSUPPORTED`; upstream routing failures are classified from provider evidence.

### Async Media Execution

1. Worker creates upstream task and records upstream task ID.
2. Worker enqueues poll task with provider-specific delay.
3. Poll worker checks task state until success, failed, canceled, or deadline exceeded.
4. On success, artifact worker downloads or references media artifacts.
5. Result is finalized with duration, artifact evidence, and cost estimate.

## API Shape

REST endpoints are grouped under `/api`:

- `/api/providers`
- `/api/providers/:id/keys`
- `/api/providers/:id/check`
- `/api/models`
- `/api/models/:id/capabilities`
- `/api/models/groupings`
- `/api/models/call-profiles`
- `/api/discovery/runs`
- `/api/test-cases`
- `/api/test-suites`
- `/api/test-suites/:id/target-preview`
- `/api/runs`
- `/api/runs/:id/jobs`
- `/api/results`
- `/api/results/:id`
- `/api/exports`
- `/api/health`

Long-running UI updates can use polling first. Server-sent events can be added later for live run progress if polling becomes too noisy.

## Observability And Security

- Every API request receives a request ID.
- Every job attempt receives a trace ID and includes provider, model, key prefix, capability, case ID, run ID, job ID, and attempt number.
- Logs are structured and emitted through a small wrapper compatible with slog and zap.
- OpenTelemetry traces wrap HTTP API calls, Asynq handlers, adapter invocations, DB operations, Redis operations, and artifact storage.
- API keys are encrypted at rest and redacted from logs, traces, payload previews, and exports.
- Request/response evidence is stored through a redaction pipeline before persistence.
- Budget policies can stop or pause runs before high-cost tests exceed configured limits.

## Migration Plan

The detailed follow-on implementation plan is decomposed in `deep-architecture.md`, with parallel tracks for run control, async media, results/reporting/export, observability, audit, and guardrails.

1. Create the project scaffold with separate `server` and `client` directories.
2. Implement configuration, database connection, migrations, and health checks.
3. Implement provider/key CRUD and encryption.
4. Implement model catalog and OpenAI-compatible discovery.
5. Implement adapter interfaces and first OpenAI-compatible chat sync/stream invokers.
6. Implement Asynq scheduler and worker for synchronous jobs.
7. Implement results, attempts, artifacts, summaries, and run dashboard.
8. Add Tuzi-specific key checks, async media task lifecycle, and report export.
9. Add Gemini and Anthropic native adapters.
10. Add advanced observability, budget controls, and scheduled regression runs.

Rollback strategy for early phases is data-preserving: disable workers, stop schedulers, and leave provider/key/results tables intact. For schema migrations, use forward-only migrations with explicit down scripts while the schema is still in pre-production.

## Risks / Trade-offs

- Provider docs and real behavior diverge → Store capability source/confidence and rely on probes as truth.
- Automatic routing can choose the wrong endpoint for gateway-specific aliases → Persist profile snapshots and expose operator overrides with probe-backed confidence.
- Broad model selectors can create too many jobs → Candidate previews must show counts, budget, media task volume, and exclusion reasons before run creation.
- Brand/series normalization can be subjective → Keep raw model IDs and aliases, allow manual grouping overrides, and preserve grouping history.
- Result pages can become hard to scan for large suites → Default to run/case grouping and defer provider/model comparison to secondary views.
- Expensive media tests can burn quota → Require suite-level budgets, manual confirmation, and media queue concurrency limits.
- Streaming behavior is hard to normalize → Store stream event metrics separately and preserve partial output evidence.
- GORM can hide inefficient queries → Add report-specific indexes and use raw SQL for heavy aggregate reports when needed.
- Asynq task payloads can drift from DB state → Store only IDs and small immutable execution hints in queue payloads.
- Secrets can leak through evidence → Redact before storage and never expose raw keys after creation.
- Async task polling can overwhelm upstreams → Use provider-specific poll intervals, backoff, and deadlines.
- One process can become too large → Keep API, worker, adapter, and domain package boundaries strict so services can split later.

## Open Questions

- Which identity/auth model should the management console use in the first implementation: local admin users, existing SSO, or simple single-operator mode?
- Which object storage target should be default: local filesystem, S3-compatible storage, or both?
- Should model pricing be manually configured first, imported from New API, or inferred from gateway usage fields?
- Which Tuzi endpoints are required in the first media phase: image only, video only, music only, or all async categories?
- Should scheduled regression runs be enabled in MVP or deferred until manual run workflows are stable?
