import { useMemo, useState } from "react";
import {
  CheckCircleOutlined,
  CodeOutlined,
  DeleteOutlined,
  EditOutlined,
  EyeOutlined,
  FilterOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  ReloadOutlined,
  WarningOutlined,
} from "@ant-design/icons";
import {
  App,
  Button,
  Checkbox,
  Descriptions,
  Drawer,
  Empty,
  Form,
  Input,
  InputNumber,
  Modal,
  Select,
  Space,
  Table,
  Tag,
  Typography,
} from "antd";
import type { ColumnsType } from "antd/es/table";
import { useNavigate } from "react-router-dom";
import { LoadingState } from "../components/LoadingState";
import { PageScaffold, Panel } from "../components/PageScaffold";
import { formatCurrency } from "../lib/format";
import { platformApi } from "../api/platformApi";
import { useApiResource } from "../hooks";
import { useI18n } from "../i18n";
import type {
  AssertionKind,
  Capability,
  CreateTestCaseInput,
  ProviderSummary,
  SuiteMutationInput,
  SuitePreview,
  SuiteBlockedTarget,
  SuitePreviewTargetGroup,
  SuiteTargetCandidate,
  SuiteTargetGroup,
  TestCase,
  TestSuite,
} from "../types";

const capabilities: Capability[] = ["chat", "chat_stream", "vision", "embedding", "image", "audio", "video", "async_task", "function_tools"];

type RuntimeAwareTargetCandidate = SuiteTargetCandidate & {
  capabilityRunnable: boolean;
  capabilityReasons: string[];
  effectiveCapabilities: Capability[];
};

type SuiteFormValues = {
  name: string;
  description?: string;
  caseIds: string[];
  providerIds?: string[];
  modelIds?: string[];
  capabilities?: Capability[];
  maxConcurrency?: number;
  maxCost?: number;
  scheduleCron?: string;
};

type CaseFormValues = {
  name: string;
  description?: string;
  capability: Capability;
  timeoutMs: number;
  costWeight: number;
  tags?: string[];
  requestTemplate?: string;
  assertionKind: AssertionKind;
  assertionPath: string;
  assertionExpected?: string;
};

type RunFormValues = {
  input: string;
};

type PreviewBlockedGroup = {
  key: string;
  providerName: string;
  providerProtocol?: string;
  jobs: number;
  targets: SuiteBlockedTarget[];
};

function numericId(value: string): number | string {
  const parsed = Number(value);
  return Number.isFinite(parsed) && String(parsed) === String(value).trim() ? parsed : value;
}

function parseJSONOrText(value: string | undefined, fallback: unknown) {
  const trimmed = value?.trim();
  if (!trimmed) {
    return fallback;
  }
  try {
    return JSON.parse(trimmed);
  } catch {
    return trimmed;
  }
}

function stringifyTemplate(value: unknown) {
  if (value === undefined || value === null) {
    return undefined;
  }
  return typeof value === "string" ? value : JSON.stringify(value, null, 2);
}

function defaultTemplate(capability: Capability) {
  if (capability === "embedding") {
    return { input: "{{ runtime.input }}", encoding_format: "float" };
  }
  if (capability === "vision") {
    return {
      messages: [
        {
          role: "user",
          content: [
            { type: "text", text: "{{ runtime.input }}" },
            { type: "image_url", image_url: { url: "{{ fixture.image_url }}" } },
          ],
        },
      ],
      max_tokens: 256,
    };
  }
  if (capability === "image") {
    return { prompt: "{{ runtime.input }}", size: "1024x1024", n: 1, response_format: "url" };
  }
  if (capability === "video") {
    return { prompt: "{{ runtime.input }}", duration: 5, aspect_ratio: "16:9" };
  }
  if (capability === "audio") {
    return { input: "{{ runtime.input }}", voice: "alloy", format: "mp3" };
  }
  if (capability === "async_task") {
    return { prompt: "{{ runtime.input }}", mode: "async", poll_interval_ms: 5000 };
  }
  if (capability === "function_tools") {
    return {
      messages: [{ role: "user", content: "{{ runtime.input }}" }],
      tools: [],
      tool_choice: "auto",
      max_tokens: 256,
    };
  }
  return {
    messages: [{ role: "user", content: "{{ runtime.input }}" }],
    temperature: 0.2,
    max_tokens: 256,
  };
}

function defaultAssertion(capability: Capability): Pick<CaseFormValues, "assertionKind" | "assertionPath" | "assertionExpected"> {
  if (capability === "image") {
    return { assertionKind: "artifact_exists", assertionPath: "artifacts", assertionExpected: stringifyTemplate({ kind: "image" }) };
  }
  if (capability === "video") {
    return { assertionKind: "artifact_exists", assertionPath: "artifacts", assertionExpected: stringifyTemplate({ kind: "video" }) };
  }
  if (capability === "audio") {
    return { assertionKind: "artifact_exists", assertionPath: "artifacts", assertionExpected: stringifyTemplate({ kind: "audio" }) };
  }
  if (capability === "async_task") {
    return { assertionKind: "artifact_exists", assertionPath: "artifacts", assertionExpected: stringifyTemplate({}) };
  }
  return { assertionKind: "status_code", assertionPath: "status_code", assertionExpected: "200" };
}

function defaultCaseValues(capability: Capability = "chat"): Partial<CaseFormValues> {
  return {
    capability,
    timeoutMs: ["image", "video", "audio", "async_task"].includes(capability) ? 120000 : 45000,
    costWeight: ["image", "video", "audio", "async_task"].includes(capability) ? 2 : 1,
    requestTemplate: stringifyTemplate(defaultTemplate(capability)),
    ...defaultAssertion(capability),
  };
}

function runPromptTemplate(capability: Capability) {
  if (capability === "embedding") {
    return "用于向量检索的测试文本：模型测试平台正在检查 embedding 输出结构。";
  }
  if (capability === "image") {
    return "生成一张简洁的 1:1 测试图：白色背景，中间是蓝色圆形徽章，徽章内写着 OK，画面清晰、无水印、无多余文字。";
  }
  if (capability === "video" || capability === "async_task") {
    return "生成一个 3 秒短视频：白色背景中蓝色圆形徽章缓慢放大，徽章内写着 OK，画面稳定清晰。";
  }
  if (capability === "audio") {
    return "请用自然清晰的中文朗读一句话：模型音频能力测试正常。";
  }
  if (capability === "vision") {
    return "请简短描述输入图片，并指出最主要的可见对象。";
  }
  if (capability === "function_tools") {
    return "请调用最合适的可用工具回答一个简单状态问题，然后简短总结结果。";
  }
  return "请用一句简短的话说明当前模型可以正常响应，并保持自然语言回答。";
}

function defaultRunInput(suite: TestSuite, selectedPreview?: SuitePreview | null) {
  const previewCapability = selectedPreview?.capabilities[0];
  const suiteCapability = suite.cases[0]?.capability;
  return runPromptTemplate(previewCapability || suiteCapability || "chat");
}

function caseFormValues(testCase: TestCase): Partial<CaseFormValues> {
  const assertion = testCase.assertions?.[0];
  return {
    name: testCase.name,
    description: testCase.description,
    capability: testCase.capability,
    timeoutMs: testCase.timeoutMs || defaultCaseValues(testCase.capability).timeoutMs,
    costWeight: testCase.costWeight || defaultCaseValues(testCase.capability).costWeight,
    tags: testCase.tags || [],
    requestTemplate: stringifyTemplate(testCase.requestTemplate) || stringifyTemplate(defaultTemplate(testCase.capability)),
    assertionKind: assertion?.kind || defaultAssertion(testCase.capability).assertionKind,
    assertionPath: assertion?.path || defaultAssertion(testCase.capability).assertionPath,
    assertionExpected: stringifyTemplate(assertion?.expected) || defaultAssertion(testCase.capability).assertionExpected,
  };
}

function caseCreatePayload(values: CaseFormValues): CreateTestCaseInput {
  const tags = Object.fromEntries((values.tags || []).map((tag) => [tag, true]));
  return {
    name: values.name,
    description: values.description,
    capability: values.capability,
    requestTemplate: parseJSONOrText(values.requestTemplate, defaultTemplate(values.capability)),
    assertions: [
      {
        kind: values.assertionKind,
        path: values.assertionPath,
        expected: parseJSONOrText(values.assertionExpected, values.assertionKind === "status_code" ? 200 : ""),
      },
    ],
    timeoutMs: values.timeoutMs,
    tags,
    costWeight: values.costWeight,
    createdBy: "console",
  };
}

function suitePayload(values: SuiteFormValues): SuiteMutationInput {
  const targetSelectors: Record<string, unknown> = {};
  if (values.providerIds?.length) {
    targetSelectors.provider_ids = values.providerIds.map(numericId);
  }
  if (values.modelIds?.length) {
    targetSelectors.model_ids = values.modelIds.map(numericId);
  }
  if (values.capabilities?.length) {
    targetSelectors.capabilities = values.capabilities;
  }
  return {
    name: values.name,
    description: values.description,
    cases: values.caseIds.map((id, index) => ({ testCaseId: numericId(id), sortOrder: index + 1 })),
    targetSelectors,
    concurrencyPolicy: { maxConcurrency: values.maxConcurrency || 1 },
    budgetPolicy: { maxCost: values.maxCost || 0 },
    schedule: values.scheduleCron ? { cron: values.scheduleCron } : {},
    createdBy: "console",
  };
}

function initialSuiteValues(suite?: TestSuite | null): SuiteFormValues {
  return {
    name: suite?.name || "",
    description: suite?.description || "",
    caseIds: suite?.cases.map((testCase) => testCase.id) || [],
    providerIds: idsFromSelector(suite?.targetSelectors, "provider_ids", "providerIds", "providers"),
    modelIds: idsFromSelector(suite?.targetSelectors, "model_ids", "modelIds", "models"),
    capabilities: (suite?.targetSelectors?.capabilities as Capability[] | undefined) || [],
    maxConcurrency: suite?.concurrency || 1,
    maxCost: suite?.budgetUsd || 0,
    scheduleCron: suite?.schedule && !["Manual", "Paused"].includes(suite.schedule) ? suite.schedule : undefined,
  };
}

function idsFromSelector(selectors: Record<string, unknown> | undefined, ...keys: string[]) {
  for (const key of keys) {
    const value = selectors?.[key];
    if (Array.isArray(value)) {
      return value.map((item) => String(item));
    }
  }
  return [];
}

function capabilitiesForCases(caseIds: string[], cases: TestCase[], explicit?: Capability[]) {
  if (explicit?.length) {
    return explicit;
  }
  const selected = new Set(caseIds);
  const inferred = cases.filter((testCase) => selected.has(testCase.id)).map((testCase) => testCase.capability);
  return Array.from(new Set(inferred));
}

function candidateSearchText(candidate: SuiteTargetCandidate) {
  return [
    candidate.providerName,
    candidate.providerProtocol,
    candidate.providerBaseUrl,
    candidate.modelId,
    candidate.displayName,
    candidate.brand,
    candidate.family,
    candidate.modality,
    candidate.invocationProfile,
    candidate.adapterId,
    ...(candidate.reasons || []),
  ].join(" ").toLowerCase();
}

function groupLabel(group: SuiteTargetGroup, t: (key: string, params?: Record<string, string | number>) => string) {
  return `${t(`suites.group.${group.type}`)} · ${group.label} (${group.runnable}/${group.count})`;
}

function runtimeAwareCandidate(candidate: SuiteTargetCandidate, selectedCapabilities: Capability[]): RuntimeAwareTargetCandidate {
  const requested = new Set(selectedCapabilities);
  const effectiveCapabilities = selectedCapabilities.length > 0
    ? candidate.runtimeCapabilities.filter((capability) => requested.has(capability))
    : candidate.runtimeCapabilities;
  const catalogMatches = selectedCapabilities.length === 0 || candidate.capabilities.some((capability) => requested.has(capability));
  const capabilityRunnable = candidate.runnable && catalogMatches && effectiveCapabilities.length > 0;
  const capabilityReasons = [...(candidate.reasons || [])];
  if (catalogMatches && selectedCapabilities.length > 0 && effectiveCapabilities.length === 0) {
    capabilityReasons.unshift("selected capabilities are not supported by the current adapter runtime");
  }
  return {
    ...candidate,
    capabilityRunnable,
    capabilityReasons: Array.from(new Set(capabilityReasons)),
    effectiveCapabilities,
  };
}

function sortedTargetCandidates(candidates: RuntimeAwareTargetCandidate[]) {
  return [...candidates].sort((left, right) => {
    const provider = left.providerName.localeCompare(right.providerName);
    if (provider !== 0) return provider;
    const brand = (left.brand || "").localeCompare(right.brand || "");
    if (brand !== 0) return brand;
    const family = (left.family || "").localeCompare(right.family || "");
    if (family !== 0) return family;
    return left.modelId.localeCompare(right.modelId);
  });
}

function compactTargetSummary(items: string[] | undefined, emptyLabel: string, moreLabel: (count: number) => string) {
  if (!items?.length) {
    return <Typography.Text type="secondary">{emptyLabel}</Typography.Text>;
  }
  const visible = items.slice(0, 3);
  const hidden = items.length - visible.length;
  return (
    <Space size={4} wrap>
      {visible.map((item) => <Tag key={item}>{item}</Tag>)}
      {hidden > 0 ? <Tag>{moreLabel(hidden)}</Tag> : null}
    </Space>
  );
}

function groupModelOptions(candidates: RuntimeAwareTargetCandidate[]) {
  const groups = new Map<string, { label: string; options: Array<{ value: string; label: string }> }>();
  for (const candidate of candidates) {
    if (!candidate.capabilityRunnable) {
      continue;
    }
    const brand = candidate.brand || candidate.family || "unknown";
    const key = `${candidate.providerName}::${brand}`;
    const group = groups.get(key) || { label: `${candidate.providerName} · ${brand}`, options: [] };
    group.options.push({
      value: candidate.id,
      label: `${candidate.modelId} · ${candidate.family || candidate.modality || candidate.invocationProfile}`,
    });
    groups.set(key, group);
  }
  return Array.from(groups.values()).map((group) => ({
    ...group,
    options: group.options.sort((left, right) => left.label.localeCompare(right.label)),
  }));
}

function blockedTargetsByProvider(targets: SuiteBlockedTarget[] | undefined): PreviewBlockedGroup[] {
  const groups = new Map<string, PreviewBlockedGroup>();
  for (const target of targets || []) {
    const providerName = target.providerName || target.providerId || "unknown";
    const key = `${providerName}::${target.providerProtocol || ""}`;
    const group = groups.get(key) || {
      key,
      providerName,
      providerProtocol: target.providerProtocol,
      jobs: 0,
      targets: [],
    };
    group.jobs += 1;
    group.targets.push(target);
    groups.set(key, group);
  }
  return Array.from(groups.values()).sort((left, right) => left.providerName.localeCompare(right.providerName));
}

export function SuitesPage() {
  const { message, modal } = App.useApp();
  const { status: labels, t } = useI18n();
  const navigate = useNavigate();
  const suitesResource = useApiResource(() => platformApi.listSuites());
  const casesResource = useApiResource(() => platformApi.listTestCases());
  const providersResource = useApiResource(() => platformApi.listProviders());
  const modelsResource = useApiResource(() => platformApi.listModels());
  const targetCandidatesResource = useApiResource(() => platformApi.listSuiteTargetCandidates());
  const [selectedSuite, setSelectedSuite] = useState<TestSuite | null>(null);
  const [selectedCase, setSelectedCase] = useState<TestCase | null>(null);
  const [suiteDrawerOpen, setSuiteDrawerOpen] = useState(false);
  const [previewSuite, setPreviewSuite] = useState<TestSuite | null>(null);
  const [preview, setPreview] = useState<SuitePreview | null>(null);
  const [caseModalOpen, setCaseModalOpen] = useState(false);
  const [showBlockedTargets, setShowBlockedTargets] = useState(false);
  const [showSelectedTargetsOnly, setShowSelectedTargetsOnly] = useState(false);
  const [targetQuery, setTargetQuery] = useState("");
  const [targetGroupValue, setTargetGroupValue] = useState<string | undefined>();
  const [pendingRun, setPendingRun] = useState<{ suite: TestSuite; preview?: SuitePreview | null } | null>(null);
  const [lastCaseCapability, setLastCaseCapability] = useState<Capability>("chat");
  const [caseForm] = Form.useForm<CaseFormValues>();
  const [runForm] = Form.useForm<RunFormValues>();
  const [suiteForm] = Form.useForm<SuiteFormValues>();
  const watchedCaseIds = Form.useWatch("caseIds", suiteForm);
  const watchedCapabilities = Form.useWatch("capabilities", suiteForm);
  const watchedProviderIds = Form.useWatch("providerIds", suiteForm);
  const watchedModelIds = Form.useWatch("modelIds", suiteForm);

  const suites = suitesResource.data || [];
  const cases = casesResource.data || [];
  const providers = providersResource.data || [];
  const targetCandidates = targetCandidatesResource.data;
  const resourcesLoading = suitesResource.loading || casesResource.loading || providersResource.loading || modelsResource.loading || targetCandidatesResource.loading;

  const providerOptions = providers.map((provider: ProviderSummary) => ({ value: provider.id, label: provider.name }));
  const selectedCapabilities = capabilitiesForCases(watchedCaseIds || [], cases, watchedCapabilities || []);
  const targetCandidateModels = useMemo(() => {
    const source = targetCandidates?.models || [];
    const query = targetQuery.trim().toLowerCase();
    const selectedCapabilitySet = new Set(selectedCapabilities);
    const selectedProviderSet = new Set(watchedProviderIds || []);
    const selectedModelSet = new Set(watchedModelIds || []);
    return sortedTargetCandidates(source.map((candidate) => runtimeAwareCandidate(candidate, selectedCapabilities)).filter((candidate) => {
      if (!showBlockedTargets && !candidate.capabilityRunnable) {
        return false;
      }
      if (showSelectedTargetsOnly && !selectedModelSet.has(candidate.id)) {
        return false;
      }
      if (selectedProviderSet.size > 0 && !selectedProviderSet.has(candidate.providerId)) {
        return false;
      }
      if (selectedCapabilitySet.size > 0 && !candidate.capabilities.some((capability) => selectedCapabilitySet.has(capability))) {
        return false;
      }
      if (query && !candidateSearchText(candidate).includes(query)) {
        return false;
      }
      return true;
    }));
  }, [selectedCapabilities, showBlockedTargets, showSelectedTargetsOnly, targetCandidates?.models, targetQuery, watchedModelIds, watchedProviderIds]);
  const modelOptions = groupModelOptions(targetCandidateModels);
  const caseOptions = cases.map((testCase) => ({ value: testCase.id, label: `${testCase.name} · ${labels.capability[testCase.capability]}` }));
  const capabilityOptions = capabilities.map((value) => ({ value, label: labels.capability[value] || value }));
  const targetCandidateById = useMemo(() => {
    const map = new Map<string, SuiteTargetCandidate>();
    for (const candidate of targetCandidates?.models || []) {
      map.set(candidate.id, candidate);
    }
    return map;
  }, [targetCandidates?.models]);
  const targetGroupOptions = (targetCandidates?.groups || [])
    .filter((group) => group.modelIds.some((id) => {
      const candidate = targetCandidateById.get(id);
      return candidate ? runtimeAwareCandidate(candidate, selectedCapabilities).capabilityRunnable : false;
    }))
    .map((group) => ({ value: group.key, label: groupLabel(group, t) }));
  const selectedTargetCount = watchedModelIds?.length || 0;
  const previewTargetGroups = preview?.targetGroups || [];
  const previewBlockedGroups = blockedTargetsByProvider(preview?.blockedTargets);
  const selectModelIds = (ids: string[]) => {
    suiteForm.setFieldValue("modelIds", Array.from(new Set(ids)));
  };
  const selectAllRunnableTargets = () => {
    selectModelIds(targetCandidateModels.filter((candidate) => candidate.capabilityRunnable).map((candidate) => candidate.id));
  };
  const addTargetGroup = (groupKey: string) => {
    const group = targetCandidates?.groups.find((item) => item.key === groupKey);
    if (!group) {
      return;
    }
    const runnableIDs = group.modelIds.filter((id) => {
      const candidate = targetCandidateById.get(id);
      return candidate ? runtimeAwareCandidate(candidate, selectedCapabilities).capabilityRunnable : false;
    });
    selectModelIds([...(watchedModelIds || []), ...runnableIDs]);
    setTargetGroupValue(undefined);
  };
  const targetCandidateColumns: ColumnsType<RuntimeAwareTargetCandidate> = [
    {
      title: t("common.model"),
      dataIndex: "modelId",
      width: 260,
      render: (_, candidate) => (
        <Space direction="vertical" size={0}>
          <Typography.Text strong>{candidate.modelId}</Typography.Text>
          <Typography.Text className="table-subtext" type="secondary">{candidate.providerName} · {candidate.brand || "-"} · {candidate.family || "-"}</Typography.Text>
        </Space>
      ),
    },
    {
      title: t("suites.runtimeCapabilities"),
      dataIndex: "runtimeCapabilities",
      width: 220,
      render: (_, candidate) => (
        <Space size={4} wrap>
          {candidate.effectiveCapabilities.map((capability) => <Tag key={capability}>{labels.capability[capability]}</Tag>)}
          {!candidate.effectiveCapabilities.length ? <Tag color="warning">{t("suites.none")}</Tag> : null}
        </Space>
      ),
    },
    {
      title: t("suites.autoProfile"),
      dataIndex: "invocationProfile",
      width: 220,
      render: (_, candidate) => (
        <Space direction="vertical" size={0}>
          <Typography.Text>{candidate.invocationProfile}</Typography.Text>
          <Typography.Text className="table-subtext" type="secondary">{candidate.providerProtocol}</Typography.Text>
        </Space>
      ),
    },
    {
      title: t("common.status"),
      dataIndex: "runnable",
      width: 130,
      render: (_, candidate) => candidate.capabilityRunnable ? <Tag icon={<CheckCircleOutlined />} color="success">{t("suites.runnable")}</Tag> : <Tag icon={<WarningOutlined />} color="warning">{t("suites.blocked")}</Tag>,
    },
    {
      title: t("suites.blockedReason"),
      dataIndex: "reasons",
      render: (_, candidate) => candidate.capabilityReasons.length ? <Typography.Text type="secondary">{candidate.capabilityReasons.slice(0, 2).join("; ")}</Typography.Text> : "-",
    },
  ];

  const reloadSuitesAndCases = async () => {
    await Promise.all([suitesResource.reload(), casesResource.reload()]);
  };

  const applyCaseCapabilityDefaults = (nextCapability: Capability, previousCapability: Capability) => {
    const current = caseForm.getFieldsValue();
    const nextDefaults = defaultCaseValues(nextCapability);
    const previousDefaults = defaultCaseValues(previousCapability);
    const patch: Partial<CaseFormValues> = {};
    const maybeApply = <K extends keyof CaseFormValues>(field: K) => {
      const currentValue = current[field];
      const previousValue = previousDefaults[field];
      if (currentValue === undefined || currentValue === "" || currentValue === previousValue) {
        patch[field] = nextDefaults[field] as CaseFormValues[K];
      }
    };

    maybeApply("requestTemplate");
    maybeApply("assertionKind");
    maybeApply("assertionPath");
    maybeApply("assertionExpected");
    maybeApply("timeoutMs");
    maybeApply("costWeight");

    if (Object.keys(patch).length > 0) {
      caseForm.setFieldsValue(patch);
    }
    setLastCaseCapability(nextCapability);
  };

  const openCaseModal = () => {
    const defaults = defaultCaseValues("chat");
    setSelectedCase(null);
    caseForm.resetFields();
    caseForm.setFieldsValue(defaults);
    setLastCaseCapability("chat");
    setCaseModalOpen(true);
  };

  const openCaseEditor = (testCase: TestCase) => {
    setSelectedCase(testCase);
    caseForm.resetFields();
    caseForm.setFieldsValue(caseFormValues(testCase));
    setLastCaseCapability(testCase.capability);
    setCaseModalOpen(true);
  };

  const openSuiteDrawer = (suite?: TestSuite) => {
    setSelectedSuite(suite || null);
    suiteForm.setFieldsValue(initialSuiteValues(suite));
    setTargetQuery("");
    setShowBlockedTargets(false);
    setSuiteDrawerOpen(true);
  };

  const handlePreview = async (suite: TestSuite) => {
    const response = await platformApi.previewSuite(suite.id);
    setPreviewSuite(suite);
    setPreview(response.data);
  };

  const handleStartRun = async (suite: TestSuite, selectedPreview?: SuitePreview | null) => {
    if (selectedPreview && selectedPreview.jobs <= 0) {
      message.warning(t("suites.noPreviewJobs"));
      return;
    }
    setPendingRun({ suite, preview: selectedPreview });
    runForm.setFieldsValue({ input: defaultRunInput(suite, selectedPreview) });
  };

  const submitRun = async () => {
    if (!pendingRun) {
      return;
    }
    const values = await runForm.validateFields();
    const response = await platformApi.startSuiteRun(pendingRun.suite.id, {
      name: `${pendingRun.suite.name} manual run`,
      initiatedBy: "console",
      previewId: pendingRun.preview?.previewId,
      runtime: { input: values.input },
    });
    message.success(t("suites.runStarted", { id: response.data.id }));
    setPendingRun(null);
    runForm.resetFields();
    navigate("/runs");
  };

  const handleDeleteSuite = (suite: TestSuite) => {
    modal.confirm({
      title: t("suites.deleteConfirmTitle"),
      content: t("suites.deleteConfirmContent", { name: suite.name }),
      okText: t("common.delete"),
      okButtonProps: { danger: true },
      cancelText: t("common.cancel"),
      onOk: async () => {
        await platformApi.deleteSuite(suite.id);
        message.success(t("suites.deleted"));
        await suitesResource.reload();
      },
    });
  };

  const suiteColumns: ColumnsType<TestSuite> = [
    { title: t("common.suite"), dataIndex: "name", width: 240 },
    {
      title: t("common.status"),
      dataIndex: "status",
      width: 110,
      render: (status) => <Tag color={status === "active" ? "success" : "default"}>{status}</Tag>,
    },
    { title: t("tabs.cases"), dataIndex: "cases", width: 90, render: (items: TestCase[]) => items.length },
    {
      title: t("common.providers"),
      dataIndex: "targetProviders",
      render: (items: string[]) => compactTargetSummary(items, t("suites.allActiveProviders"), (count) => t("suites.moreTargets", { count })),
    },
    {
      title: t("common.models"),
      dataIndex: "targetModels",
      render: (items: string[]) => compactTargetSummary(items, t("suites.allMatchingModels"), (count) => t("suites.moreTargets", { count })),
    },
    { title: t("suites.concurrency"), dataIndex: "concurrency", width: 120 },
    { title: t("suites.budget"), dataIndex: "budgetUsd", width: 110, render: formatCurrency },
    { title: t("suites.schedule"), dataIndex: "schedule", width: 160 },
    {
      title: t("common.actions"),
      key: "actions",
      width: 310,
      render: (_, suite) => (
        <Space wrap>
          <Button size="small" icon={<EditOutlined />} onClick={() => openSuiteDrawer(suite)}>
            {t("common.edit")}
          </Button>
          <Button size="small" icon={<EyeOutlined />} onClick={() => handlePreview(suite)}>
            {t("common.preview")}
          </Button>
          <Button size="small" type="primary" icon={<PlayCircleOutlined />} onClick={() => handleStartRun(suite)}>
            {t("suites.startRun")}
          </Button>
          <Button size="small" danger icon={<DeleteOutlined />} onClick={() => handleDeleteSuite(suite)}>
            {t("common.delete")}
          </Button>
        </Space>
      ),
    },
  ];

  const caseColumns: ColumnsType<TestCase> = [
    { title: t("common.case"), dataIndex: "name", width: 240 },
    {
      title: t("common.capability"),
      dataIndex: "capability",
      width: 140,
      render: (capability: Capability) => <Tag>{labels.capability[capability] || capability}</Tag>,
    },
    { title: t("suites.fixtures"), dataIndex: "fixtureCount", width: 100 },
    { title: t("suites.assertions"), dataIndex: "assertionCount", width: 110 },
    { title: t("suites.timeout"), dataIndex: "timeoutMs", width: 110, render: (value) => `${Math.round(value / 1000)}s` },
    {
      title: t("suites.tags"),
      dataIndex: "tags",
      render: (tags: string[]) => (
        <Space size={4} wrap>
          {(tags || []).map((tag) => <Tag key={tag}>{tag}</Tag>)}
        </Space>
      ),
    },
    {
      title: t("common.actions"),
      key: "actions",
      width: 100,
      render: (_, testCase) => (
        <Button size="small" icon={<EditOutlined />} onClick={() => openCaseEditor(testCase)}>
          {t("common.edit")}
        </Button>
      ),
    },
  ];

  if (resourcesLoading || !suitesResource.data || !casesResource.data || !providersResource.data || !modelsResource.data) {
    return <LoadingState />;
  }

  return (
    <PageScaffold
      title={t("page.suites.title")}
      description={t("page.suites.description")}
      actions={(
        <>
          <Button icon={<ReloadOutlined />} onClick={() => void Promise.all([suitesResource.reload(), casesResource.reload(), providersResource.reload(), modelsResource.reload()])}>
            {t("common.refresh")}
          </Button>
          <Button icon={<PlusOutlined />} onClick={() => openSuiteDrawer()}>
            {t("suites.newSuite")}
          </Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={openCaseModal}>
            {t("suites.newCase")}
          </Button>
        </>
      )}
    >
      <Panel>
        <div className="panel-title-row">
          <Typography.Title level={4}>{t("page.suites.title")}</Typography.Title>
          <Typography.Text type="secondary">{t("suites.previewHint")}</Typography.Text>
        </div>
        <Table rowKey="id" size="small" columns={suiteColumns} dataSource={suites} scroll={{ x: 1280 }} pagination={false} />
      </Panel>

      <Panel>
        <div className="panel-title-row">
          <Typography.Title level={4}>{t("suites.caseLibrary")}</Typography.Title>
          <Button size="small" icon={<CodeOutlined />} onClick={openCaseModal}>
            {t("suites.newCase")}
          </Button>
        </div>
        <Table
          rowKey="id"
          size="small"
          columns={caseColumns}
          dataSource={cases}
          scroll={{ x: 920 }}
          pagination={{ pageSize: 8 }}
          locale={{ emptyText: <Empty description={t("suites.noCases")} image={Empty.PRESENTED_IMAGE_SIMPLE} /> }}
        />
      </Panel>

      <Drawer
        title={selectedSuite ? t("suites.suiteEditor", { name: selectedSuite.name }) : t("suites.newSuite")}
        open={suiteDrawerOpen}
        onClose={() => setSuiteDrawerOpen(false)}
        width={1040}
        destroyOnHidden
        extra={(
          <Space>
            <Button onClick={() => setSuiteDrawerOpen(false)}>{t("common.cancel")}</Button>
            <Button
              type="primary"
              onClick={async () => {
                const values = await suiteForm.validateFields();
                const payload = suitePayload(values);
                if (selectedSuite) {
                  await platformApi.updateSuite(selectedSuite.id, payload);
                  message.success(t("suites.draftSaved"));
                } else {
                  await platformApi.createSuite(payload);
                  message.success(t("suites.suiteCreated"));
                }
                setSuiteDrawerOpen(false);
                await reloadSuitesAndCases();
              }}
            >
              {t("common.save")}
            </Button>
          </Space>
        )}
      >
        <Form form={suiteForm} layout="vertical" initialValues={initialSuiteValues(selectedSuite)}>
          <Form.Item name="name" label={t("suites.suiteName")} rules={[{ required: true, message: t("suites.suiteNameRequired") }]}>
            <Input />
          </Form.Item>
          <Form.Item name="description" label={t("common.details")}>
            <Input.TextArea rows={2} />
          </Form.Item>
          <Form.Item name="caseIds" label={t("suites.selectCases")} rules={[{ required: true, message: t("suites.selectCasesRequired") }]}>
            <Select
              mode="multiple"
              optionFilterProp="label"
              options={caseOptions}
              placeholder={t("suites.selectCasesPlaceholder")}
            />
          </Form.Item>
          <Space align="start" size={12} wrap>
            <Form.Item name="providerIds" label={t("suites.targetProviders")}>
              <Select mode="multiple" optionFilterProp="label" options={providerOptions} style={{ minWidth: 240 }} />
            </Form.Item>
          </Space>
          <Form.Item name="capabilities" label={t("common.capabilities")}>
            <Select mode="multiple" options={capabilityOptions} />
          </Form.Item>
          <Panel>
            <Space direction="vertical" style={{ width: "100%" }} size={12}>
              <div className="panel-title-row">
                <Space direction="vertical" size={0}>
                  <Typography.Title level={5}>{t("suites.targetBuilder")}</Typography.Title>
                  <Typography.Text type="secondary">{t("suites.targetBuilderHint")}</Typography.Text>
                </Space>
                <Space wrap>
                  <Tag color="processing">{t("suites.selectedTargets", { count: selectedTargetCount })}</Tag>
                  <Tag>{t("suites.runnableTargets", { runnable: targetCandidates?.summary.runnable || 0, blocked: targetCandidates?.summary.blocked || 0 })}</Tag>
                </Space>
              </div>
              <Space wrap>
                <Input
                  prefix={<FilterOutlined />}
                  placeholder={t("models.searchPlaceholder")}
                  value={targetQuery}
                  onChange={(event) => setTargetQuery(event.target.value)}
                  allowClear
                  style={{ width: 320 }}
                />
                <Checkbox checked={showBlockedTargets} onChange={(event) => setShowBlockedTargets(event.target.checked)}>
                  {t("suites.showBlocked")}
                </Checkbox>
                <Checkbox checked={showSelectedTargetsOnly} onChange={(event) => setShowSelectedTargetsOnly(event.target.checked)}>
                  {t("suites.showSelectedOnly")}
                </Checkbox>
                <Select
                  placeholder={t("suites.bulkGroups")}
                  options={targetGroupOptions}
                  value={targetGroupValue}
                  onChange={(value) => {
                    setTargetGroupValue(value);
                    if (value) {
                      addTargetGroup(value);
                    }
                  }}
                  showSearch
                  optionFilterProp="label"
                  style={{ width: 300 }}
                />
                <Button onClick={selectAllRunnableTargets}>{t("suites.selectRunnable")}</Button>
                <Button onClick={() => selectModelIds([])}>{t("suites.clearTargets")}</Button>
              </Space>
              <Form.Item name="modelIds" label={t("suites.targetModels")}>
                <Select
                  mode="multiple"
                  optionFilterProp="label"
                  options={modelOptions}
                  placeholder={t("suites.targetModels")}
                />
              </Form.Item>
              <Table
                rowKey="id"
                size="small"
                rowSelection={{
                  selectedRowKeys: watchedModelIds || [],
                  onChange: (keys) => selectModelIds(keys.map(String)),
                  getCheckboxProps: (candidate) => ({ disabled: !candidate.capabilityRunnable }),
                }}
                columns={targetCandidateColumns}
                dataSource={targetCandidateModels}
                pagination={{ pageSize: 8 }}
                scroll={{ x: 980 }}
                locale={{ emptyText: <Empty description={t("suites.noCandidates")} image={Empty.PRESENTED_IMAGE_SIMPLE} /> }}
              />
            </Space>
          </Panel>
          <Space align="start" size={12} wrap>
            <Form.Item name="maxConcurrency" label={t("suites.concurrency")}>
              <InputNumber min={1} max={128} />
            </Form.Item>
            <Form.Item name="maxCost" label={t("suites.budgetUsd")}>
              <InputNumber min={0} prefix="$" />
            </Form.Item>
            <Form.Item name="scheduleCron" label={t("suites.schedule")}>
              <Input placeholder="0 9 * * *" />
            </Form.Item>
          </Space>
          <Typography.Text type="secondary">{t("suites.versionWarningText")}</Typography.Text>
        </Form>
      </Drawer>

      <Drawer title={t("suites.expansionPreview")} open={Boolean(preview)} onClose={() => setPreview(null)} width={920}>
        {preview ? (
          <Space direction="vertical" style={{ width: "100%" }} size={16}>
            <Descriptions bordered column={1} size="small">
              <Descriptions.Item label={t("suites.runnableJobs")}>{preview.jobs}</Descriptions.Item>
              <Descriptions.Item label={t("suites.rawJobs")}>{preview.rawJobs ?? preview.jobs}</Descriptions.Item>
              <Descriptions.Item label={t("suites.blockedJobs")}>{preview.blockedJobs ?? 0}</Descriptions.Item>
              <Descriptions.Item label={t("suites.targetProviders")}>{preview.targetProviders}</Descriptions.Item>
              <Descriptions.Item label={t("suites.targetKeys")}>{preview.targetKeys}</Descriptions.Item>
              <Descriptions.Item label={t("suites.targetModels")}>{preview.targetModels}</Descriptions.Item>
              <Descriptions.Item label={t("common.capabilities")}>
                <Space size={4} wrap>{preview.capabilities.map((capability) => <Tag key={capability}>{labels.capability[capability]}</Tag>)}</Space>
              </Descriptions.Item>
              <Descriptions.Item label={t("suites.mediaTasks")}>{preview.mediaTasks}</Descriptions.Item>
              <Descriptions.Item label={t("suites.estimatedCost")}>{formatCurrency(preview.estimatedCostUsd)}</Descriptions.Item>
            </Descriptions>
            {preview.warnings?.length ? (
              <Space direction="vertical" size={4}>
                {preview.warnings.map((warning) => <Tag key={warning} color="warning">{warning}</Tag>)}
              </Space>
            ) : null}
            {previewTargetGroups.length ? (
              <Space direction="vertical" style={{ width: "100%" }} size={8}>
                <Typography.Text strong>{t("suites.previewByProvider")}</Typography.Text>
                <Table
                  rowKey={(row) => row.providerId || row.providerName}
                  size="small"
                  pagination={false}
                  dataSource={previewTargetGroups}
                  expandable={{
                    expandedRowRender: (group: SuitePreviewTargetGroup) => (
                      <Table
                        rowKey={(row) => row.modelRecordId || row.modelId}
                        size="small"
                        pagination={false}
                        dataSource={group.models}
                        columns={[
                          {
                            title: t("common.model"),
                            dataIndex: "modelId",
                            render: (_, model) => (
                              <Space direction="vertical" size={0}>
                                <Typography.Text strong>{model.modelId}</Typography.Text>
                                <Typography.Text className="table-subtext" type="secondary">{[model.brand, model.family].filter(Boolean).join(" · ") || model.displayName || "-"}</Typography.Text>
                              </Space>
                            ),
                          },
                          {
                            title: t("common.capabilities"),
                            dataIndex: "capabilities",
                            render: (_, model) => (
                              <Space size={4} wrap>
                                {(model.capabilities || []).map((item) => <Tag key={item.capability}>{labels.capability[item.capability] || item.capability} × {item.jobs}</Tag>)}
                              </Space>
                            ),
                          },
                          { title: t("suites.runnableJobs"), dataIndex: "jobs", width: 120 },
                          { title: t("common.cost"), dataIndex: "estimatedCost", width: 120, render: (value: number) => formatCurrency(value || 0) },
                        ]}
                      />
                    ),
                    defaultExpandAllRows: previewTargetGroups.length <= 3,
                  }}
                  columns={[
                    {
                      title: t("common.provider"),
                      dataIndex: "providerName",
                      render: (_, group) => (
                        <Space direction="vertical" size={0}>
                          <Typography.Text strong>{group.providerName}</Typography.Text>
                          <Typography.Text className="table-subtext" type="secondary">{group.providerProtocol} · {group.providerBaseUrl || "-"}</Typography.Text>
                        </Space>
                      ),
                    },
                    { title: t("common.models"), dataIndex: "models", width: 110, render: (models: SuitePreviewTargetGroup["models"]) => models.length },
                    { title: t("suites.runnableJobs"), dataIndex: "jobs", width: 120 },
                    { title: t("common.cost"), dataIndex: "estimatedCost", width: 120, render: (value: number) => formatCurrency(value || 0) },
                  ]}
                />
              </Space>
            ) : preview.sampleJobs?.length ? (
              <Table
                rowKey={(row) => `${row.testCaseId}-${row.modelId}-${row.capability}`}
                size="small"
                pagination={false}
                dataSource={preview.sampleJobs}
                columns={[
	                  { title: t("common.case"), dataIndex: "caseName", render: (value, row) => value || row.testCaseId || "-" },
                  { title: t("common.model"), dataIndex: "modelId" },
                  { title: t("common.capability"), dataIndex: "capability", render: (value: Capability) => <Tag>{labels.capability[value] || value}</Tag> },
                  { title: t("common.cost"), dataIndex: "estimatedCost", render: (value: number) => formatCurrency(value || 0) },
                ]}
              />
            ) : null}
            {previewBlockedGroups.length ? (
              <Space direction="vertical" style={{ width: "100%" }} size={8}>
                <Typography.Text strong>{t("suites.blockedTargets")}</Typography.Text>
                <Table
                  rowKey={(row) => row.key}
                  size="small"
                  pagination={false}
                  dataSource={previewBlockedGroups}
                  expandable={{
                    expandedRowRender: (group: PreviewBlockedGroup) => (
                      <Table
                        rowKey={(row) => `${String(row.testCaseId)}-${String(row.providerId)}-${String(row.modelRecordId)}-${String(row.capability)}`}
                        size="small"
                        pagination={false}
                        dataSource={group.targets}
                        columns={[
	                          { title: t("common.case"), dataIndex: "caseName", width: 160, render: (value, row) => value || row.testCaseId || "-" },
                          { title: t("common.model"), dataIndex: "modelId", width: 220 },
                          { title: t("common.capability"), dataIndex: "capability", width: 130, render: (value: Capability) => <Tag color="warning">{labels.capability[value] || value}</Tag> },
                          { title: t("suites.blockedReason"), dataIndex: "reason" },
                        ]}
                      />
                    ),
                  }}
                  columns={[
                    { title: t("common.provider"), dataIndex: "providerName" },
                    { title: t("common.models"), dataIndex: "targets", width: 110, render: (targets: SuiteBlockedTarget[]) => new Set(targets.map((target) => target.modelId || target.modelRecordId)).size },
                    { title: t("suites.blockedJobs"), dataIndex: "jobs", width: 120 },
                    { title: t("common.status"), dataIndex: "providerProtocol", width: 170, render: (value: string) => <Tag color="warning">{value || t("common.unknown")}</Tag> },
                  ]}
                />
              </Space>
            ) : null}
            <Button
              type="primary"
              icon={<PlayCircleOutlined />}
              disabled={!previewSuite || preview.jobs <= 0}
              onClick={async () => {
                if (previewSuite) {
                  await handleStartRun(previewSuite, preview);
                }
              }}
            >
              {t("suites.startRun")}
            </Button>
          </Space>
        ) : null}
      </Drawer>

      <Modal
        title={selectedCase ? t("suites.caseEditorFor", { name: selectedCase.name }) : t("suites.caseEditor")}
        open={caseModalOpen}
        onCancel={() => {
          setCaseModalOpen(false);
          setSelectedCase(null);
          caseForm.resetFields();
        }}
        onOk={async () => {
          const values = await caseForm.validateFields();
          if (selectedCase) {
            await platformApi.updateTestCase(selectedCase.id, caseCreatePayload(values));
            message.success(t("suites.caseUpdated"));
          } else {
            await platformApi.createTestCase(caseCreatePayload(values));
            message.success(t("suites.caseCreated"));
          }
          setCaseModalOpen(false);
          setSelectedCase(null);
          caseForm.resetFields();
          await reloadSuitesAndCases();
        }}
        okText={selectedCase ? t("common.save") : t("common.create")}
        destroyOnHidden
      >
        <Form form={caseForm} layout="vertical" initialValues={defaultCaseValues("chat")}>
          <Form.Item name="name" label={t("suites.caseName")} rules={[{ required: true, message: t("suites.caseNameRequired") }]}>
            <Input placeholder="Chat basic completion" />
          </Form.Item>
          <Form.Item name="description" label={t("common.details")}>
            <Input.TextArea rows={2} />
          </Form.Item>
          <Form.Item name="capability" label={t("common.capability")} rules={[{ required: true }]}>
            <Select
              options={capabilityOptions}
              onChange={(value: Capability) => applyCaseCapabilityDefaults(value, lastCaseCapability)}
            />
          </Form.Item>
          <Space align="start" size={12} wrap>
            <Form.Item name="timeoutMs" label={t("providers.timeoutMs")}>
              <InputNumber min={1000} step={1000} />
            </Form.Item>
            <Form.Item name="costWeight" label={t("suites.costWeight")}>
              <InputNumber min={0.1} step={0.1} />
            </Form.Item>
          </Space>
          <Form.Item name="tags" label={t("suites.tags")}>
            <Select mode="tags" />
          </Form.Item>
          <Form.Item name="requestTemplate" label={t("suites.requestTemplate")}>
            <Input.TextArea rows={6} placeholder={stringifyTemplate(defaultTemplate("chat"))} />
          </Form.Item>
          <Space align="start" size={12} wrap>
            <Form.Item name="assertionKind" label={t("suites.assertionKind")}>
              <Select options={["contains", "regex", "json_path", "json_schema", "usage_field", "artifact_exists", "status_code", "error_class"].map((value) => ({ value, label: value }))} />
            </Form.Item>
            <Form.Item name="assertionPath" label={t("suites.assertionPath")}>
              <Input />
            </Form.Item>
          </Space>
          <Form.Item name="assertionExpected" label={t("suites.assertionExpected")}>
            <Input />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={t("suites.runPromptTitle")}
        open={Boolean(pendingRun)}
        onCancel={() => {
          setPendingRun(null);
          runForm.resetFields();
        }}
        onOk={submitRun}
        okText={t("suites.startRun")}
        destroyOnHidden
      >
        <Form form={runForm} layout="vertical">
          {pendingRun ? (
            <Space direction="vertical" style={{ width: "100%" }} size={12}>
              <Typography.Text type="secondary">
                {t("suites.runPromptHint", { suite: pendingRun.suite.name })}
              </Typography.Text>
              {pendingRun.preview?.previewId ? <Tag color="processing">{t("suites.previewSnapshot", { id: pendingRun.preview.previewId })}</Tag> : null}
              <Form.Item name="input" label={t("suites.runtimeInput")} rules={[{ required: true, message: t("suites.runtimeInputRequired") }]}>
                <Input.TextArea rows={6} autoFocus />
              </Form.Item>
            </Space>
          ) : null}
        </Form>
      </Modal>
    </PageScaffold>
  );
}
