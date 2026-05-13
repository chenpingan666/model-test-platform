## Purpose

This document decomposes the remaining implementation into deeper architecture tracks after the synchronous, streaming, retry, rate-limit, circuit, usage, and cost foundations are in place.

The goal is to make the next build phases parallelizable without losing consistency across run lifecycle, async media execution, result reporting, exports, observability, audit, and guardrails.

## Track 0: Model Call Profiles, Target Candidates, And Result Priority

### Current State

- Adapter dispatch already considers provider protocol, endpoint capability, model capability, and optional override rules.
- Suite selectors already target providers, keys, models, capabilities, tags, schedules, concurrency policy, and budget policy.
- Result queries already filter by run, provider, key, model, capability, case, status, error class, latency, and time range.
- The missing design layer is the explicit contract for automatic profile routing, previewable suite target candidates, bulk selection by vendor/brand/series/capability, and result browsing that starts with run/case.

### Target Ownership

- `internal/domain/catalog` owns model grouping metadata, aliases, capability confidence, and model-level profile defaults.
- `internal/domain/routing` owns model call profile resolution and immutable profile snapshots.
- `internal/domain/suites` owns selector parsing and target candidate preview generation.
- `internal/domain/runs` owns converting an approved target candidate snapshot into durable jobs.
- `internal/domain/results` owns run/case-first query shapes and comparison match keys.

### Model Call Profile Contract

A model call profile is the normalized execution route for one model/capability pair. It should include:

- `profile_id`
- `provider_id`
- `model_id`
- `capability`
- `provider_protocol`
- `endpoint_family`
- `invocation_mode`: `sync`, `stream`, `async_task`
- `adapter_id`
- `request_shape`
- `supports_stream`
- `timeout_millis`
- `async_poll_policy`
- `artifact_policy`
- `rate_policy_hint`
- `routing_source`: `suite_override`, `model_override`, `provider_preset`, `heuristic`, `adapter_default`
- `confidence`
- `metadata`

Resolution precedence:

1. Suite or run override.
2. Model override.
3. Provider preset.
4. Brand/series/capability heuristic.
5. Adapter default.

Jobs should store either `profile_id` plus `profile_version` or a compact JSON profile snapshot. Result detail and export rows should expose the profile source and adapter ID so operators can audit automatic routing.

### Target Candidate Contract

Candidate generation is separate from job creation. A candidate is a preview row for a model/key/capability/case target before the run is committed.

Candidate fields:

- selector snapshot and selector hash
- provider, provider key, model, capability, test case
- vendor, brand, series, tags
- selected profile and profile confidence
- availability state
- estimated queue
- estimated cost and cost confidence
- estimated media task count
- include/exclude status
- exclusion reason: unsupported capability, key unavailable, missing profile, budget blocked, disabled provider/key/model, explicit exclude, case mismatch

Candidate generation rules:

1. Resolve broad includes by provider, vendor, brand, series, model, capability, tag, status, confidence, and key label.
2. Apply explicit model/key/provider excludes.
3. Cross product remaining targets with selected test cases.
4. Remove case/capability mismatches.
5. Resolve call profile.
6. Apply key-model availability and guardrails.
7. Return both included and excluded rows for UI preview and audit.

### Bulk Selection Semantics

Selectors should allow:

- provider and provider type
- upstream vendor
- brand
- series/family
- exact model IDs and model aliases
- capability and invocation mode
- key labels, key status, and key availability
- model status, confidence, and probe status
- tags on providers, models, keys, cases, and suites

Conflict resolution:

- Explicit excludes beat broad includes.
- Disabled providers, keys, and models are excluded unless an admin override is explicit.
- Manual capability overrides beat heuristic confidence.
- A suite/run profile override beats model/provider routing defaults.
- When multiple profiles match, choose the highest precedence, then highest confidence, then most specific capability/invocation-mode match.

### Result Query Priority

The default result page and report APIs should organize data as:

1. run
2. test case
3. capability
4. candidate/model
5. provider/key
6. attempt timeline

The default sort should be:

- run start or finish time descending
- case order from the suite snapshot
- severity bucket: error, failed, timed out, canceled, skipped, passed
- provider display name
- model display name
- key label

Provider/model-first comparison views remain supported, but run/case-first is the default for result drill-down, exports, and regression analysis.

### Implementation Slices

1. Add model grouping and profile schema/migrations.
2. Add profile resolver with deterministic precedence tests.
3. Extend catalog discovery/probe flows to populate vendor, brand, series, and profile candidates.
4. Add suite target candidate preview service and API.
5. Update run creation to consume a candidate snapshot and persist profile snapshots on jobs.
6. Update worker dispatch to use job profile snapshots.
7. Add result query methods and UI contracts for run/case-first grouping.
8. Add tests for broad selectors, explicit excludes, missing profiles, mixed sync/stream/async profiles, and run/case sorting.

## Track A: Run Control And Progress

### Current State

- `runs` and `jobs` already persist aggregate counts and job states.
- Workers recompute run counts transactionally when jobs transition.
- The HTTP layer exposes a first-pass run list and `cancel` / `pause` / `resume` action endpoint.
- Current run actions only update `runs.status`; they do not yet coordinate queued jobs, running workers, delayed retries, poll tasks, audit, or Asynq state.

### Target Ownership

- `internal/domain/runs` owns run lifecycle commands.
- `internal/workers` checks run and job state before every attempt, retry, and poll.
- HTTP handlers only validate action, actor, request ID, and call the run service.

### State Rules

- `cancel`:
  - Set `runs.status = canceled`.
  - Move queued, retrying, pending, and polling jobs to `canceled` where no provider-side task must be preserved.
  - Running jobs may finish naturally unless the adapter supports cooperative cancellation.
  - Poll workers must stop requeueing canceled jobs and finalize or mark async tasks canceled.
- `pause`:
  - Set `runs.status = paused`.
  - Keep running attempts alive.
  - Prevent queued/retrying jobs from creating new attempts.
  - Leave delayed tasks idempotent: workers that wake while paused should requeue with a small control-plane delay.
- `resume`:
  - Set `runs.status = running`.
  - Re-enqueue queued/retrying jobs whose next-at time is due.
  - Polling jobs continue from `async_tasks.next_poll_at`.
- `progress`:
  - `runs` remains the fast dashboard aggregate.
  - A repair method can recompute counts from `jobs` to heal drift.

### API Shape

- `GET /api/runs`
- `GET /api/runs/{runID}`
- `GET /api/runs/{runID}/jobs`
- `GET /api/runs/{runID}/progress`
- `POST /api/runs/{runID}/cancel`
- `POST /api/runs/{runID}/pause`
- `POST /api/runs/{runID}/resume`

The existing `POST /api/runs/{runID}/{action}` can remain as a compatibility route while the explicit routes are added.

### Consistency Risks

- A delayed Asynq retry can wake after pause/cancel. Workers must check run status after loading the job and before creating a new attempt.
- A cancel can race with result finalization. Terminal job updates should use conditional `WHERE status NOT IN (...)` patterns where needed.
- Aggregate counts can drift if action endpoints update many jobs. Run service should recompute aggregates in the same transaction.
- Pause should not mark jobs failed. It is an operator intent state, not a test outcome.

### Implementation Slices

1. Add `RunControlService` with `CancelRun`, `PauseRun`, `ResumeRun`, `GetProgress`, and `RepairProgress`.
2. Add worker preflight for `run.status` so paused/canceled runs do not start attempts.
3. Update HTTP run actions to call the service and write audit events.
4. Add tests for queued cancel, paused delayed retry, resume requeue, and aggregate repair.

## Track B: Async Media And Long-Running Tasks

### Current State

- Adapter interfaces already define `CreateTask`, `PollTask`, and `DownloadArtifacts`.
- Queue names and payloads already include `poll`.
- `JobPolling`, `Run.PollingJobs`, `ASYNC_TIMEOUT`, and `ARTIFACT_DOWNLOAD_FAILED` already exist.
- `HandlePollAsync` is currently a placeholder.
- There is no durable `async_tasks` table yet.

### Target Lifecycle

`queued job` -> `running attempt` -> `CreateTask` -> `async_tasks.created/processing` -> `job.polling` -> repeated `async.poll` -> terminal result.

### Data Model: `async_tasks`

Add an `AsyncTask` model and migration with:

- `id`
- `run_id`, `job_id`, `attempt_id`
- `provider_id`, `provider_key_id`, `model_id`
- `adapter_id`
- `upstream_task_id`
- `status`
- `poll_count`
- `next_poll_at`
- `deadline_at`
- `last_polled_at`
- `completed_at`
- `error_class`, `error_message`
- `provider_metadata`
- `artifact_metadata`
- timestamps and soft delete

Important indexes:

- `(job_id, status)`
- `(status, next_poll_at)`
- `(deadline_at)`
- `(provider_id, upstream_task_id)`
- `(attempt_id)`

### Poll Worker Rules

1. Load `async_task`, `job`, `attempt`, `provider`, `key`, and `model`.
2. If job is terminal, return idempotently.
3. If run is paused, requeue poll without changing attempt state.
4. If run or job is canceled, mark async task canceled and stop polling.
5. If `now >= deadline_at`, finalize `ASYNC_TIMEOUT`.
6. Call `adapter.PollTask`.
7. For processing state, update poll count and schedule next poll.
8. For failed/canceled state, finalize a failed/canceled result.
9. For completed state, call artifact collection and finalize result with artifact refs.

### Artifact Collector

Introduce `internal/artifacts/collector`:

- Input: run/job/attempt/result context and `[]adapters.ArtifactResult`.
- Stream each artifact body to configured object storage.
- Calculate checksum and size.
- Persist `domain.Artifact`.
- Return normalized artifact refs safe for `Result.ArtifactRefs`.

Raw request/response artifacts must pass through redaction before storage. Generated media artifacts can be marked with a non-secret redaction state but still must avoid embedding API keys or provider-private URLs in exports.

### Error And Retry Policy

- Async create stage uses the normal job retry policy for `RATE_LIMIT`, `TRANSIENT_NETWORK`, and `UPSTREAM_5XX`.
- Poll transient failures should not consume job attempts. They update `async_tasks` and requeue poll with backoff.
- Deadline expiry finalizes `ASYNC_TIMEOUT`.
- Artifact failures finalize `ARTIFACT_DOWNLOAD_FAILED`.
- Partial artifact success should retain successful artifact refs and mark `partial_artifacts = true` in summary.

### Implementation Slices

1. Add `AsyncTask` model and migration.
2. Add poll enqueuer interface and Asynq implementation.
3. Add async create branch in `runJob` for async/media capabilities.
4. Implement `pollAsync`.
5. Implement artifact collector with local storage backend.
6. Extract shared result finalizer used by sync, stream, policy skip, async completion, timeout, and artifact failure.
7. Add mock async adapter lifecycle smoke test.

## Track C: Results, Reports, Exports

### Current State

- Workers write final `results`, `result_summaries`, `usage_records`, and `cost_estimates`.
- `/api/results` exposes a simple latest-results list.
- `/api/reports` returns exports plus placeholder comparison data.
- `/api/exports` creates an `Export` row but does not enqueue or generate files.
- `HandleExport` is a placeholder.

### Service Boundaries

- `internal/domain/results`
  - Result filters, pagination, sorting.
  - Result detail with attempt timeline, usage, cost, stream metrics, artifact refs.
- `internal/domain/reports`
  - Run summary.
  - Provider/key/model/capability comparison.
  - Regression diff between baseline and candidate runs.
  - Snapshot generation and repair.
- `internal/domain/exports`
  - Export creation validation.
  - Export worker generation.
  - Redaction policy.
  - Artifact creation and export status updates.

### Query Contract

`ResultQueryService` should support filters:

- `run_id`
- `provider_id`
- `provider_key_id`
- `model_id`
- `test_case_id`
- `capability`
- `status`
- `error_class`
- `latency_min` / `latency_max`
- `created_from` / `created_to`
- `has_artifacts`

Sorting should start with:

- `finished_at`
- `latency_millis`
- `status`
- `error_class`
- `cost`

### Report Contract

Run summary groups:

- run
- provider
- provider key
- model
- capability
- test case
- error class

Metrics:

- total, passed, failed, skipped, errored, timed out
- pass rate
- average latency, p50, p95
- TTFB and stream event counts where available
- total cost and unavailable-cost count
- top error classes

Regression match key:

`test_case_id + provider_id + provider_key_id + model_id + capability`

Diff buckets:

- newly failing
- newly passing
- missing
- added
- slower
- faster
- more expensive
- cheaper
- capability drift

### Export Worker

`POST /api/exports` should:

1. Validate export type and filter scope.
2. Create `exports.status = pending`.
3. Write audit event.
4. Enqueue `TaskExportReport`.

`HandleExport` should:

1. Mark export running.
2. Resolve filter scope.
3. Query through `ResultQueryService` / `ReportService`.
4. Apply redaction policy.
5. Generate JSON and CSV first, then XLSX and HTML.
6. Store the file as an `Artifact`.
7. Mark export ready with `artifact_id` or failed with safe error message.

## Track D: Observability, Audit, Guardrails

### Tracing

- HTTP request spans include route, status, request ID, actor.
- Worker spans include task type, queue, run ID, job ID, attempt ID.
- Adapter spans include adapter ID, provider ID, model ID, capability, sanitized endpoint, outcome, error class.
- Artifact spans include operation, kind, size, and storage backend.
- `Attempt.TraceID` must be populated from the active span.

### Metrics

Initial instruments:

- API request latency and count.
- Worker task duration, success/failure count, retry count.
- Queue depth, active workers, oldest queued task age.
- Provider latency by provider, capability, status, error class.
- Run outcome counters.
- Cost estimated total by run/provider/model.
- Artifact bytes written/read and artifact failures.

Metrics must never include plaintext keys. Provider key labels should use key ID or fingerprint/suffix only when safe.

### Audit

Create `internal/domain/audit` as the single writer for `AuditLog`.

Actions to cover:

- provider/key create/update/rotate/disable/delete
- model capability manual override
- run create/cancel/pause/resume
- export requested/completed/failed
- destructive cleanup operations
- budget guardrail triggered

### Guardrails

- Suite preview should estimate cost and media task count before run creation.
- Run creation should require explicit confirmation above threshold.
- Runtime budget checks should pause or cancel remaining jobs according to policy.
- Media tasks should use dedicated queue and concurrency caps.
- Actual run cost must be aggregated from `cost_estimates` and written back to `runs.actual_cost`.

### Maintenance Jobs

- stale discovery repair
- abandoned async task timeout
- artifact retention cleanup
- report snapshot repair
- run aggregate repair

## Parallel Implementation Plan

### Wave 1

- Run control service and worker preflight for paused/canceled runs.
- `AsyncTask` schema/model and poll enqueuer.
- `ResultQueryService` with filters and pagination.
- Trace ID write into attempts.

### Wave 2

- Async create branch and poll worker processing path.
- Run summary and provider/model/capability aggregates.
- Export enqueue and JSON/CSV generation.
- Unified audit service.

### Wave 3

- Artifact collector for generated media and export files.
- Regression comparison and report snapshots.
- Metrics instruments and queue inspector.
- Cost guardrails and maintenance workers.

### Wave 4

- XLSX/HTML exports.
- Async artifact partial-success policies.
- Role/permission placeholders.
- Full MySQL/Redis integration tests and smoke suites.
