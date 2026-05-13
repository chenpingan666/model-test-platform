# Adapter Runtime

Adapter code lives under `server/internal/adapters`. The runtime is interface-first so suites, workers, and result storage can route OpenAI-compatible, Gemini-native, and async media calls without hard-coding provider switches in the scheduler.

## Interfaces

- `ProviderAdapter` exposes adapter identity, supported protocols, supported capabilities, key checks, model listing, and capability probes.
- `SyncInvoker` handles bounded request/response calls such as chat, embeddings, and image generation endpoints.
- `StreamInvoker` handles streaming calls and reports TTFB, event count, partial content, and interruption evidence.
- `AsyncTaskInvoker` handles create, poll, and artifact-download lifecycles for image, audio, video, music, and other long-running tasks.

## Built-In Adapters

`MustDefaultRegistry` currently registers:

- `openai-compatible`
- `newapi-compatible`
- `tuzi-compatible`
- `gemini-native`
- `generic-async-media`

The OpenAI-compatible adapter covers `/v1/models`, `/v1/chat/completions`, streaming chat completions, embeddings, and `/v1/images/generations`. New API and Tuzi reuse the OpenAI-compatible shape with gateway-specific normalization hooks. Gemini uses native content request shapes. Generic async media uses provider metadata for create path, poll path, task ID path, status path, artifact URL path, poll interval, and deadline.

## Model Call Profiles

Every executable job is routed through a model call profile before adapter invocation. A profile snapshot contains:

- adapter ID
- provider protocol
- endpoint family
- invocation mode: `sync`, `stream`, or `async`
- request shape
- timeout
- stream support
- async poll policy
- artifact policy
- profile source and confidence

Resolver precedence is:

1. immutable job profile snapshot
2. job execution-hint profile snapshot
3. persisted `model_call_profiles` row, preferring model-specific rows over provider-level rows
4. suite/run/job override fields
5. model metadata override such as `invocation_profile`
6. provider/capability heuristic and adapter default

The suite preview API and worker use the same resolver path. Preview stores the selected snapshot on sample jobs and run creation persists it onto durable jobs. Attempts, async tasks, results, exports, and result-detail APIs include the chosen adapter/profile metadata for later debugging.

Profile metadata may include `request_defaults` or `requestDefaults`. The worker applies these values as fill-only request defaults after it has built the capability-specific base request and before per-run `executionHints.request` or `executionHints.request_body` overrides. This lets a profile set values such as image `size`, async media `duration`, or provider-specific flags without overwriting the prompt or an explicit run override.

## Capability-Aware Test Input

The worker no longer uses one generic chat prompt for all model types. If a run does not provide `runtime.input`, it chooses a capability-specific default:

- chat, vision, and tools use a short natural-language response check.
- embeddings use `ping`.
- image generation uses a concrete image generation prompt with a visible `OK` target.
- video and async media use short media generation prompts.
- audio uses a clear spoken sentence prompt.

Test case templates should reference `{{ runtime.input }}` where possible. The console lets operators override this input when starting a suite run, while preserving the preview snapshot used for target expansion.

## Suite Target Snapshots

Suite previews persist immutable target candidates in `suite_target_candidates`.
Each preview receives a `previewId`; included rows store selector snapshots, selected profile snapshots, adapter ID, endpoint family, invocation mode, estimated queue, media task count, and estimated cost. Excluded rows keep the same target identity plus the runtime exclusion reason so operators can inspect why a model was not run.

When run creation receives a `previewId`, it expands jobs from the persisted candidate snapshot and copies `targetCandidateId` plus route metadata onto every job. If no preview ID is provided, the API still creates an equivalent fresh preview snapshot before creating jobs, which preserves auditability while keeping one-click manual runs usable.

## Evidence And Artifacts

Workers persist request metadata, response metadata, profile snapshots, status code, latency, stream metrics, assertion summaries, and normalized usage/cost data. Generated media is collected as artifacts:

- HTTP/HTTPS artifact URLs are downloaded through bounded collection and stored via the artifact store.
- Embedded base64/data URL payloads are decoded into artifacts.
- Inline raw evidence remains redacted/truncated; operators download artifacts through application routes rather than internal object URIs.

## Worker Tasks

`server/internal/workers` defines stable Asynq task names:

- `provider.key_check` on `critical`
- `run.job.execute` on `default` or `media`
- `async.poll` on `poll`
- `export.report` on `export`

Run jobs perform preflight checks, rate-limit checks, circuit checks, profile resolution, adapter invocation, artifact collection, assertion evaluation, retry decisions, result finalization, and run progress recomputation.
