import type {
  ApiEnvelope,
  CreateProviderKeyInput,
  CreateProviderInput,
  ManualModelInput,
  ModelRecord,
  OverviewSummary,
  ProviderKey,
  ProviderSummary,
  ReportExport,
  ResultRecord,
  RunComparison,
  RunRecord,
  CreateTestCaseInput,
  StartSuiteRunInput,
  SuiteMutationInput,
  SuitePreview,
  SuiteTargetCandidates,
  TestCase,
  TestSuite,
} from "../types";
import {
  comparison,
  discoveryRuns,
  exports,
  models,
  overview,
  providerKeys,
  providers,
  results,
  runs,
  suitePreview,
  suites,
} from "./mockData";

const delayMs = 60;

function clone<T>(value: T): T {
  return structuredClone(value);
}

async function respond<T>(data: T): Promise<ApiEnvelope<T>> {
  await new Promise((resolve) => window.setTimeout(resolve, delayMs));
  return {
    data: clone(data),
    requestId: `mock-${Date.now().toString(36)}`,
  };
}

export const mockApi = {
  getOverview(): Promise<ApiEnvelope<OverviewSummary>> {
    return respond(overview);
  },
  listProviders(): Promise<ApiEnvelope<ProviderSummary[]>> {
    return respond(providers);
  },
  createProvider(input: CreateProviderInput): Promise<ApiEnvelope<ProviderSummary>> {
    const provider: ProviderSummary = {
      ...input,
      id: `provider-${input.name.toLowerCase().replaceAll(/\s+/g, "-")}`,
      timeoutMs: input.timeoutMs || 30000,
      ratePolicy: input.ratePolicy || "not configured",
      status: "active",
      health: "unknown",
      owner: typeof input.metadata?.owner === "string" ? input.metadata.owner : "Current operator",
      activeKeys: 0,
      models: 0,
      lastCheckedAt: new Date().toISOString(),
      requestP95Ms: 0,
      audit: [],
    };
    providers.unshift(provider);
    return respond(provider);
  },
  updateProvider(providerId: string, input: CreateProviderInput): Promise<ApiEnvelope<ProviderSummary>> {
    const provider = providers.find((entry) => entry.id === providerId);
    const updated: ProviderSummary = {
      ...(provider || {
        id: providerId,
        status: "active",
        health: "unknown",
        activeKeys: 0,
        models: 0,
        lastCheckedAt: new Date().toISOString(),
        requestP95Ms: 0,
        audit: [],
      }),
      ...input,
      timeoutMs: input.timeoutMs || provider?.timeoutMs || 30000,
      ratePolicy: input.ratePolicy || provider?.ratePolicy || "not configured",
      owner: typeof input.metadata?.owner === "string" ? input.metadata.owner : provider?.owner || "Current operator",
    };
    if (provider) {
      Object.assign(provider, updated);
    } else {
      providers.unshift(updated);
    }
    return respond(updated);
  },
  deleteProvider(providerId: string): Promise<ApiEnvelope<void>> {
    const index = providers.findIndex((entry) => entry.id === providerId);
    if (index >= 0) {
      providers.splice(index, 1);
    }
    for (let idx = providerKeys.length - 1; idx >= 0; idx--) {
      if (providerKeys[idx].providerId === providerId) {
        providerKeys.splice(idx, 1);
      }
    }
    for (let idx = models.length - 1; idx >= 0; idx--) {
      if (models[idx].providerId === providerId) {
        models.splice(idx, 1);
      }
    }
    return respond(undefined);
  },
  listProviderKeys(): Promise<ApiEnvelope<ProviderKey[]>> {
    return respond(providerKeys);
  },
  createProviderKey(providerId: string, input: CreateProviderKeyInput): Promise<ApiEnvelope<ProviderKey>> {
    const key: ProviderKey = {
      id: `key-${Date.now()}`,
      providerId,
      label: input.name || "default",
      keyPreview: `${input.secret.slice(0, 4)}...${input.secret.slice(-4)}`,
      status: "pending",
      health: "unknown",
      owner: input.owner || "current@example.com",
      balanceUsd: null,
      quotaRemaining: "-",
      accessibleModels: 0,
      lastCheckAt: "",
      recentFailures: 0,
      audit: [],
    };
    providerKeys.unshift(key);
    return respond(key);
  },
  deleteProviderKey(keyId: string): Promise<ApiEnvelope<void>> {
    const index = providerKeys.findIndex((entry) => entry.id === keyId);
    if (index >= 0) {
      providerKeys.splice(index, 1);
    }
    return respond(undefined);
  },
  checkKey(keyId: string): Promise<ApiEnvelope<ProviderKey>> {
    const key = providerKeys.find((entry) => entry.id === keyId) || providerKeys[0];
    key.lastCheckAt = new Date().toISOString();
    key.audit.unshift({
      id: `audit-${Date.now()}`,
      actor: "current@example.com",
      action: "key.check",
      entity: key.label,
      requestId: `req-${Date.now()}`,
      createdAt: key.lastCheckAt,
    });
    return respond(key);
  },
  listModels(): Promise<ApiEnvelope<{ models: ModelRecord[]; discoveryRuns: typeof discoveryRuns }>> {
    return respond({ models, discoveryRuns });
  },
  listSuiteTargetCandidates(): Promise<ApiEnvelope<SuiteTargetCandidates>> {
    const targetModels = models.map((model) => {
      const runtimeCapabilities = model.runtimeCapabilities || model.capabilities.filter((capability) => capability.supported).map((capability) => capability.capability);
      const runnable = Boolean(model.runtimeSupported ?? runtimeCapabilities.length > 0);
      return {
        id: model.id,
        providerId: model.providerId,
        providerName: model.providerName,
        providerProtocol: model.providerProtocol || "newapi-compatible",
        providerBaseUrl: model.providerBaseUrl || providers.find((provider) => provider.id === model.providerId)?.baseUrl || "",
        modelId: model.modelId,
        displayName: model.displayName,
        family: model.family,
        brand: model.brand || model.owner || model.family || model.modelId.split(/[-_:/.]/)[0],
        modality: model.modality || "text",
        status: model.status,
        keyCount: providerKeys.filter((key) => key.providerId === model.providerId && key.status === "active").length,
        capabilities: model.capabilities.filter((capability) => capability.supported).map((capability) => capability.capability),
        selectedCapabilities: runtimeCapabilities,
        runtimeCapabilities,
        invocationProfile: model.invocationProfile || "openai.chat_completions",
        adapterId: model.adapterOverride || model.providerProtocol || "newapi-compatible",
        runnable,
        reasons: runnable ? [] : model.unsupportedReasons || ["mock runtime does not support this model"],
      };
    });
    return respond({
      models: targetModels,
      groups: buildTargetGroups(targetModels),
      summary: {
        models: targetModels.length,
        runnable: targetModels.filter((model) => model.runnable).length,
        blocked: targetModels.filter((model) => !model.runnable).length,
      },
      adapters: [
        { id: "openai-compatible", protocols: ["openai-compatible"], capabilities: ["chat", "chat_stream", "vision", "embedding", "image", "function_tools"] },
        { id: "newapi-compatible", protocols: ["newapi-compatible"], capabilities: ["chat", "chat_stream", "vision", "embedding", "image", "function_tools"] },
        { id: "tuzi-compatible", protocols: ["tuzi-compatible"], capabilities: ["chat", "chat_stream", "vision", "embedding", "image", "function_tools"] },
        { id: "gemini-native", protocols: ["gemini-native"], capabilities: ["chat", "chat_stream", "vision", "audio", "video"] },
        { id: "generic-async-media", protocols: ["async-media"], capabilities: ["image", "audio", "video", "async_task"] },
      ],
    });
  },
  discoverProviderModels(providerId: string, providerKeyId?: string): Promise<ApiEnvelope<typeof discoveryRuns[number]>> {
    const provider = providers.find((entry) => entry.id === providerId);
    const run = {
      id: `discovery-${Date.now()}`,
      providerId,
      providerKeyId,
      providerName: provider?.name || providerId,
      status: "queued",
      discovered: 0,
      added: 0,
      changed: 0,
      removed: 0,
      stale: 0,
      startedAt: new Date().toISOString(),
      durationMs: 0,
    };
    discoveryRuns.unshift(run);
    return respond(run);
  },
  triggerProbe(modelId: string): Promise<ApiEnvelope<ModelRecord>> {
    const model = models.find((entry) => entry.id === modelId) || models[0];
    model.capabilities = model.capabilities.map((capability) => ({
      ...capability,
      confidence: capability.supported ? "probed" : capability.confidence,
      lastRunAt: new Date().toISOString(),
    }));
    return respond(model);
  },
  createManualModel(providerId: string, input: ManualModelInput): Promise<ApiEnvelope<ModelRecord>> {
    const provider = providers.find((entry) => entry.id === providerId);
    const model: ModelRecord = {
      id: `model-${Date.now()}`,
      providerId,
      providerName: provider?.name || providerId,
      modelId: input.externalModelId,
      displayName: input.displayName || input.externalModelId,
      status: "manual",
      discoveredAt: new Date().toISOString(),
      keyAvailability: "unknown",
      capabilities: (input.capabilities || []).map((capability) => ({
        capability,
        supported: true,
        confidence: "manual",
        source: "manual",
        lastRunAt: "",
        evidence: "manual_definition",
      })),
    };
    models.unshift(model);
    return respond(model);
  },
  listSuites(): Promise<ApiEnvelope<TestSuite[]>> {
    return respond(suites);
  },
  listTestCases(): Promise<ApiEnvelope<TestCase[]>> {
    return respond(dedupCases(suites.flatMap((suite) => suite.cases)));
  },
  createTestCase(input: CreateTestCaseInput): Promise<ApiEnvelope<TestCase>> {
    const testCase: TestCase = {
      id: `case-${Date.now()}`,
      currentVersionId: `case-version-${Date.now()}`,
      version: 1,
      name: input.name,
      description: input.description,
      capability: input.capability,
      status: "active",
      fixtureCount: Object.keys(input.fixtureRefs || {}).length,
      assertionCount: input.assertions?.length || 0,
      timeoutMs: input.timeoutMs || 60000,
      tags: Object.keys(input.tags || {}),
      costWeight: input.costWeight || 1,
      requestTemplate: input.requestTemplate,
      fixtureRefs: input.fixtureRefs,
      assertions: input.assertions,
      updatedAt: new Date().toISOString(),
    };
    suites[0]?.cases.unshift(testCase);
    return respond(testCase);
  },
  updateTestCase(testCaseId: string, input: CreateTestCaseInput): Promise<ApiEnvelope<TestCase>> {
    const allCases = dedupCases(suites.flatMap((suite) => suite.cases));
    const testCase = allCases.find((entry) => entry.id === testCaseId) || allCases[0];
    Object.assign(testCase, {
      currentVersionId: `case-version-${Date.now()}`,
      version: (testCase.version || 0) + 1,
      name: input.name,
      description: input.description,
      capability: input.capability,
      fixtureCount: Object.keys(input.fixtureRefs || {}).length,
      assertionCount: input.assertions?.length || 0,
      timeoutMs: input.timeoutMs || 60000,
      tags: Object.keys(input.tags || {}),
      costWeight: input.costWeight || 1,
      requestTemplate: input.requestTemplate,
      fixtureRefs: input.fixtureRefs,
      assertions: input.assertions,
      updatedAt: new Date().toISOString(),
    });
    return respond(testCase);
  },
  createSuite(input: SuiteMutationInput): Promise<ApiEnvelope<TestSuite>> {
    const suite = suiteFromMutation(input);
    suites.unshift(suite);
    return respond(suite);
  },
  updateSuite(suiteId: string, input: SuiteMutationInput): Promise<ApiEnvelope<TestSuite>> {
    const suite = suites.find((entry) => entry.id === suiteId) || suites[0];
    Object.assign(suite, suiteFromMutation(input, suite));
    return respond(suite);
  },
  deleteSuite(suiteId: string): Promise<ApiEnvelope<void>> {
    const index = suites.findIndex((entry) => entry.id === suiteId);
    if (index >= 0) {
      suites.splice(index, 1);
    }
    return respond(undefined);
  },
  previewSuite(suiteId: string): Promise<ApiEnvelope<SuitePreview>> {
    void suiteId;
    return respond(suitePreview);
  },
  startSuiteRun(suiteId: string, input: StartSuiteRunInput = {}): Promise<ApiEnvelope<RunRecord>> {
    const suite = suites.find((entry) => entry.id === suiteId) || suites[0];
    const run: RunRecord = {
      id: `run-${Date.now()}`,
      suiteName: suite.name,
      status: "queued",
      progress: 0,
      totalJobs: suitePreview.jobs,
      passed: 0,
      failed: 0,
      errored: 0,
      queued: suitePreview.jobs,
      startedAt: new Date().toISOString(),
      estimatedCostUsd: suitePreview.estimatedCostUsd,
      initiatedBy: input.initiatedBy || "console",
      jobs: [],
    };
    runs.unshift(run);
    return respond(run);
  },
  listRuns(): Promise<ApiEnvelope<RunRecord[]>> {
    return respond(runs.map((run) => ({ ...run, jobs: [] })));
  },
  getRun(runId: string): Promise<ApiEnvelope<RunRecord>> {
    const run = runs.find((entry) => entry.id === runId) || runs[0];
    return respond(run);
  },
  runAction(runId: string, action: "cancel" | "pause" | "resume"): Promise<ApiEnvelope<RunRecord>> {
    const run = runs.find((entry) => entry.id === runId) || runs[0];
    if (action === "cancel") {
      run.status = "canceled";
    }
    if (action === "pause") {
      run.status = "paused";
    }
    if (action === "resume") {
      run.status = "running";
    }
    return respond(run);
  },
  listResults(params?: { runId?: string; limit?: number }): Promise<ApiEnvelope<ResultRecord[]>> {
    let values = params?.runId ? results.filter((result) => result.runId === params.runId) : results;
    if (params?.limit) {
      values = values.slice(0, params.limit);
    }
    return respond(values);
  },
  listReports(): Promise<ApiEnvelope<{ exports: ReportExport[]; comparison: RunComparison }>> {
    return respond({ exports, comparison });
  },
  createExport(input: Pick<ReportExport, "name" | "format" | "scope">): Promise<ApiEnvelope<ReportExport>> {
    const exportRecord: ReportExport = {
      ...input,
      id: `export-${Date.now()}`,
      status: "queued",
      createdAt: new Date().toISOString(),
      requestedBy: "current@example.com",
    };
    exports.unshift(exportRecord);
    return respond(exportRecord);
  },
};

function dedupCases(cases: TestCase[]): TestCase[] {
  const seen = new Set<string>();
  return cases.filter((testCase) => {
    if (seen.has(testCase.id)) {
      return false;
    }
    seen.add(testCase.id);
    return true;
  });
}

function suiteFromMutation(input: SuiteMutationInput, existing?: TestSuite): TestSuite {
  const allCases = dedupCases(suites.flatMap((suite) => suite.cases));
  const selectedIds = new Set((input.cases || []).map((item) => String(item.testCaseId)));
  const cases = allCases.filter((testCase) => selectedIds.has(testCase.id));
  return {
    id: existing?.id || `suite-${Date.now()}`,
    currentVersionId: `suite-version-${Date.now()}`,
    version: (existing?.version || 0) + 1,
    name: input.name,
    description: input.description,
    status: existing?.status || "active",
    cases,
    targetProviders: asStrings(input.targetSelectors?.provider_ids),
    targetModels: asStrings(input.targetSelectors?.model_ids),
    concurrency: Number(input.concurrencyPolicy?.maxConcurrency || 1),
    budgetUsd: Number(input.budgetPolicy?.maxCost || 0),
    schedule: String(input.schedule?.cron || "Manual"),
    tags: input.tags,
    metadata: input.metadata,
    caseSelectors: input.caseSelectors,
    targetSelectors: input.targetSelectors,
    concurrencyPolicy: input.concurrencyPolicy,
    budgetPolicy: input.budgetPolicy,
    updatedAt: new Date().toISOString(),
  };
}

function asStrings(value: unknown): string[] {
  if (!Array.isArray(value)) {
    return [];
  }
  return value.map((item) => String(item));
}

function buildTargetGroups(targetModels: SuiteTargetCandidates["models"]): SuiteTargetCandidates["groups"] {
  const groups = new Map<string, SuiteTargetCandidates["groups"][number]>();
  const addGroup = (type: string, label: string | undefined, modelId: string, runnable: boolean) => {
    const normalizedLabel = label || "unknown";
    const key = `${type}:${normalizedLabel}`;
    const group = groups.get(key) || { key, type, label: normalizedLabel, count: 0, runnable: 0, modelIds: [] };
    group.count += 1;
    group.runnable += runnable ? 1 : 0;
    group.modelIds.push(modelId);
    groups.set(key, group);
  };
  for (const model of targetModels) {
    addGroup("provider", model.providerName, model.id, model.runnable);
    addGroup("brand", model.brand, model.id, model.runnable);
    addGroup("family", model.family, model.id, model.runnable);
    addGroup("modality", model.modality, model.id, model.runnable);
    addGroup("profile", model.invocationProfile, model.id, model.runnable);
    for (const capability of model.capabilities) {
      addGroup("capability", capability, model.id, model.runnable);
    }
  }
  return Array.from(groups.values());
}
