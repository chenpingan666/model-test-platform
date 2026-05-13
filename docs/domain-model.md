# Domain Model

This skeleton models the platform as a modular monolith with MySQL as the system of record. The Go GORM models live in `server/internal/domain` and the matching first SQL migration lives in `migrations/000001_domain_schema.up.sql`.

## Provider And Key Management

- `providers` stores provider identity, protocol, base URL, timeout, proxy, status, health, rate policy, budget policy, and arbitrary metadata.
- `provider_keys` stores encrypted API key material only. Plaintext keys are never persisted; display metadata is limited to prefix, suffix, and a SHA-256 fingerprint.
- `key_checks` stores normalized health, balance/quota, permission summary, and redacted evidence artifact references.
- `key_model_availabilities` tracks per-key model access because model visibility and permissions may differ per key.
- `audit_logs` records sensitive provider/key/model/run/export operations with redacted before/after summaries.

## Catalog And Capabilities

- `models` stores provider-scoped external model IDs, display names, owners, discovery source, stale status, and optional adapter overrides.
- `discovery_runs` stores model-list execution history and added/removed/stale counts.
- `capability_definitions` defines platform-level capability names and whether they are sync, stream, async, or media-oriented.
- `model_capabilities` stores capability, source, confidence, probe status, details, and probe evidence references.
- `capability_histories` preserves manual override and probe transitions.
- `model_pricings` stores token/media pricing inputs for later cost estimates.

## Suites And Execution

- `fixtures`, `test_cases`, `test_case_versions`, `assertions`, `suites`, `suite_versions`, `suite_cases`, and `suite_schedules` define reusable inputs, assertions, selectors, schedules, budgets, and historical version references.
- `selectors` and `budget_policies` provide normalized owner-scoped records for suite/run/case selectors and cost guardrails.
- `runs` represents user intent and aggregate progress.
- `jobs` represents one durable execution target for a run, suite version, case version, provider, key, model, and capability.
- `attempts` records every provider invocation attempt, including adapter ID, trace ID, timing, retry reason, and redacted request/response artifact references.

## Results And Reporting

- `results` stores final normalized outcomes: passed, failed, error, skipped, canceled, or timed out.
- `result_summaries` stores compact per-job summaries for progress and dashboard queries.
- `usage_records` stores normalized token/media/duration usage and marks usage unavailable when providers omit it.
- `cost_estimates` stores computed costs or explicit unavailable reasons.
- `artifacts` stores object URI metadata for redacted raw evidence, generated media, and exports.
- `exports` tracks JSON, CSV, XLSX, and HTML export worker state.
- `report_snapshots` holds aggregate summaries for run, provider, key, model, capability, case, and error-class views.

## Scheduler Safety

- `circuit_states` stores provider/key circuit breaker state.
- `scheduler_locks` provides a simple durable lock primitive for schedulers or maintenance jobs.
