export type HealthStatus = "healthy" | "degraded" | "unhealthy" | "unknown";
export type ProviderKind =
  | "openai-compatible"
  | "newapi-compatible"
  | "tuzi-compatible"
  | "gemini-native"
  | "anthropic-native"
  | "async-media";
export type ProviderStatus = "pending" | "active" | "disabled" | "maintenance" | "unhealthy" | "deleted";
export type KeyStatus = "pending" | "active" | "warning" | "disabled" | "expired" | "unhealthy" | "deleted";
export type Capability =
  | "chat"
  | "chat_stream"
  | "vision"
  | "embedding"
  | "image"
  | "audio"
  | "video"
  | "async_task"
  | "function_tools";
export type CapabilityConfidence = "declared" | "heuristic" | "probed" | "failed" | "manual";
export type RunStatus = "pending" | "queued" | "running" | "paused" | "finished" | "failed" | "canceled";
export type ResultStatus = "passed" | "failed" | "error" | "skipped" | "canceled" | "timed_out";
export type ExportStatus = "pending" | "queued" | "running" | "ready" | "failed";
export type AssertionKind =
  | "contains"
  | "regex"
  | "json_path"
  | "json_schema"
  | "usage_field"
  | "artifact_exists"
  | "status_code"
  | "error_class";
export type ErrorClass =
  | "CONFIG_AUTH"
  | "MODEL_UNAVAILABLE"
  | "CAPABILITY_UNSUPPORTED"
  | "VALIDATION"
  | "RATE_LIMIT"
  | "QUOTA_EXHAUSTED"
  | "TRANSIENT_NETWORK"
  | "UPSTREAM_5XX"
  | "STREAM_INTERRUPTED"
  | "ASYNC_TIMEOUT"
  | "ASSERTION_FAILED"
  | "ARTIFACT_DOWNLOAD_FAILED"
  | "UNKNOWN";

export interface ProviderSummary {
  id: string;
  name: string;
  kind: ProviderKind;
  baseUrl: string;
  status: ProviderStatus;
  health: HealthStatus;
  timeoutMs: number;
  ratePolicy: string;
  owner: string;
  activeKeys: number;
  models: number;
  lastCheckedAt: string;
  requestP95Ms: number;
  metadata?: Record<string, unknown>;
  audit: AuditEntry[];
}

export interface CreateProviderInput {
  name: string;
  kind: ProviderKind;
  baseUrl: string;
  timeoutMs?: number;
  ratePolicy?: string;
  metadata?: Record<string, unknown>;
}

export interface ProviderKey {
  id: string;
  providerId: string;
  label: string;
  keyPreview: string;
  status: KeyStatus;
  health: HealthStatus;
  owner: string;
  balanceUsd: number | null;
  quotaRemaining: string;
  accessibleModels: number;
  lastCheckAt: string;
  recentFailures: number;
  audit: AuditEntry[];
}

export interface CreateProviderKeyInput {
  name?: string;
  secret: string;
  owner?: string;
  labels?: Record<string, unknown>;
  ratePolicy?: Record<string, unknown>;
  budgetPolicy?: Record<string, unknown>;
  metadata?: Record<string, unknown>;
}

export interface AuditEntry {
  id: string;
  actor: string;
  action: string;
  entity: string;
  requestId: string;
  createdAt: string;
}

export interface ModelCapability {
  capability: Capability;
  supported: boolean;
  confidence: CapabilityConfidence;
  source: string;
  lastRunAt: string;
  evidence: string;
}

export interface ModelRecord {
  id: string;
  providerId: string;
  providerName: string;
  providerProtocol?: ProviderKind;
  providerBaseUrl?: string;
  modelId: string;
  displayName: string;
  owner?: string;
  family?: string;
  brand?: string;
  modality?: string;
  adapterOverride?: string;
  invocationProfile?: string;
  runtimeSupported?: boolean;
  runtimeCapabilities?: Capability[];
  unsupportedReasons?: string[];
  status: "available" | "stale" | "removed" | "manual";
  discoveredAt: string;
  keyAvailability: string;
  capabilities: ModelCapability[];
}

export interface ManualModelInput {
  externalModelId: string;
  modelId?: string;
  displayName?: string;
  owner?: string;
  family?: string;
  status?: "active" | "pending" | "disabled" | "unhealthy";
  adapterOverride?: string;
  contextWindow?: number;
  modalities?: string[];
  metadata?: Record<string, unknown>;
  capabilities?: Capability[];
  pricing?: {
    currency?: string;
    inputTokenUnitPrice?: number;
    outputTokenUnitPrice?: number;
    imageUnitPrice?: number;
    audioSecondUnitPrice?: number;
    videoSecondUnitPrice?: number;
  };
}

export interface DiscoveryRun {
  id: string;
  providerId?: string;
  providerKeyId?: string;
  providerName: string;
  status: string;
  errorClass?: ErrorClass;
  errorMessage?: string;
  discovered?: number;
  added: number;
  changed: number;
  removed: number;
  stale?: number;
  startedAt: string;
  finishedAt?: string;
  durationMs: number;
}

export interface TestCase {
  id: string;
  currentVersionId?: string;
  version?: number;
  versionBinding?: "follow_latest" | "pinned";
  name: string;
  description?: string;
  capability: Capability;
  status?: ProviderStatus;
  fixtureCount: number;
  assertionCount: number;
  timeoutMs: number;
  tags: string[];
  costWeight?: number;
  requestTemplate?: unknown;
  fixtureRefs?: Record<string, unknown>;
  assertions?: TestCaseAssertion[];
  updatedAt?: string;
}

export interface TestCaseAssertion {
  id?: string;
  kind: AssertionKind;
  path?: string;
  expected?: unknown;
  config?: Record<string, unknown>;
  sortOrder?: number;
}

export interface TestSuite {
  id: string;
  currentVersionId?: string;
  version?: number;
  name: string;
  description?: string;
  status: "draft" | "active" | "archived" | "pending" | "disabled" | "unhealthy" | "deleted";
  cases: TestCase[];
  targetProviders: string[];
  targetModels: string[];
  concurrency: number;
  budgetUsd: number;
  schedule: string;
  tags?: Record<string, unknown>;
  metadata?: Record<string, unknown>;
  caseSelectors?: Record<string, unknown>;
  targetSelectors?: Record<string, unknown>;
  concurrencyPolicy?: Record<string, unknown>;
  budgetPolicy?: Record<string, unknown>;
  updatedAt: string;
}

export interface SuitePreview {
  previewId?: string;
  jobs: number;
  rawJobs?: number;
  blockedJobs?: number;
  targetProviders: number;
  targetKeys: number;
  targetModels: number;
  capabilities: Capability[];
  estimatedCostUsd: number;
  mediaTasks: number;
  warnings?: string[];
  sampleJobs?: Array<Record<string, unknown>>;
  blockedTargets?: SuiteBlockedTarget[];
  targetGroups?: SuitePreviewTargetGroup[];
}

export interface SuitePreviewCapabilitySummary {
  capability: Capability;
  jobs: number;
}

export interface SuitePreviewModelSummary {
  modelRecordId?: string;
  modelId: string;
  displayName?: string;
  brand?: string;
  family?: string;
  jobs: number;
  estimatedCost?: number;
  capabilities?: SuitePreviewCapabilitySummary[];
}

export interface SuitePreviewTargetGroup {
  providerId?: string;
  providerName: string;
  providerProtocol?: ProviderKind;
  providerBaseUrl?: string;
  jobs: number;
  estimatedCost?: number;
  models: SuitePreviewModelSummary[];
}

export interface SuiteBlockedTarget {
  testCaseId?: string;
  testCaseVersionId?: string;
  caseName?: string;
  providerId?: string;
  providerName?: string;
  providerProtocol?: ProviderKind;
  providerBaseUrl?: string;
  modelRecordId?: string;
  modelId?: string;
  capability?: Capability;
  invocationProfile?: string;
  adapterId?: string;
  reason?: string;
}

export interface CreateTestCaseInput {
  name: string;
  description?: string;
  capability: Capability;
  requestTemplate?: unknown;
  fixtureRefs?: Record<string, unknown>;
  assertions?: Array<Omit<TestCaseAssertion, "id">>;
  timeoutMs?: number;
  tags?: Record<string, unknown>;
  costWeight?: number;
  metadata?: Record<string, unknown>;
  createdBy?: string;
}

export interface SuiteCaseInput {
  testCaseId: number | string;
  testCaseVersionId?: number | string;
  versionBinding?: "follow_latest" | "pinned";
  sortOrder?: number;
}

export interface SuiteMutationInput {
  name: string;
  description?: string;
  tags?: Record<string, unknown>;
  metadata?: Record<string, unknown>;
  caseSelectors?: Record<string, unknown>;
  targetSelectors?: Record<string, unknown>;
  schedule?: Record<string, unknown>;
  concurrencyPolicy?: Record<string, unknown>;
  budgetPolicy?: Record<string, unknown>;
  cases?: SuiteCaseInput[];
  createdBy?: string;
}

export interface SuitePreviewInput {
  targetSelectors?: Record<string, unknown>;
  caseSelectors?: Record<string, unknown>;
  previewId?: string;
}

export interface AdapterRuntime {
  id: string;
  protocols: ProviderKind[];
  capabilities: Capability[];
}

export interface SuiteTargetCandidate {
  id: string;
  providerId: string;
  providerName: string;
  providerProtocol: ProviderKind;
  providerBaseUrl: string;
  modelId: string;
  displayName: string;
  family?: string;
  brand?: string;
  modality?: string;
  status: string;
  keyCount: number;
  capabilities: Capability[];
  selectedCapabilities: Capability[];
  runtimeCapabilities: Capability[];
  invocationProfile: string;
  adapterId: string;
  runnable: boolean;
  reasons?: string[];
}

export interface SuiteTargetGroup {
  key: string;
  type: "provider" | "brand" | "family" | "modality" | "capability" | "profile" | string;
  label: string;
  count: number;
  runnable: number;
  modelIds: string[];
}

export interface SuiteTargetCandidates {
  models: SuiteTargetCandidate[];
  groups: SuiteTargetGroup[];
  summary: {
    models: number;
    runnable: number;
    blocked: number;
  };
  adapters: AdapterRuntime[];
}

export interface StartSuiteRunInput extends SuitePreviewInput {
  name?: string;
  initiatedBy?: string;
  runtime?: Record<string, unknown>;
  executionHints?: Record<string, unknown>;
  budgetPolicy?: Record<string, unknown>;
}

export interface RunJob {
  id: string;
  caseName: string;
  targetCandidateId?: string;
  providerId?: string;
  providerKeyId?: string;
  providerName: string;
  providerBaseUrl?: string;
  modelRecordId?: string;
  modelId: string;
  capability?: Capability;
  adapterId?: string;
  endpointFamily?: string;
  invocationMode?: "sync" | "stream" | "async" | string;
  invocationProfile?: string;
  profileSource?: string;
  status: RunStatus | "retrying";
  attempts: number;
  queue: "critical" | "default" | "media" | "poll" | "export";
  latencyMs: number | null;
  errorClass?: ErrorClass;
  errorMessage?: string;
}

export interface RunRecord {
  id: string;
  suiteName: string;
  status: RunStatus;
  progress: number;
  totalJobs: number;
  passed: number;
  failed: number;
  errored: number;
  queued: number;
  startedAt: string;
  finishedAt?: string;
  estimatedCostUsd: number;
  initiatedBy: string;
  jobs: RunJob[];
}

export interface ResultAttempt {
  id: string;
  attemptNo?: number;
  adapterId?: string;
  endpointFamily?: string;
  invocationMode?: "sync" | "stream" | "async" | string;
  invocationProfile?: string;
  profileSource?: string;
  status: ResultStatus;
  startedAt: string;
  finishedAt?: string;
  durationMs: number;
  retryReason?: string;
  traceId: string;
  errorClass?: ErrorClass;
  errorMessage?: string;
  latencyMs?: number | null;
  ttfbMs?: number | null;
  streamEventCount?: number;
  requestMetadata?: Record<string, unknown>;
  responseMetadata?: Record<string, unknown>;
}

export interface ResultRecord {
  id: string;
  runId: string;
  suiteName: string;
  caseName: string;
  providerId?: string;
  providerKeyId?: string;
  providerName: string;
  providerBaseUrl?: string;
  providerProtocol?: ProviderKind;
  modelRecordId?: string;
  modelId: string;
  modelDisplayName?: string;
  modelBrand?: string;
  modelFamily?: string;
  modelModality?: string;
  testCaseId?: string;
  capability: Capability;
  targetCandidateId?: string;
  adapterId?: string;
  endpointFamily?: string;
  invocationMode?: "sync" | "stream" | "async" | string;
  invocationProfile?: string;
  profileSource?: string;
  profileSnapshot?: Record<string, unknown>;
  status: ResultStatus;
  latencyMs: number;
  ttfbMs: number | null;
  usage: {
    inputTokens?: number;
    outputTokens?: number;
    mediaSeconds?: number;
  };
  costUsd: number | null;
  assertionsPassed: number;
  assertionsTotal: number;
  errorClass?: ErrorClass;
  errorMessage?: string;
  providerStatusCode?: number;
  streamEvents: number;
  artifacts: ArtifactRecord[];
  attempts: ResultAttempt[];
  normalizedRequest: Record<string, unknown>;
  normalizedResponse: Record<string, unknown>;
  rawRequest?: Record<string, unknown>;
  rawResponse?: Record<string, unknown>;
  outputSummary?: Record<string, unknown>;
  assertionSummary?: Record<string, unknown>;
  streamMetrics?: Record<string, unknown>;
  createdAt?: string;
  finishedAt?: string;
}

export interface ArtifactRecord {
  id: string;
  kind: "json" | "image" | "audio" | "video" | "report" | "raw_request" | "raw_response" | "music" | "export" | string;
  name?: string;
  mimeType?: string;
  sizeBytes?: number;
  redactionState?: "redacted" | "safe" | string;
  uri?: string;
  downloadUrl?: string;
  sourceUrl?: string;
  metadata?: Record<string, unknown>;
}

export interface ReportExport {
  id: string;
  name: string;
  format: "json" | "csv" | "xlsx" | "html";
  status: ExportStatus;
  createdAt: string;
  requestedBy: string;
  scope: string;
  artifact?: ArtifactRecord;
}

export interface RunComparison {
  baseRunId: string;
  compareRunId: string;
  newlyFailing: number;
  newlyPassing: number;
  latencyDriftPct: number;
  costDriftPct: number;
  capabilityDrift: string[];
}

export interface OverviewSummary {
  activeProviders: number;
  activeKeys: number;
  availableModels: number;
  runningRuns: number;
  passRate: number;
  failureRate: number;
  avgLatencyMs: number;
  estimatedCostUsd: number;
  providerHealth: Array<{ name: string; status: HealthStatus; latencyMs: number }>;
  failureTrends: Array<{ day: string; count: number; errorClass: ErrorClass }>;
  latestRuns: RunRecord[];
  keyIssues: ProviderKey[];
}

export interface ApiEnvelope<T> {
  data: T;
  requestId: string;
}
