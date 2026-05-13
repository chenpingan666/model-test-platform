import { useMemo, useState } from "react";
import { EyeOutlined, PlusOutlined, ReloadOutlined, ThunderboltOutlined } from "@ant-design/icons";
import { App, Button, Descriptions, Drawer, Form, Input, InputNumber, Modal, Progress, Select, Space, Table, Tag, Tooltip, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { LoadingState } from "../components/LoadingState";
import { MetricStrip } from "../components/MetricStrip";
import { PageScaffold, Panel } from "../components/PageScaffold";
import { platformApi } from "../api/platformApi";
import { useApiResource } from "../hooks";
import { useI18n } from "../i18n";
import type { Capability, CapabilityConfidence, DiscoveryRun, ManualModelInput, ModelCapability, ModelRecord } from "../types";

const capabilities: Capability[] = ["chat", "chat_stream", "vision", "embedding", "image", "audio", "video", "function_tools"];
const modalities = ["text", "vision", "image", "audio", "video", "embedding", "tool"] as const;
const statusFilters = ["available", "manual", "stale", "removed"] as const;
const confidenceFilters: CapabilityConfidence[] = ["probed", "declared", "heuristic", "manual", "failed"];
type ModelModality = typeof modalities[number];
type SortMode = "model" | "provider" | "brand" | "family" | "capabilityCount" | "probedCount";

interface ClassifiedModel extends ModelRecord {
  brand: string;
  familyName: string;
  primaryModality: ModelModality;
  supportedCapabilities: ModelCapability[];
  capabilityCount: number;
  probedCount: number;
}

const brandRules: Array<[string, RegExp]> = [
  ["OpenAI", /(^gpt-|^o[1345]-|^sora|dall[-_]?e|codex)/i],
  ["Anthropic", /claude/i],
  ["Google", /(^gemini|veo|imagen|nano[-_]?banana|palm|bison)/i],
  ["DeepSeek", /deepseek/i],
  ["Qwen", /(^qwen|qwq|qvq|tongyi)/i],
  ["ByteDance", /(doubao|seedream|seedance|skylark)/i],
  ["xAI", /grok/i],
  ["Meta", /(llama|codellama)/i],
  ["Mistral", /(mistral|mixtral|codestral|magistral)/i],
  ["Moonshot", /(moonshot|kimi)/i],
  ["Zhipu", /(^glm|chatglm)/i],
  ["Kling", /kling/i],
  ["Runway", /runway/i],
  ["Suno", /(suno|chirp)/i],
  ["MiniMax", /minimax/i],
  ["Baichuan", /baichuan/i],
  ["Yi", /(^yi-|yi-)/i],
];

function normalizeModelId(model: ModelRecord) {
  return `${model.modelId} ${model.displayName || ""} ${model.owner || ""}`.toLowerCase();
}

function classifyBrand(model: ModelRecord) {
  const text = normalizeModelId(model);
  const owner = model.owner?.trim();
  if (owner && owner.length <= 32) {
    const normalizedOwner = owner.toLowerCase();
    if (["openai", "anthropic", "google", "deepseek", "qwen", "xai", "meta", "mistral"].includes(normalizedOwner)) {
      return owner.charAt(0).toUpperCase() + owner.slice(1);
    }
  }
  return brandRules.find(([, pattern]) => pattern.test(text))?.[0] || "Other";
}

function classifyFamily(model: ModelRecord) {
  if (model.family) {
    return model.family;
  }
  const id = model.modelId.toLowerCase();
  const patterns = [
    /^(gpt-\d+(?:\.\d+)?)/,
    /^(o\d+(?:-[a-z]+)?)/,
    /^(claude-[a-z]+-\d+(?:-\d+)?)/,
    /^(gemini-\d+(?:\.\d+)?)/,
    /^(qwen\d*(?:\.\d+)?)/,
    /^(deepseek-[a-z0-9]+)/,
    /^(doubao-[a-z0-9.-]+)/,
    /^(glm-\d+(?:\.\d+)?)/,
    /^(grok-\d+)/,
    /^(llama-\d+(?:\.\d+)?)/,
  ];
  for (const pattern of patterns) {
    const match = id.match(pattern);
    if (match) {
      return match[1];
    }
  }
  return id.split(/[:/_]/)[0].split("-").slice(0, 2).join("-") || "unknown";
}

function classifyModality(model: ModelRecord): ModelModality {
  const supported = new Set(model.capabilities.filter((item) => item.supported).map((item) => item.capability));
  const text = normalizeModelId(model);
  if (supported.has("video") || /(video|veo|sora|kling|runway|seedance)/i.test(text)) return "video";
  if (supported.has("image") || /(image|imagen|dall|seedream|midjourney)/i.test(text)) return "image";
  if (supported.has("audio") || /(audio|speech|tts|whisper|suno|chirp)/i.test(text)) return "audio";
  if (supported.has("embedding") || /embed/i.test(text)) return "embedding";
  if (supported.has("vision") || /(vision|vl|visual)/i.test(text)) return "vision";
  if (supported.has("function_tools")) return "tool";
  return "text";
}

function classifyModel(model: ModelRecord): ClassifiedModel {
  const supportedCapabilities = model.capabilities.filter((item) => item.supported);
  return {
    ...model,
    brand: classifyBrand(model),
    familyName: classifyFamily(model),
    primaryModality: classifyModality(model),
    supportedCapabilities,
    capabilityCount: supportedCapabilities.length,
    probedCount: model.capabilities.filter((item) => item.confidence === "probed").length,
  };
}

function countBy<T extends string>(items: T[]) {
  return items.reduce<Record<T, number>>((acc, item) => {
    acc[item] = (acc[item] || 0) + 1;
    return acc;
  }, {} as Record<T, number>);
}

function CapabilityCell({ capability, onOpen }: { capability?: ModelCapability; onOpen: () => void }) {
  const { status: labels, t } = useI18n();
  if (!capability) {
    return <Tag>{t("common.unknown")}</Tag>;
  }
  const color = capability.supported ? (capability.confidence === "probed" ? "success" : "processing") : "error";
  return (
    <Tooltip title={`${capability.source}: ${capability.evidence}`}>
      <Tag className="matrix-cell" color={color} onClick={onOpen}>
        {labels.confidence[capability.confidence]}
      </Tag>
    </Tooltip>
  );
}

export function ModelsPage() {
  const { message } = App.useApp();
  const { status: labels, t } = useI18n();
  const { data, loading, reload } = useApiResource(() => platformApi.listModels());
  const providersResource = useApiResource(() => platformApi.listProviders());
  const [selectedCapability, setSelectedCapability] = useState<{ model: ModelRecord; capability: ModelCapability } | null>(null);
  const [manualModalOpen, setManualModalOpen] = useState(false);
  const [creatingModel, setCreatingModel] = useState(false);
  const [search, setSearch] = useState("");
  const [providerFilter, setProviderFilter] = useState<string>("all");
  const [brandFilter, setBrandFilter] = useState<string>("all");
  const [modalityFilter, setModalityFilter] = useState<string>("all");
  const [capabilityFilter, setCapabilityFilter] = useState<string>("all");
  const [confidenceFilter, setConfidenceFilter] = useState<string>("all");
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [sortMode, setSortMode] = useState<SortMode>("brand");
  const [manualForm] = Form.useForm();

  const openManualModal = () => {
    manualForm.setFieldsValue({
      providerId: providersResource.data?.[0]?.id,
      status: "active",
      modalities: ["text"],
      capabilities: ["chat"],
      pricing: { currency: "USD" },
    });
    setManualModalOpen(true);
  };

  const createManualModel = async () => {
    const values = await manualForm.validateFields();
    const pricing: ManualModelInput["pricing"] = {};
    if (values.pricing?.currency) {
      pricing.currency = values.pricing.currency;
    }
    for (const key of ["inputTokenUnitPrice", "outputTokenUnitPrice", "imageUnitPrice", "audioSecondUnitPrice", "videoSecondUnitPrice"] as const) {
      if (typeof values.pricing?.[key] === "number") {
        pricing[key] = values.pricing[key];
      }
    }
    const input: ManualModelInput = {
      externalModelId: values.externalModelId,
      displayName: values.displayName,
      owner: values.owner,
      family: values.family,
      status: values.status,
      adapterOverride: values.adapterOverride,
      contextWindow: values.contextWindow,
      modalities: values.modalities,
      capabilities: values.capabilities,
      pricing: ["inputTokenUnitPrice", "outputTokenUnitPrice", "imageUnitPrice", "audioSecondUnitPrice", "videoSecondUnitPrice"].some((key) => typeof pricing[key as keyof typeof pricing] === "number") ? pricing : undefined,
    };
    setCreatingModel(true);
    try {
      await platformApi.createManualModel(values.providerId, input);
      message.success(t("models.created", { model: values.externalModelId }));
      setManualModalOpen(false);
      manualForm.resetFields();
      await reload();
    } catch {
      // The API client already surfaces the request error with its request id.
    } finally {
      setCreatingModel(false);
    }
  };

  const classifiedModels = useMemo(() => (data?.models || []).map(classifyModel), [data?.models]);
  const providerOptions = useMemo(
    () => Array.from(new Map(classifiedModels.map((model) => [model.providerId, model.providerName])).entries())
      .sort((a, b) => a[1].localeCompare(b[1]))
      .map(([value, label]) => ({ value, label })),
    [classifiedModels],
  );
  const brandOptions = useMemo(() => Array.from(new Set(classifiedModels.map((model) => model.brand))).sort(), [classifiedModels]);
  const familyCounts = useMemo(() => countBy(classifiedModels.map((model) => model.familyName)), [classifiedModels]);
  const brandCounts = useMemo(() => countBy(classifiedModels.map((model) => model.brand)), [classifiedModels]);
  const modalityCounts = useMemo(() => countBy(classifiedModels.map((model) => model.primaryModality)), [classifiedModels]);
  const topFamilies = useMemo(
    () => Object.entries(familyCounts).sort((a, b) => b[1] - a[1]).slice(0, 12),
    [familyCounts],
  );
  const filteredModels = useMemo(() => {
    const query = search.trim().toLowerCase();
    const filtered = classifiedModels.filter((model) => {
      if (providerFilter !== "all" && model.providerId !== providerFilter) return false;
      if (brandFilter !== "all" && model.brand !== brandFilter) return false;
      if (modalityFilter !== "all" && model.primaryModality !== modalityFilter) return false;
      if (statusFilter !== "all" && model.status !== statusFilter) return false;
      if (capabilityFilter !== "all" && !model.capabilities.some((item) => item.capability === capabilityFilter && item.supported)) return false;
      if (confidenceFilter !== "all" && !model.capabilities.some((item) => item.confidence === confidenceFilter)) return false;
      if (!query) return true;
      return [
        model.modelId,
        model.displayName,
        model.providerName,
        model.brand,
        model.familyName,
        model.owner,
        model.adapterOverride,
      ].filter(Boolean).some((value) => String(value).toLowerCase().includes(query));
    });
    const sorted = [...filtered];
    sorted.sort((a, b) => {
      switch (sortMode) {
        case "provider":
          return a.providerName.localeCompare(b.providerName) || a.modelId.localeCompare(b.modelId);
        case "brand":
          return a.brand.localeCompare(b.brand) || a.familyName.localeCompare(b.familyName) || a.modelId.localeCompare(b.modelId);
        case "family":
          return a.familyName.localeCompare(b.familyName) || a.modelId.localeCompare(b.modelId);
        case "capabilityCount":
          return b.capabilityCount - a.capabilityCount || a.modelId.localeCompare(b.modelId);
        case "probedCount":
          return b.probedCount - a.probedCount || a.modelId.localeCompare(b.modelId);
        default:
          return a.modelId.localeCompare(b.modelId);
      }
    });
    return sorted;
  }, [brandFilter, capabilityFilter, classifiedModels, confidenceFilter, modalityFilter, providerFilter, search, sortMode, statusFilter]);

  const matrixColumns: ColumnsType<ClassifiedModel> = useMemo(
    () => [
      { title: t("common.model"), dataIndex: "modelId", fixed: "left", width: 190 },
      { title: t("common.provider"), dataIndex: "providerName", width: 160 },
      ...capabilities.map((capability) => ({
        title: labels.capability[capability],
        dataIndex: capability,
        width: 118,
        render: (_: unknown, model: ModelRecord) => {
          const modelCapability = model.capabilities.find((entry) => entry.capability === capability);
          return (
            <CapabilityCell
              capability={modelCapability}
              onOpen={() => modelCapability && setSelectedCapability({ model, capability: modelCapability })}
            />
          );
        },
      })),
    ],
    [labels.capability, t],
  );

  const catalogColumns: ColumnsType<ClassifiedModel> = [
    {
      title: t("models.modelId"),
      dataIndex: "modelId",
      width: 240,
      render: (_, model) => (
        <Space direction="vertical" size={0}>
          <Typography.Text copyable>{model.modelId}</Typography.Text>
          <Typography.Text type="secondary" className="table-subtext">{model.displayName || model.familyName}</Typography.Text>
        </Space>
      ),
    },
    { title: t("models.brand"), dataIndex: "brand", width: 128, render: (brand) => <Tag>{brand}</Tag> },
    { title: t("models.family"), dataIndex: "familyName", width: 150 },
    { title: t("models.modality"), dataIndex: "primaryModality", width: 120, render: (modality: ModelModality) => <Tag color="blue">{t(`models.modality.${modality}`)}</Tag> },
    { title: t("common.provider"), dataIndex: "providerName", width: 160 },
    { title: t("common.status"), dataIndex: "status", width: 110, render: (status) => <Tag color={status === "available" ? "success" : "warning"}>{status}</Tag> },
    { title: t("common.keys"), dataIndex: "keyAvailability", width: 110 },
    {
      title: t("common.capabilities"),
      dataIndex: "capabilities",
      render: (items: ModelCapability[]) => (
        <Space size={4} wrap>
          {items.filter((item) => item.supported).map((item) => <Tag key={item.capability}>{labels.capability[item.capability]}</Tag>)}
        </Space>
      ),
    },
    {
      title: t("common.actions"),
      key: "actions",
      width: 170,
      render: (_, model) => (
        <Space>
          <Button
            size="small"
            icon={<ThunderboltOutlined />}
            onClick={async () => {
              await platformApi.triggerProbe(model.id);
              message.success(t("models.probeQueued", { model: model.modelId }));
              await reload();
            }}
          >
            {t("models.probe")}
          </Button>
          <Button
            size="small"
            icon={<EyeOutlined />}
            onClick={() => {
              const capability = model.capabilities[0];
              if (capability) {
                setSelectedCapability({ model, capability });
              }
            }}
          >
            {t("common.evidence")}
          </Button>
        </Space>
      ),
    },
  ];

  const discoveryColumns: ColumnsType<DiscoveryRun> = [
    { title: t("common.run"), dataIndex: "id" },
    { title: t("common.provider"), dataIndex: "providerName" },
    { title: t("common.status"), dataIndex: "status", render: (status) => <Tag color={status === "success" ? "success" : status === "partial" ? "warning" : "error"}>{status}</Tag> },
    { title: t("models.added"), dataIndex: "added", width: 90 },
    { title: t("models.changed"), dataIndex: "changed", width: 100 },
    { title: t("models.removed"), dataIndex: "removed", width: 100 },
    { title: t("common.duration"), dataIndex: "durationMs", width: 120, render: (duration) => `${Math.round(duration / 1000)}s` },
  ];

  if (loading || providersResource.loading || !data || !providersResource.data) {
    return <LoadingState />;
  }

  const probedCount = classifiedModels.flatMap((model) => model.capabilities).filter((capability) => capability.confidence === "probed").length;
  const totalCapabilities = classifiedModels.flatMap((model) => model.capabilities).length;

  return (
    <PageScaffold
      title={t("page.models.title")}
      description={t("page.models.description")}
      actions={(
        <Space>
          <Button icon={<ReloadOutlined />} onClick={reload}>{t("common.refresh")}</Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={openManualModal} disabled={providersResource.data.length === 0}>{t("models.addManual")}</Button>
        </Space>
      )}
    >
      <MetricStrip
        metrics={[
          { label: t("models.totalModels"), value: classifiedModels.length, trend: t("models.filteredModels", { count: filteredModels.length }) },
          { label: t("models.brandCount"), value: Object.keys(brandCounts).length, trend: Object.entries(brandCounts).sort((a, b) => b[1] - a[1]).slice(0, 3).map(([brand, count]) => `${brand} ${count}`).join(" / ") },
          { label: t("models.familyCount"), value: Object.keys(familyCounts).length, trend: topFamilies.slice(0, 3).map(([family, count]) => `${family} ${count}`).join(" / ") },
          { label: t("models.mediaModels"), value: (modalityCounts.image || 0) + (modalityCounts.video || 0) + (modalityCounts.audio || 0), trend: `${t("models.modality.image")} ${modalityCounts.image || 0} / ${t("models.modality.video")} ${modalityCounts.video || 0}` },
          { label: t("models.probedCapabilities"), value: probedCount, trend: `${Math.round((probedCount / Math.max(totalCapabilities, 1)) * 100)}%` },
          { label: t("models.availableModels"), value: classifiedModels.filter((model) => model.status === "available").length, trend: t("models.activeTargetsHint") },
        ]}
      />

      <Panel>
        <div className="panel-title-row">
          <Typography.Title level={4}>{t("models.catalog")}</Typography.Title>
          <Space>
            <Typography.Text type="secondary">{t("models.probeConfidence")}</Typography.Text>
            <Progress percent={Math.round((probedCount / Math.max(totalCapabilities, 1)) * 100)} size="small" style={{ width: 160 }} />
          </Space>
        </div>
        <div className="model-filter-grid">
          <Input.Search allowClear placeholder={t("models.searchPlaceholder")} value={search} onChange={(event) => setSearch(event.target.value)} />
          <Select value={providerFilter} onChange={setProviderFilter} options={[{ value: "all", label: t("common.any") }, ...providerOptions]} />
          <Select value={brandFilter} onChange={setBrandFilter} options={[{ value: "all", label: t("models.anyBrand") }, ...brandOptions.map((brand) => ({ value: brand, label: brand }))]} />
          <Select value={modalityFilter} onChange={setModalityFilter} options={[{ value: "all", label: t("models.anyModality") }, ...modalities.map((value) => ({ value, label: t(`models.modality.${value}`) }))]} />
          <Select value={capabilityFilter} onChange={setCapabilityFilter} options={[{ value: "all", label: t("models.anyCapability") }, ...capabilities.map((capability) => ({ value: capability, label: labels.capability[capability] }))]} />
          <Select value={confidenceFilter} onChange={setConfidenceFilter} options={[{ value: "all", label: t("models.anyConfidence") }, ...confidenceFilters.map((confidence) => ({ value: confidence, label: labels.confidence[confidence] }))]} />
          <Select value={statusFilter} onChange={setStatusFilter} options={[{ value: "all", label: t("models.anyStatus") }, ...statusFilters.map((status) => ({ value: status, label: status }))]} />
          <Select
            value={sortMode}
            onChange={setSortMode}
            options={[
              { value: "brand", label: t("models.sort.brand") },
              { value: "provider", label: t("models.sort.provider") },
              { value: "family", label: t("models.sort.family") },
              { value: "model", label: t("models.sort.model") },
              { value: "capabilityCount", label: t("models.sort.capabilityCount") },
              { value: "probedCount", label: t("models.sort.probedCount") },
            ]}
          />
        </div>
        <div className="tag-cloud-row">
          {Object.entries(brandCounts).sort((a, b) => b[1] - a[1]).slice(0, 10).map(([brand, count]) => (
            <Tag key={brand} className="clickable-tag" color={brandFilter === brand ? "processing" : undefined} onClick={() => setBrandFilter(brand)}>
              {brand} {count}
            </Tag>
          ))}
        </div>
        <Table rowKey="id" size="small" columns={catalogColumns} dataSource={filteredModels} scroll={{ x: 1320 }} pagination={{ pageSize: 20 }} />
      </Panel>

      <Panel>
        <div className="panel-title-row">
          <Typography.Title level={4}>{t("models.capabilityMatrix")}</Typography.Title>
          <Typography.Text type="secondary">{t("models.matrixHint")}</Typography.Text>
        </div>
        <Table rowKey="id" size="small" columns={matrixColumns} dataSource={filteredModels} scroll={{ x: 1160 }} pagination={{ pageSize: 20 }} />
      </Panel>

      <Panel>
        <div className="panel-title-row">
          <Typography.Title level={4}>{t("models.discoveryHistory")}</Typography.Title>
          <Tag>{t("models.recentRuns", { count: data.discoveryRuns.length })}</Tag>
        </div>
        <Table rowKey="id" size="small" columns={discoveryColumns} dataSource={data.discoveryRuns} pagination={false} />
      </Panel>

      <Drawer title={t("models.capabilityEvidence")} open={Boolean(selectedCapability)} onClose={() => setSelectedCapability(null)} width={560}>
        {selectedCapability ? (
          <Descriptions bordered size="small" column={1}>
            <Descriptions.Item label={t("common.provider")}>{selectedCapability.model.providerName}</Descriptions.Item>
            <Descriptions.Item label={t("common.model")}>{selectedCapability.model.modelId}</Descriptions.Item>
            <Descriptions.Item label={t("common.capability")}>{labels.capability[selectedCapability.capability.capability]}</Descriptions.Item>
            <Descriptions.Item label={t("common.supported")}>{selectedCapability.capability.supported ? t("common.yes") : t("common.no")}</Descriptions.Item>
            <Descriptions.Item label={t("common.confidence")}>{labels.confidence[selectedCapability.capability.confidence]}</Descriptions.Item>
            <Descriptions.Item label={t("common.source")}>{selectedCapability.capability.source}</Descriptions.Item>
            <Descriptions.Item label={t("models.lastRun")}>{selectedCapability.capability.lastRunAt}</Descriptions.Item>
            <Descriptions.Item label={t("common.evidence")}>{selectedCapability.capability.evidence}</Descriptions.Item>
          </Descriptions>
        ) : null}
      </Drawer>

      <Modal
        title={t("models.modal.addManual")}
        open={manualModalOpen}
        onCancel={() => {
          setManualModalOpen(false);
          manualForm.resetFields();
        }}
        onOk={createManualModel}
        okButtonProps={{ loading: creatingModel }}
        okText={t("models.createManual")}
        width={720}
      >
        <Form form={manualForm} layout="vertical">
          <Form.Item name="providerId" label={t("common.provider")} rules={[{ required: true, message: t("providers.providerRequired") }]}>
            <Select options={providersResource.data.map((provider) => ({ value: provider.id, label: provider.name }))} />
          </Form.Item>
          <Space size={12} align="start" wrap>
            <Form.Item name="externalModelId" label={t("models.modelId")} rules={[{ required: true, message: t("models.modelIdRequired") }]}>
              <Input placeholder="gpt-4o-mini" />
            </Form.Item>
            <Form.Item name="displayName" label={t("models.displayName")}>
              <Input placeholder="GPT 4o mini" />
            </Form.Item>
          </Space>
          <Space size={12} align="start" wrap>
            <Form.Item name="owner" label={t("models.owner")}>
              <Input placeholder="openai" />
            </Form.Item>
            <Form.Item name="family" label={t("models.family")}>
              <Input placeholder="gpt-4o" />
            </Form.Item>
            <Form.Item name="status" label={t("common.status")} rules={[{ required: true }]}>
              <Select options={["active", "pending", "disabled", "unhealthy"].map((value) => ({ value, label: value }))} />
            </Form.Item>
          </Space>
          <Space size={12} align="start" wrap>
            <Form.Item name="contextWindow" label={t("models.contextWindow")}>
              <InputNumber min={1} step={1024} placeholder="128000" />
            </Form.Item>
            <Form.Item name="modalities" label={t("models.modalities")}>
              <Select mode="tags" style={{ minWidth: 220 }} options={["text", "image", "audio", "video"].map((value) => ({ value, label: value }))} />
            </Form.Item>
          </Space>
          <Form.Item name="capabilities" label={t("common.capabilities")} rules={[{ required: true, message: t("models.capabilityRequired") }]}>
            <Select mode="multiple" options={capabilities.map((capability) => ({ value: capability, label: labels.capability[capability] }))} />
          </Form.Item>
          <Form.Item name="adapterOverride" label={t("models.adapterOverride")}>
            <Input placeholder="openai-compatible" />
          </Form.Item>
          <Typography.Title level={5}>{t("models.pricing")}</Typography.Title>
          <Space size={12} align="start" wrap>
            <Form.Item name={["pricing", "currency"]} label={t("models.currency")}>
              <Input placeholder="USD" />
            </Form.Item>
            <Form.Item name={["pricing", "inputTokenUnitPrice"]} label={t("models.inputPrice")}>
              <InputNumber min={0} step={0.0001} />
            </Form.Item>
            <Form.Item name={["pricing", "outputTokenUnitPrice"]} label={t("models.outputPrice")}>
              <InputNumber min={0} step={0.0001} />
            </Form.Item>
          </Space>
        </Form>
      </Modal>
    </PageScaffold>
  );
}
