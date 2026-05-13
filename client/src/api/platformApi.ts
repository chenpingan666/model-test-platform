import type {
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
  SuitePreviewInput,
  SuiteTargetCandidates,
  TestCase,
  TestSuite,
  DiscoveryRun,
} from "../types";
import { mockApi } from "./mockApi";
import { request } from "./client";

const USE_MOCKS = import.meta.env.VITE_USE_MOCKS === "true" || import.meta.env.MODE === "test";

type CreateExportInput = Pick<ReportExport, "name" | "format" | "scope">;

export const realApi = {
  getOverview() {
    return request<OverviewSummary>({ method: "GET", url: "/api/v1/overview" });
  },
  listProviders() {
    return request<ProviderSummary[]>({ method: "GET", url: "/api/v1/providers" });
  },
  createProvider(input: CreateProviderInput) {
    return request<ProviderSummary>({ method: "POST", url: "/api/v1/providers", data: input });
  },
  updateProvider(providerId: string, input: CreateProviderInput) {
    return request<ProviderSummary>({ method: "PUT", url: `/api/v1/providers/${providerId}`, data: input });
  },
  deleteProvider(providerId: string) {
    return request<void>({ method: "DELETE", url: `/api/v1/providers/${providerId}` });
  },
  listProviderKeys(providerId = "all") {
    return request<ProviderKey[]>({ method: "GET", url: `/api/v1/providers/${providerId}/keys` });
  },
  createProviderKey(providerId: string, input: CreateProviderKeyInput) {
    return request<ProviderKey>({ method: "POST", url: `/api/v1/providers/${providerId}/keys`, data: input });
  },
  deleteProviderKey(keyId: string) {
    return request<void>({ method: "DELETE", url: `/api/v1/provider-keys/${keyId}` });
  },
  checkKey(keyId: string) {
    return request<ProviderKey>({ method: "POST", url: `/api/v1/provider-keys/${keyId}/check` });
  },
  discoverProviderModels(providerId: string, providerKeyId?: string) {
    return request<DiscoveryRun>({
      method: "POST",
      url: `/api/v1/providers/${providerId}/models/discover`,
      params: providerKeyId ? { provider_key_id: providerKeyId } : undefined,
    });
  },
  listModels() {
    return request<{ models: ModelRecord[]; discoveryRuns: DiscoveryRun[] }>({
      method: "GET",
      url: "/api/v1/models",
    });
  },
  listSuiteTargetCandidates(params?: Record<string, unknown>) {
    return request<SuiteTargetCandidates>({
      method: "GET",
      url: "/api/v1/suites/target-candidates",
      params,
    });
  },
  createManualModel(providerId: string, input: ManualModelInput) {
    return request<ModelRecord>({ method: "POST", url: `/api/v1/providers/${providerId}/models`, data: input });
  },
  triggerProbe(modelId: string) {
    return request<ModelRecord>({ method: "POST", url: `/api/v1/models/${modelId}/probe` });
  },
  listSuites() {
    return request<TestSuite[]>({ method: "GET", url: "/api/v1/suites" });
  },
  listTestCases() {
    return request<TestCase[]>({ method: "GET", url: "/api/v1/test-cases" });
  },
  createTestCase(input: CreateTestCaseInput) {
    return request<TestCase>({ method: "POST", url: "/api/v1/test-cases", data: input });
  },
  updateTestCase(testCaseId: string, input: CreateTestCaseInput) {
    return request<TestCase>({ method: "PUT", url: `/api/v1/test-cases/${testCaseId}`, data: input });
  },
  createSuite(input: SuiteMutationInput) {
    return request<TestSuite>({ method: "POST", url: "/api/v1/suites", data: input });
  },
  updateSuite(suiteId: string, input: SuiteMutationInput) {
    return request<TestSuite>({ method: "PUT", url: `/api/v1/suites/${suiteId}`, data: input });
  },
  deleteSuite(suiteId: string) {
    return request<void>({ method: "DELETE", url: `/api/v1/suites/${suiteId}` });
  },
  previewSuite(suiteId: string, input?: SuitePreviewInput) {
    if (input) {
      return request<SuitePreview>({ method: "POST", url: `/api/v1/suites/${suiteId}/preview`, data: input });
    }
    return request<SuitePreview>({ method: "GET", url: `/api/v1/suites/${suiteId}/preview` });
  },
  startSuiteRun(suiteId: string, input: StartSuiteRunInput = {}) {
    return request<RunRecord>({ method: "POST", url: `/api/v1/suites/${suiteId}/runs`, data: input });
  },
  listRuns() {
    return request<RunRecord[]>({ method: "GET", url: "/api/v1/runs", params: { limit: 30 } });
  },
  getRun(runId: string) {
    return request<RunRecord>({ method: "GET", url: `/api/v1/runs/${runId}`, params: { job_limit: 1000 } });
  },
  runAction(runId: string, action: "cancel" | "pause" | "resume") {
    return request<RunRecord>({ method: "POST", url: `/api/v1/runs/${runId}/${action}` });
  },
  listResults(params?: { runId?: string; limit?: number }) {
    return request<ResultRecord[]>({ method: "GET", url: "/api/v1/results", params });
  },
  listReports() {
    return request<{ exports: ReportExport[]; comparison: RunComparison }>({ method: "GET", url: "/api/v1/reports" });
  },
  createExport(input: CreateExportInput) {
    return request<ReportExport>({ method: "POST", url: "/api/v1/exports", data: input });
  },
};

export const platformApi = USE_MOCKS ? mockApi : realApi;
