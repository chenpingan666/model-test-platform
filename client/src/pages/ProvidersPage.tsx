import { useMemo, useState } from "react";
import { CheckCircleOutlined, CodeOutlined, DeleteOutlined, EditOutlined, KeyOutlined, PlusOutlined, ReloadOutlined } from "@ant-design/icons";
import { App, Button, Checkbox, Descriptions, Drawer, Form, Input, InputNumber, Modal, Select, Space, Table, Tabs, Tag, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { JsonBlock } from "../components/JsonBlock";
import { LoadingState } from "../components/LoadingState";
import { PageScaffold, Panel } from "../components/PageScaffold";
import { formatCurrency, formatLatency } from "../lib/format";
import { HealthTag, KeyStatusTag } from "../lib/status";
import { platformApi } from "../api/platformApi";
import { useApiResource } from "../hooks";
import { useI18n } from "../i18n";
import type { CreateProviderInput, ProviderKey, ProviderKind, ProviderSummary } from "../types";

const providerKinds: ProviderKind[] = ["newapi-compatible", "openai-compatible", "tuzi-compatible", "gemini-native", "anthropic-native", "async-media"];
const asyncMetadataKeys = ["create_path", "poll_path", "task_id_path", "status_path", "artifact_urls_path", "health_path", "poll_interval_ms", "deadline_ms"];
const asyncMediaDefaults = {
  create_path: "/tasks",
  poll_path: "/tasks/{task_id}",
  task_id_path: "data.id",
  status_path: "data.status",
  artifact_urls_path: "data.outputs",
  poll_interval_ms: 5000,
  deadline_ms: 600000,
};

type ProviderFormValues = Omit<CreateProviderInput, "metadata"> & {
  metadata?: Record<string, unknown>;
  initialKeyEnabled?: boolean;
  initialKey?: {
    name?: string;
    owner?: string;
    secret?: string;
  };
};

function stringMetadata(metadata: Record<string, unknown> | undefined, key: string, fallback = "") {
  const value = metadata?.[key];
  return typeof value === "string" && value.trim() ? value : fallback;
}

function numberMetadata(metadata: Record<string, unknown> | undefined, key: string, fallback: number) {
  const value = metadata?.[key];
  if (typeof value === "number" && Number.isFinite(value)) {
    return value;
  }
  if (typeof value === "string" && value.trim() !== "") {
    const parsed = Number(value);
    return Number.isFinite(parsed) ? parsed : fallback;
  }
  return fallback;
}

function formValuesForProvider(provider?: ProviderSummary): ProviderFormValues {
  return {
    name: provider?.name || "",
    kind: provider?.kind || "newapi-compatible",
    baseUrl: provider?.baseUrl || "",
    timeoutMs: provider?.timeoutMs || 45000,
    ratePolicy: provider?.ratePolicy === "not configured" ? "300 rpm" : provider?.ratePolicy || "300 rpm",
    metadata: provider?.kind === "async-media" ? { ...asyncMediaDefaults, ...provider.metadata } : provider?.metadata,
  };
}

function compactMetadata(metadata: Record<string, unknown>) {
  const out: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(metadata)) {
    if (typeof value === "string") {
      const trimmed = value.trim();
      if (trimmed !== "") {
        out[key] = trimmed;
      }
      continue;
    }
    if (value !== undefined && value !== null && value !== "") {
      out[key] = value;
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

function providerInputFromValues(values: ProviderFormValues): CreateProviderInput {
  const { initialKey, initialKeyEnabled, ...providerValues } = values;
  void initialKey;
  void initialKeyEnabled;
  const metadata = values.metadata || {};
  if (providerValues.kind !== "async-media") {
    const passthrough = { ...metadata };
    for (const key of asyncMetadataKeys) {
      delete passthrough[key];
    }
    return { ...providerValues, metadata: compactMetadata(passthrough) };
  }

  return {
    ...providerValues,
    metadata: compactMetadata({
      ...metadata,
      create_path: stringMetadata(metadata, "create_path"),
      poll_path: stringMetadata(metadata, "poll_path"),
      task_id_path: stringMetadata(metadata, "task_id_path", asyncMediaDefaults.task_id_path),
      status_path: stringMetadata(metadata, "status_path", asyncMediaDefaults.status_path),
      artifact_urls_path: stringMetadata(metadata, "artifact_urls_path", asyncMediaDefaults.artifact_urls_path),
      health_path: stringMetadata(metadata, "health_path"),
      poll_interval_ms: numberMetadata(metadata, "poll_interval_ms", asyncMediaDefaults.poll_interval_ms),
      deadline_ms: numberMetadata(metadata, "deadline_ms", asyncMediaDefaults.deadline_ms),
    }),
  };
}

export function ProvidersPage() {
  const { message, modal } = App.useApp();
  const { status: labels, t } = useI18n();
  const providersResource = useApiResource(() => platformApi.listProviders());
  const keysResource = useApiResource(() => platformApi.listProviderKeys());
  const [providerModalOpen, setProviderModalOpen] = useState(false);
  const [editingProvider, setEditingProvider] = useState<ProviderSummary | null>(null);
  const [keyModalOpen, setKeyModalOpen] = useState(false);
  const [selectedKey, setSelectedKey] = useState<ProviderKey | null>(null);
  const [curlProvider, setCurlProvider] = useState<ProviderSummary | null>(null);
  const [discoveringProviderId, setDiscoveringProviderId] = useState<string | null>(null);
  const [creatingKey, setCreatingKey] = useState(false);
  const [form] = Form.useForm();
  const [keyForm] = Form.useForm();
  const watchedKind = Form.useWatch("kind", form);
  const watchedInitialKeyEnabled = Form.useWatch("initialKeyEnabled", form);
  const showAsyncMediaProfile = (watchedKind || form.getFieldValue("kind")) === "async-media";

  const providerById = useMemo(() => new Map((providersResource.data || []).map((provider) => [provider.id, provider])), [providersResource.data]);

  const openKeyModal = (provider?: ProviderSummary) => {
    keyForm.setFieldsValue({ providerId: provider?.id || providersResource.data?.[0]?.id, name: "default" });
    setKeyModalOpen(true);
  };

  const openProviderModal = (provider?: ProviderSummary) => {
    setEditingProvider(provider || null);
    form.resetFields();
    form.setFieldsValue(formValuesForProvider(provider));
    setProviderModalOpen(true);
  };

  const closeProviderModal = () => {
    setProviderModalOpen(false);
    setEditingProvider(null);
    form.resetFields();
  };

  const reloadProviderData = async () => {
    await Promise.all([providersResource.reload(), keysResource.reload()]);
  };

  const curlExamples = (provider: ProviderSummary) => {
    const baseUrl = provider.baseUrl.replace(/\/$/, "");
    const metadata = provider.metadata || {};
    const sampleModel = provider.kind === "anthropic-native" ? "claude-sonnet-4-5" : provider.kind === "gemini-native" ? "gemini-2.5-pro" : provider.kind === "async-media" ? "video-test" : "gpt-5.5";
    const createPath = stringMetadata(metadata, "create_path", asyncMediaDefaults.create_path);
    const pollPath = stringMetadata(metadata, "poll_path", asyncMediaDefaults.poll_path);
    const taskIDPath = stringMetadata(metadata, "task_id_path", asyncMediaDefaults.task_id_path);
    const statusPath = stringMetadata(metadata, "status_path", asyncMediaDefaults.status_path);
    const artifactURLsPath = stringMetadata(metadata, "artifact_urls_path", asyncMediaDefaults.artifact_urls_path);
    if (provider.kind === "gemini-native") {
      return {
        listModels: `BASE_URL="${baseUrl}"\nAPI_KEY="$API_KEY"\n\ncurl -sS "$BASE_URL/models" \\\n  -H "x-goog-api-key: $API_KEY"`,
        chat: `BASE_URL="${baseUrl}"\nAPI_KEY="$API_KEY"\nMODEL="${sampleModel}"\n\ncurl -sS "$BASE_URL/models/$MODEL:generateContent" \\\n  -H "x-goog-api-key: $API_KEY" \\\n  -H "Content-Type: application/json" \\\n  -d '{\n    "contents": [\n      {"role": "user", "parts": [{"text": "ping"}]}\n    ]\n  }'`,
        stream: `BASE_URL="${baseUrl}"\nAPI_KEY="$API_KEY"\nMODEL="${sampleModel}"\n\ncurl -N -sS "$BASE_URL/models/$MODEL:streamGenerateContent?alt=sse" \\\n  -H "x-goog-api-key: $API_KEY" \\\n  -H "Content-Type: application/json" \\\n  -d '{\n    "contents": [\n      {"role": "user", "parts": [{"text": "stream a short ping"}]}\n    ]\n  }'`,
        platform: `PLATFORM_BASE="http://127.0.0.1:18080"\nPROVIDER_ID="${provider.id}"\nKEY_ID="<provider-key-id>"\n\ncurl -X POST "$PLATFORM_BASE/api/v1/provider-keys/$KEY_ID/check"\n\ncurl -X POST "$PLATFORM_BASE/api/v1/providers/$PROVIDER_ID/models/discover"\n\ncurl -sS "$PLATFORM_BASE/api/v1/models"`,
        asyncCreate: "",
        asyncPoll: "",
      };
    }
    if (provider.kind === "async-media") {
      return {
        listModels: `BASE_URL="${baseUrl}"\nAPI_KEY="$API_KEY"\n\n# This provider uses a configured generic async-media profile.\n# Model discovery is usually manual unless the provider exposes a health_path/models_path.`,
        chat: "",
        stream: "",
        platform: `PLATFORM_BASE="http://127.0.0.1:18080"\nPROVIDER_ID="${provider.id}"\nKEY_ID="<provider-key-id>"\n\ncurl -X POST "$PLATFORM_BASE/api/v1/provider-keys/$KEY_ID/check"\n\ncurl -sS "$PLATFORM_BASE/api/v1/models"`,
        asyncCreate: `BASE_URL="${baseUrl}"\nAPI_KEY="$API_KEY"\nMODEL="${sampleModel}"\n\ncurl -sS "$BASE_URL${createPath}" \\\n  -H "Authorization: Bearer $API_KEY" \\\n  -H "Content-Type: application/json" \\\n  -d '{\n    "model": "'$MODEL'",\n    "prompt": "A short product demo clip",\n    "duration": 5\n  }'\n\n# task id path: ${taskIDPath}\n# status path: ${statusPath}`,
        asyncPoll: `BASE_URL="${baseUrl}"\nAPI_KEY="$API_KEY"\nTASK_ID="<task-id>"\n\ncurl -sS "$BASE_URL${pollPath.replace("{task_id}", "$TASK_ID")}" \\\n  -H "Authorization: Bearer $API_KEY"\n\n# artifact URLs path: ${artifactURLsPath}`,
      };
    }
    return {
      listModels: `BASE_URL="${baseUrl}"\nAPI_KEY="$API_KEY"\n\ncurl -sS "$BASE_URL/models" \\\n  -H "Authorization: Bearer $API_KEY"`,
      chat: `BASE_URL="${baseUrl}"\nAPI_KEY="$API_KEY"\nMODEL="${sampleModel}"\n\ncurl -sS "$BASE_URL/chat/completions" \\\n  -H "Authorization: Bearer $API_KEY" \\\n  -H "Content-Type: application/json" \\\n  -d '{\n    "model": "'$MODEL'",\n    "messages": [\n      {"role": "system", "content": "You are a concise API smoke-test assistant."},\n      {"role": "user", "content": "ping"}\n    ],\n    "temperature": 0,\n    "stream": false\n  }'`,
      stream: `BASE_URL="${baseUrl}"\nAPI_KEY="$API_KEY"\nMODEL="${sampleModel}"\n\ncurl -N -sS "$BASE_URL/chat/completions" \\\n  -H "Authorization: Bearer $API_KEY" \\\n  -H "Content-Type: application/json" \\\n  -d '{\n    "model": "'$MODEL'",\n    "messages": [{"role": "user", "content": "stream a short ping"}],\n    "temperature": 0,\n    "stream": true\n  }'`,
      platform: `PLATFORM_BASE="http://127.0.0.1:18080"\nPROVIDER_ID="${provider.id}"\nKEY_ID="<provider-key-id>"\n\ncurl -X POST "$PLATFORM_BASE/api/v1/provider-keys/$KEY_ID/check"\n\ncurl -X POST "$PLATFORM_BASE/api/v1/providers/$PROVIDER_ID/models/discover"\n\ncurl -sS "$PLATFORM_BASE/api/v1/models"`,
      asyncCreate: "",
      asyncPoll: "",
    };
  };

  const triggerDiscovery = async (provider: ProviderSummary) => {
    setDiscoveringProviderId(provider.id);
    try {
      await platformApi.discoverProviderModels(provider.id);
      message.success(t("providers.discoveryQueued", { name: provider.name }));
      await providersResource.reload();
    } catch {
      // The API client already surfaces the request error with its request id.
    } finally {
      setDiscoveringProviderId(null);
    }
  };

  const deleteProvider = (provider: ProviderSummary) => {
    modal.confirm({
      title: t("providers.deleteConfirmTitle"),
      content: t("providers.deleteConfirmContent", { name: provider.name, keys: provider.activeKeys, models: provider.models }),
      okText: t("common.delete"),
      okButtonProps: { danger: true },
      cancelText: t("common.cancel"),
      onOk: async () => {
        await platformApi.deleteProvider(provider.id);
        message.success(t("providers.deleted"));
        await reloadProviderData();
      },
    });
  };

  const deleteKey = (key: ProviderKey) => {
    modal.confirm({
      title: t("providers.deleteKeyConfirmTitle"),
      content: t("providers.deleteKeyConfirmContent", { name: key.label }),
      okText: t("common.delete"),
      okButtonProps: { danger: true },
      cancelText: t("common.cancel"),
      onOk: async () => {
        await platformApi.deleteProviderKey(key.id);
        message.success(t("providers.keyDeleted"));
        if (selectedKey?.id === key.id) {
          setSelectedKey(null);
        }
        await reloadProviderData();
      },
    });
  };

  const providerColumns: ColumnsType<ProviderSummary> = [
    { title: t("common.provider"), dataIndex: "name", fixed: "left", width: 180 },
    { title: t("providers.kind"), dataIndex: "kind", width: 170, render: (kind) => <Tag>{kind}</Tag> },
    { title: t("common.health"), dataIndex: "health", width: 110, render: (health) => <HealthTag status={health} /> },
    { title: t("common.status"), dataIndex: "status", width: 110, render: (status) => <Tag color={status === "active" ? "success" : "default"}>{labels.provider[status as keyof typeof labels.provider] || status}</Tag> },
    { title: t("providers.baseUrl"), dataIndex: "baseUrl", ellipsis: true },
    { title: t("common.keys"), dataIndex: "activeKeys", width: 80 },
    { title: t("common.models"), dataIndex: "models", width: 90 },
    { title: t("providers.p95"), dataIndex: "requestP95Ms", width: 110, render: formatLatency },
    {
      title: t("common.actions"),
      key: "actions",
      width: 300,
      render: (_, provider) => (
        <Space>
          <Button size="small" icon={<EditOutlined />} onClick={() => openProviderModal(provider)}>{t("common.edit")}</Button>
          <Button size="small" icon={<CheckCircleOutlined />}>{t("common.health")}</Button>
          <Button size="small" icon={<KeyOutlined />} onClick={() => openKeyModal(provider)}>{t("providers.addKey")}</Button>
          <Button size="small" icon={<ReloadOutlined />} loading={discoveringProviderId === provider.id} onClick={() => triggerDiscovery(provider)}>
            {t("providers.discoverModels")}
          </Button>
          <Button size="small" icon={<CodeOutlined />} onClick={() => setCurlProvider(provider)}>
            {t("providers.curl")}
          </Button>
          <Button size="small" icon={<KeyOutlined />} onClick={() => setSelectedKey((keysResource.data || []).find((key) => key.providerId === provider.id) || null)}>
            {t("common.keys")}
          </Button>
          <Button size="small" danger icon={<DeleteOutlined />} onClick={() => deleteProvider(provider)}>
            {t("common.delete")}
          </Button>
        </Space>
      ),
    },
  ];

  const keyColumns: ColumnsType<ProviderKey> = [
    { title: t("common.key"), dataIndex: "label", width: 210 },
    { title: t("common.provider"), dataIndex: "providerId", render: (id) => providerById.get(id)?.name || id },
    { title: t("providers.preview"), dataIndex: "keyPreview", width: 120 },
    { title: t("common.status"), dataIndex: "status", width: 104, render: (status) => <KeyStatusTag status={status} /> },
    { title: t("common.health"), dataIndex: "health", width: 108, render: (health) => <HealthTag status={health} /> },
    { title: t("common.balance"), dataIndex: "balanceUsd", width: 110, render: formatCurrency },
    { title: t("common.quota"), dataIndex: "quotaRemaining", width: 90 },
    { title: t("common.models"), dataIndex: "accessibleModels", width: 90 },
    { title: t("common.failures"), dataIndex: "recentFailures", width: 90 },
    {
      title: t("common.actions"),
      key: "actions",
      width: 240,
      render: (_, key) => (
        <Space>
          <Button size="small" onClick={() => setSelectedKey(key)}>{t("common.details")}</Button>
          <Button
            size="small"
            icon={<ReloadOutlined />}
            onClick={async () => {
              await platformApi.checkKey(key.id);
              message.success(t("providers.checkQueued", { label: key.label }));
              await keysResource.reload();
            }}
          >
            {t("common.check")}
          </Button>
          <Button size="small" danger icon={<DeleteOutlined />} onClick={() => deleteKey(key)}>
            {t("common.delete")}
          </Button>
        </Space>
      ),
    },
  ];

  if (providersResource.loading || keysResource.loading || !providersResource.data || !keysResource.data) {
    return <LoadingState />;
  }

  return (
    <PageScaffold
      title={t("page.providers.title")}
      description={t("page.providers.description")}
      actions={<Button type="primary" icon={<PlusOutlined />} onClick={() => openProviderModal()}>{t("providers.add")}</Button>}
    >
      <Panel>
        <div className="panel-title-row">
          <Typography.Title level={4}>{t("providers.registry")}</Typography.Title>
          <Button size="small" icon={<ReloadOutlined />} onClick={providersResource.reload}>{t("common.refresh")}</Button>
        </div>
        <Table rowKey="id" size="small" columns={providerColumns} dataSource={providersResource.data} scroll={{ x: 1180 }} pagination={false} />
      </Panel>
      <Panel>
        <div className="panel-title-row">
          <Typography.Title level={4}>{t("providers.keys")}</Typography.Title>
          <Space>
            <Typography.Text type="secondary">{t("providers.secretHint")}</Typography.Text>
            <Button size="small" icon={<KeyOutlined />} onClick={() => openKeyModal()} disabled={providersResource.data.length === 0}>
              {t("providers.addKey")}
            </Button>
          </Space>
        </div>
        <Table rowKey="id" size="small" columns={keyColumns} dataSource={keysResource.data} scroll={{ x: 1160 }} pagination={{ pageSize: 5 }} />
      </Panel>

      <Modal
        title={editingProvider ? t("providers.modal.edit") : t("providers.modal.add")}
        open={providerModalOpen}
        onCancel={closeProviderModal}
        onOk={async () => {
          const values = await form.validateFields();
          const payload = providerInputFromValues(values);
          if (editingProvider) {
            await platformApi.updateProvider(editingProvider.id, payload);
            message.success(t("providers.updated"));
          } else {
            const provider = await platformApi.createProvider(payload);
            if (values.initialKeyEnabled && values.initialKey?.secret) {
              await platformApi.createProviderKey(provider.data.id, {
                name: values.initialKey.name || "default",
                secret: values.initialKey.secret,
                owner: values.initialKey.owner,
              });
              message.success(t("providers.createdWithKey"));
            } else {
              message.success(t("providers.created"));
            }
          }
          closeProviderModal();
          await reloadProviderData();
        }}
        okText={editingProvider ? t("providers.update") : t("providers.create")}
        width={760}
      >
        <Form form={form} layout="vertical" initialValues={formValuesForProvider()}>
          <Form.Item name="name" label={t("providers.name")} rules={[{ required: true, message: t("providers.nameRequired") }]}>
            <Input placeholder="New API West" />
          </Form.Item>
          <Form.Item name="kind" label={t("providers.protocolKind")} rules={[{ required: true }]}>
            <Select
              options={providerKinds.map((kind) => ({ value: kind, label: kind }))}
              onChange={(kind: ProviderKind) => {
                if (kind === "async-media") {
                  form.setFieldsValue({ metadata: { ...asyncMediaDefaults, ...(form.getFieldValue("metadata") || {}) } });
                }
              }}
            />
          </Form.Item>
          <Form.Item name="baseUrl" label={t("providers.baseUrl")} rules={[{ required: true, type: "url", message: t("providers.validUrl") }]}>
            <Input placeholder="https://gateway.example.com/v1" />
          </Form.Item>
          <Space size={12} align="start">
            <Form.Item name="timeoutMs" label={t("providers.timeoutMs")} rules={[{ required: true }]}>
              <InputNumber min={1000} step={1000} />
            </Form.Item>
            <Form.Item name="ratePolicy" label={t("providers.ratePolicy")} rules={[{ required: true }]}>
              <Input placeholder="600 rpm / 120k tpm" />
            </Form.Item>
          </Space>
          {!editingProvider ? (
            <div className="provider-profile-panel">
              <Form.Item name="initialKeyEnabled" valuePropName="checked" style={{ marginBottom: watchedInitialKeyEnabled ? 16 : 0 }}>
                <Checkbox>{t("providers.createDefaultKey")}</Checkbox>
              </Form.Item>
              {watchedInitialKeyEnabled ? (
                <>
                  <Typography.Paragraph type="secondary">{t("providers.createDefaultKeyHint")}</Typography.Paragraph>
                  <div className="provider-form-grid">
                    <Form.Item name={["initialKey", "name"]} label={t("providers.keyName")} initialValue="default" rules={[{ required: true, message: t("providers.keyNameRequired") }]}>
                      <Input placeholder="default" />
                    </Form.Item>
                    <Form.Item name={["initialKey", "owner"]} label={t("providers.owner")}>
                      <Input placeholder="ops@example.com" />
                    </Form.Item>
                  </div>
                  <Form.Item name={["initialKey", "secret"]} label={t("providers.secret")} rules={[{ required: true, message: t("providers.secretRequired") }]}>
                    <Input.Password autoComplete="new-password" placeholder="sk-..." />
                  </Form.Item>
                </>
              ) : null}
            </div>
          ) : null}
          {showAsyncMediaProfile ? (
            <div className="provider-profile-panel">
              <div className="provider-profile-title-row">
                <Typography.Title level={5}>{t("providers.asyncMedia.title")}</Typography.Title>
                <Tag color="processing">generic.async_media</Tag>
              </div>
              <Typography.Paragraph type="secondary">{t("providers.asyncMedia.description")}</Typography.Paragraph>
              <div className="provider-form-grid">
                <Form.Item name={["metadata", "create_path"]} label={t("providers.asyncMedia.createPath")} rules={[{ required: true, message: t("providers.asyncMedia.createPathRequired") }]}>
                  <Input placeholder="/tasks" />
                </Form.Item>
                <Form.Item name={["metadata", "poll_path"]} label={t("providers.asyncMedia.pollPath")} rules={[{ required: true, message: t("providers.asyncMedia.pollPathRequired") }]}>
                  <Input placeholder="/tasks/{task_id}" />
                </Form.Item>
                <Form.Item name={["metadata", "task_id_path"]} label={t("providers.asyncMedia.taskIdPath")}>
                  <Input placeholder="data.id" />
                </Form.Item>
                <Form.Item name={["metadata", "status_path"]} label={t("providers.asyncMedia.statusPath")}>
                  <Input placeholder="data.status" />
                </Form.Item>
                <Form.Item name={["metadata", "artifact_urls_path"]} label={t("providers.asyncMedia.artifactUrlsPath")} rules={[{ required: true, message: t("providers.asyncMedia.artifactUrlsPathRequired") }]}>
                  <Input placeholder="data.outputs" />
                </Form.Item>
                <Form.Item name={["metadata", "health_path"]} label={t("providers.asyncMedia.healthPath")}>
                  <Input placeholder="/health" />
                </Form.Item>
                <Form.Item name={["metadata", "poll_interval_ms"]} label={t("providers.asyncMedia.pollIntervalMs")}>
                  <InputNumber min={1000} step={1000} style={{ width: "100%" }} />
                </Form.Item>
                <Form.Item name={["metadata", "deadline_ms"]} label={t("providers.asyncMedia.deadlineMs")}>
                  <InputNumber min={10000} step={10000} style={{ width: "100%" }} />
                </Form.Item>
              </div>
              <Typography.Text type="secondary">{t("providers.asyncMedia.pathHint")}</Typography.Text>
            </div>
          ) : null}
        </Form>
      </Modal>

      <Modal
        title={t("providers.modal.addKey")}
        open={keyModalOpen}
        onCancel={() => {
          setKeyModalOpen(false);
          keyForm.resetFields();
        }}
        onOk={async () => {
          const values = await keyForm.validateFields();
          setCreatingKey(true);
          try {
            await platformApi.createProviderKey(values.providerId, {
              name: values.name,
              secret: values.secret,
              owner: values.owner,
            });
            message.success(t("providers.keyCreated"));
            setKeyModalOpen(false);
            keyForm.resetFields();
            await reloadProviderData();
          } catch {
            // The API client already surfaces the request error with its request id.
          } finally {
            setCreatingKey(false);
          }
        }}
        okButtonProps={{ loading: creatingKey }}
        okText={t("providers.createKey")}
      >
        <Form form={keyForm} layout="vertical">
          <Form.Item name="providerId" label={t("common.provider")} rules={[{ required: true, message: t("providers.providerRequired") }]}>
            <Select options={providersResource.data.map((provider) => ({ value: provider.id, label: provider.name }))} />
          </Form.Item>
          <Form.Item name="name" label={t("providers.keyName")} rules={[{ required: true, message: t("providers.keyNameRequired") }]}>
            <Input placeholder="default" />
          </Form.Item>
          <Form.Item name="owner" label={t("providers.owner")}>
            <Input placeholder="ops@example.com" />
          </Form.Item>
          <Form.Item name="secret" label={t("providers.secret")} rules={[{ required: true, message: t("providers.secretRequired") }]}>
            <Input.Password autoComplete="new-password" placeholder="sk-..." />
          </Form.Item>
        </Form>
      </Modal>

      <Drawer title={selectedKey ? t("providers.keyHealth", { label: selectedKey.label }) : t("common.health")} open={Boolean(selectedKey)} onClose={() => setSelectedKey(null)} width={560}>
        {selectedKey ? (
          <Space direction="vertical" size={16} style={{ width: "100%" }}>
            <Descriptions bordered size="small" column={1}>
              <Descriptions.Item label={t("common.status")}><KeyStatusTag status={selectedKey.status} /></Descriptions.Item>
              <Descriptions.Item label={t("common.health")}><HealthTag status={selectedKey.health} /></Descriptions.Item>
              <Descriptions.Item label={t("providers.preview")}>{selectedKey.keyPreview}</Descriptions.Item>
              <Descriptions.Item label={t("common.balance")}>{formatCurrency(selectedKey.balanceUsd)}</Descriptions.Item>
              <Descriptions.Item label={t("common.quota")}>{selectedKey.quotaRemaining}</Descriptions.Item>
              <Descriptions.Item label={t("providers.accessibleModels")}>{selectedKey.accessibleModels}</Descriptions.Item>
              <Descriptions.Item label={t("providers.recentFailures")}>{selectedKey.recentFailures}</Descriptions.Item>
            </Descriptions>
            <Typography.Title level={5}>{t("providers.auditMetadata")}</Typography.Title>
            <Table rowKey="id" size="small" dataSource={selectedKey.audit} pagination={false} columns={[
              { title: t("common.action"), dataIndex: "action" },
              { title: t("common.actor"), dataIndex: "actor" },
              { title: t("common.request"), dataIndex: "requestId" },
            ]} />
          </Space>
        ) : null}
      </Drawer>

      <Drawer
        title={curlProvider ? t("providers.curlFor", { name: curlProvider.name }) : t("providers.curl")}
        open={Boolean(curlProvider)}
        onClose={() => setCurlProvider(null)}
        width={760}
      >
        {curlProvider ? (
          <Space direction="vertical" size={16} style={{ width: "100%" }}>
            <Descriptions bordered size="small" column={1}>
              <Descriptions.Item label={t("common.provider")}>{curlProvider.name}</Descriptions.Item>
              <Descriptions.Item label={t("providers.kind")}><Tag>{curlProvider.kind}</Tag></Descriptions.Item>
              <Descriptions.Item label={t("providers.baseUrl")}>{curlProvider.baseUrl}</Descriptions.Item>
            </Descriptions>
            <Typography.Paragraph type="secondary">{t("providers.curlHint")}</Typography.Paragraph>
            <Tabs
              items={[
                { key: "list", label: t("providers.curl.listModels"), children: <JsonBlock value={curlExamples(curlProvider).listModels} /> },
                ...(curlProvider.kind === "async-media"
                  ? [
                      { key: "async-create", label: t("providers.curl.asyncCreate"), children: <JsonBlock value={curlExamples(curlProvider).asyncCreate} /> },
                      { key: "async-poll", label: t("providers.curl.asyncPoll"), children: <JsonBlock value={curlExamples(curlProvider).asyncPoll} /> },
                    ]
                  : [
                      { key: "chat", label: t("providers.curl.chat"), children: <JsonBlock value={curlExamples(curlProvider).chat} /> },
                      { key: "stream", label: t("providers.curl.stream"), children: <JsonBlock value={curlExamples(curlProvider).stream} /> },
                    ]),
                { key: "platform", label: t("providers.curl.platform"), children: <JsonBlock value={curlExamples(curlProvider).platform} /> },
              ]}
            />
          </Space>
        ) : null}
      </Drawer>
    </PageScaffold>
  );
}
