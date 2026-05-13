import { useMemo, useState } from "react";
import {
  ApiOutlined,
  CustomerServiceOutlined,
  DownloadOutlined,
  FileSearchOutlined,
  FilterOutlined,
  LeftOutlined,
  PaperClipOutlined,
  PartitionOutlined,
  PictureOutlined,
  ReloadOutlined,
  RightOutlined,
  VideoCameraOutlined,
} from "@ant-design/icons";
import { Button, Descriptions, Drawer, Empty, Input, List, Modal, Segmented, Select, Space, Table, Tabs, Tag, Timeline, Tooltip, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { JsonBlock } from "../components/JsonBlock";
import { LoadingState } from "../components/LoadingState";
import { PageScaffold, Panel } from "../components/PageScaffold";
import { formatCurrency, formatLatency } from "../lib/format";
import { ResultStatusTag } from "../lib/status";
import { platformApi } from "../api/platformApi";
import { useApiResource } from "../hooks";
import { useI18n } from "../i18n";
import type { ArtifactRecord, ResultRecord } from "../types";

type ModelGroup = {
  key: string;
  providerName: string;
  providerBaseUrl?: string;
  modelId: string;
  results: ResultRecord[];
};

type ProviderGroup = {
  key: string;
  providerName: string;
  providerBaseUrl?: string;
  results: ResultRecord[];
  models: ModelGroup[];
};

type CaseGroup = {
  key: string;
  caseName: string;
  results: ResultRecord[];
};

type RunGroup = {
  key: string;
  runId: string;
  suiteName?: string;
  results: ResultRecord[];
  cases: CaseGroup[];
};

type GroupMode = "run_case" | "provider_model";

type MediaItem = {
  key: string;
  result: ResultRecord;
  artifact: ArtifactRecord;
  artifactIndex: number;
};

function artifactDownloadUrl(artifact: ArtifactRecord): string | undefined {
  if (artifact.metadata?.download_degraded === true && artifact.sourceUrl) {
    return artifact.sourceUrl;
  }
  if (artifact.downloadUrl) {
    return artifact.downloadUrl;
  }
  if (artifact.id && /^\d+$/.test(artifact.id)) {
    return `/api/v1/artifacts/${artifact.id}`;
  }
  if (artifact.sourceUrl) {
    return artifact.sourceUrl;
  }
  return undefined;
}

function artifactMediaKind(artifact: ArtifactRecord): "image" | "audio" | "video" | null {
  const mimeType = (artifact.mimeType || "").toLowerCase();
  const kind = artifact.kind.toLowerCase();
  if (mimeType.startsWith("image/") || kind === "image") {
    return "image";
  }
  if (mimeType.startsWith("audio/") || kind === "audio" || kind === "music") {
    return "audio";
  }
  if (mimeType.startsWith("video/") || kind === "video") {
    return "video";
  }
  return null;
}

function canPreviewArtifact(artifact: ArtifactRecord): boolean {
  return Boolean(artifactMediaKind(artifact));
}

function mediaArtifacts(result: ResultRecord): ArtifactRecord[] {
  return result.artifacts.filter(canPreviewArtifact);
}

function artifactLabel(artifact: ArtifactRecord): string {
  return artifact.name || `${artifact.kind} #${artifact.id}`;
}

function artifactSizeLabel(artifact: ArtifactRecord): string {
  if (!artifact.sizeBytes) {
    return "-";
  }
  if (artifact.sizeBytes >= 1024 * 1024) {
    return `${(artifact.sizeBytes / 1024 / 1024).toFixed(1)} MB`;
  }
  return `${Math.max(1, Math.round(artifact.sizeBytes / 1024))} KB`;
}

function renderArtifactPreview(artifact: ArtifactRecord) {
  const url = artifactDownloadUrl(artifact);
  if (!url || !canPreviewArtifact(artifact)) {
    return null;
  }
  const kind = artifactMediaKind(artifact);
  if (kind === "image") {
    return <img className="artifact-preview-media" src={url} alt={artifact.name || artifact.id} loading="lazy" />;
  }
  if (kind === "audio") {
    return <audio className="artifact-preview-media" src={url} controls preload="metadata" />;
  }
  if (kind === "video") {
    return <video className="artifact-preview-media" src={url} controls preload="metadata" />;
  }
  return null;
}

function renderArtifactTile(artifact: ArtifactRecord, downloadLabel: string, compact = false) {
  const url = artifactDownloadUrl(artifact);
  const kind = artifactMediaKind(artifact);
  const label = artifactLabel(artifact);
  const preview = renderArtifactPreview(artifact);
  const icon = kind === "audio" ? <CustomerServiceOutlined /> : kind === "video" ? <VideoCameraOutlined /> : <PictureOutlined />;

  return (
    <div className={compact ? "artifact-tile compact" : "artifact-tile"} key={artifact.id || label}>
      {preview ? <div className="artifact-tile-preview">{preview}</div> : <div className="artifact-tile-empty">{icon}</div>}
      <div className="artifact-tile-meta">
        <Typography.Text strong ellipsis={{ tooltip: label }}>{label}</Typography.Text>
        <Typography.Text type="secondary">{artifact.mimeType || artifact.kind} / {artifactSizeLabel(artifact)}</Typography.Text>
        {!compact && url ? (
          <Button size="small" icon={<DownloadOutlined />} href={url} target="_blank" rel="noreferrer">
            {downloadLabel}
          </Button>
        ) : null}
      </div>
    </div>
  );
}

function renderArtifactSummary(result: ResultRecord, onOpen: () => void) {
  const media = mediaArtifacts(result);
  if (result.artifacts.length === 0) {
    return <Typography.Text type="secondary">-</Typography.Text>;
  }
  if (media.length === 0) {
    return (
      <span className="artifact-summary-static">
        <PaperClipOutlined />
        <span>{result.artifacts.length}</span>
      </span>
    );
  }
  return (
    <button className="artifact-summary-button" type="button" onClick={onOpen} aria-label={`${result.modelId} media preview`}>
      <span className="artifact-summary-preview">
        {media.slice(0, 3).map((artifact) => {
          const kind = artifactMediaKind(artifact);
          const preview = kind === "image" ? renderArtifactPreview(artifact) : null;
          const icon = kind === "audio" ? <CustomerServiceOutlined /> : kind === "video" ? <VideoCameraOutlined /> : <PictureOutlined />;
          return (
            <span className="artifact-thumb" key={artifact.id || artifact.name || artifact.kind}>
              {preview || icon}
            </span>
          );
        })}
      </span>
      <span>{`${media.length}/${result.artifacts.length}`}</span>
    </button>
  );
}

function mediaItemsForResults(results: ResultRecord[]): MediaItem[] {
  const items: MediaItem[] = [];
  for (const result of results) {
    mediaArtifacts(result).forEach((artifact, artifactIndex) => {
      items.push({
        key: `${result.id}:${artifact.id || artifact.name || artifactIndex}`,
        result,
        artifact,
        artifactIndex,
      });
    });
  }
  return items;
}

function groupResults(results: ResultRecord[]): ProviderGroup[] {
  const providers = new Map<string, ProviderGroup>();
  for (const result of results) {
    const providerKey = result.providerId || result.providerName;
    let provider = providers.get(providerKey);
    if (!provider) {
      provider = {
        key: providerKey,
        providerName: result.providerName,
        providerBaseUrl: result.providerBaseUrl,
        results: [],
        models: [],
      };
      providers.set(providerKey, provider);
    }
    provider.results.push(result);
  }

  return Array.from(providers.values()).map((provider) => {
    const models = new Map<string, ModelGroup>();
    for (const result of provider.results) {
      const modelKey = `${provider.key}:${result.modelRecordId || result.modelId}`;
      let model = models.get(modelKey);
      if (!model) {
        model = {
          key: modelKey,
          providerName: result.providerName,
          providerBaseUrl: result.providerBaseUrl,
          modelId: result.modelId,
          results: [],
        };
        models.set(modelKey, model);
      }
      model.results.push(result);
    }
    return { ...provider, models: Array.from(models.values()) };
  });
}

function groupResultsByRunCase(results: ResultRecord[]): RunGroup[] {
  const runs = new Map<string, RunGroup>();
  for (const result of results) {
    const runKey = result.runId || "unknown";
    let run = runs.get(runKey);
    if (!run) {
      run = { key: runKey, runId: runKey, suiteName: result.suiteName, results: [], cases: [] };
      runs.set(runKey, run);
    }
    run.results.push(result);
  }
  return Array.from(runs.values()).map((run) => {
    const cases = new Map<string, CaseGroup>();
    for (const result of run.results) {
      const caseKey = `${run.key}:${result.testCaseId || result.caseName}`;
      let group = cases.get(caseKey);
      if (!group) {
        group = { key: caseKey, caseName: result.caseName, results: [] };
        cases.set(caseKey, group);
      }
      group.results.push(result);
    }
    return { ...run, cases: Array.from(cases.values()) };
  });
}

function requestBody(value: ResultRecord) {
  return value.rawRequest?.request_body || value.rawRequest?.body || value.normalizedRequest?.request_body || value.normalizedRequest;
}

function responseBody(value: ResultRecord) {
  return value.rawResponse?.body || value.normalizedResponse?.output || value.normalizedResponse;
}

export function ResultsPage() {
  const { status: labels, t } = useI18n();
  const { data, loading, refreshing, lastUpdatedAt, reload } = useApiResource(() => platformApi.listResults({ limit: 200 }), {
    pollIntervalMs: 10000,
    hiddenPollIntervalMs: 60000,
  });
  const [selectedResult, setSelectedResult] = useState<ResultRecord | null>(null);
  const [mediaViewerIndex, setMediaViewerIndex] = useState<number | null>(null);
  const [runFilter, setRunFilter] = useState<string>("latest");
  const [statusFilter, setStatusFilter] = useState<string | undefined>();
  const [groupMode, setGroupMode] = useState<GroupMode>("run_case");
  const [query, setQuery] = useState("");

  const runOptions = useMemo(() => {
    const runs = new Map<string, { runId: string; suiteName?: string; results: number; createdAt?: string }>();
    for (const result of data || []) {
      const value = runs.get(result.runId) || { runId: result.runId, suiteName: result.suiteName, results: 0, createdAt: result.createdAt };
      value.results += 1;
      if (!value.createdAt || (result.createdAt && result.createdAt > value.createdAt)) {
        value.createdAt = result.createdAt;
      }
      runs.set(result.runId, value);
    }
    return Array.from(runs.values()).sort((a, b) => {
      const numeric = Number(b.runId) - Number(a.runId);
      if (Number.isFinite(numeric) && numeric !== 0) {
        return numeric;
      }
      return (b.createdAt || "").localeCompare(a.createdAt || "");
    });
  }, [data]);
  const latestRunId = runOptions[0]?.runId;

  const filtered = (data || []).filter((result) => {
    const effectiveRunFilter = runFilter === "latest" ? latestRunId : runFilter;
    if (effectiveRunFilter && effectiveRunFilter !== "all" && result.runId !== effectiveRunFilter) {
      return false;
    }
    if (statusFilter && result.status !== statusFilter) {
      return false;
    }
    const haystack = `${result.caseName} ${result.providerName} ${result.providerBaseUrl || ""} ${result.modelId} ${result.adapterId || ""} ${result.invocationProfile || ""} ${result.endpointFamily || ""} ${result.errorClass || ""} ${result.errorMessage || ""}`.toLowerCase();
    return haystack.includes(query.toLowerCase());
  });

  const grouped = useMemo(() => groupResults(filtered), [filtered]);
  const groupedByRunCase = useMemo(() => groupResultsByRunCase(filtered), [filtered]);
  const mediaItems = useMemo(() => mediaItemsForResults(filtered), [filtered]);
  const activeMedia = mediaViewerIndex == null ? null : mediaItems[mediaViewerIndex] || null;

  const openMediaViewer = (result: ResultRecord) => {
    const firstIndex = mediaItems.findIndex((item) => item.result.id === result.id);
    if (firstIndex >= 0) {
      setMediaViewerIndex(firstIndex);
    }
  };

  const moveMediaViewer = (direction: -1 | 1) => {
    if (mediaItems.length === 0) {
      return;
    }
    setMediaViewerIndex((current) => {
      const value = current ?? 0;
      return (value + direction + mediaItems.length) % mediaItems.length;
    });
  };

  const resultColumns: ColumnsType<ResultRecord> = [
    { title: t("results.result"), dataIndex: "id", width: 96 },
    ...(groupMode === "provider_model" ? [
      { title: t("common.run"), dataIndex: "runId", width: 96 },
      { title: t("common.case"), dataIndex: "caseName", width: 190 },
    ] as ColumnsType<ResultRecord> : []),
    ...(groupMode === "run_case" ? [
      { title: t("common.provider"), dataIndex: "providerName", width: 160 },
      { title: t("common.model"), dataIndex: "modelId", width: 230 },
    ] as ColumnsType<ResultRecord> : []),
    { title: t("common.capability"), dataIndex: "capability", width: 120, render: (capability) => <Tag>{labels.capability[capability as keyof typeof labels.capability] || capability}</Tag> },
    { title: t("common.status"), dataIndex: "status", width: 110, render: (status) => <ResultStatusTag status={status} /> },
    { title: t("results.httpStatus"), dataIndex: "providerStatusCode", width: 100, render: (value) => value || "-" },
    { title: t("results.assertions"), key: "assertions", width: 100, render: (_, result) => `${result.assertionsPassed}/${result.assertionsTotal}` },
    { title: t("common.latency"), dataIndex: "latencyMs", width: 110, render: formatLatency },
    {
      title: t("results.media"),
      key: "artifacts",
      width: 132,
      render: (_, result) => renderArtifactSummary(result, () => openMediaViewer(result)),
    },
    { title: t("results.errorClass"), dataIndex: "errorClass", width: 170, render: (error) => error ? <Tag color="error">{error}</Tag> : "-" },
    {
      title: t("common.actions"),
      key: "actions",
      width: 110,
      render: (_, result) => <Button size="small" icon={<FileSearchOutlined />} onClick={() => setSelectedResult(result)}>{t("results.drillDown")}</Button>,
    },
  ];

  const resultTable = (results: ResultRecord[], keyPrefix: string) => (
    <Table
      rowKey="id"
      className="result-evidence-table"
      size="small"
      columns={resultColumns}
      dataSource={results}
      scroll={{ x: groupMode === "run_case" ? 1320 : 1240 }}
      pagination={results.length > 12 ? { pageSize: 12, showSizeChanger: true } : false}
      locale={{ emptyText: <Empty description={t("common.empty")} image={Empty.PRESENTED_IMAGE_SIMPLE} /> }}
      data-testid={`result-table-${keyPrefix}`}
    />
  );

  const groupStats = (results: ResultRecord[]) => {
    const passed = results.filter((result) => result.status === "passed").length;
    const failed = results.filter((result) => ["failed", "error", "timed_out"].includes(result.status)).length;
    const media = results.reduce((count, result) => count + mediaArtifacts(result).length, 0);
    return { passed, failed, media };
  };

  const renderGroupMeta = (results: ResultRecord[]) => {
    const stats = groupStats(results);
    return (
      <Space wrap size={6}>
        <Tag>{t("results.resultCount", { count: results.length })}</Tag>
        <Tag color="success">{t("results.passedCount", { count: stats.passed })}</Tag>
        {stats.failed > 0 ? <Tag color="error">{t("results.issueCount", { count: stats.failed })}</Tag> : null}
        {stats.media > 0 ? <Tag color="blue">{t("results.mediaCount", { count: stats.media })}</Tag> : null}
      </Space>
    );
  };

  const groupedContent = groupMode === "run_case" ? (
    <div className="result-group-list">
      {groupedByRunCase.map((run) => (
        <section className="result-group-section" key={run.key}>
          <div className="result-group-header">
            <div>
              <Space>
                <PartitionOutlined />
                <Typography.Text strong>{t("results.runGroup", { run: run.runId, count: run.results.length })}</Typography.Text>
              </Space>
              <Typography.Text className="table-subtext" type="secondary">{run.suiteName || "-"}</Typography.Text>
            </div>
            {renderGroupMeta(run.results)}
          </div>
          {run.cases.map((caseGroup) => (
            <div className="result-subgroup" key={caseGroup.key}>
              <div className="result-subgroup-header">
                <Typography.Text strong>{caseGroup.caseName}</Typography.Text>
                {renderGroupMeta(caseGroup.results)}
              </div>
              {resultTable(caseGroup.results, caseGroup.key)}
            </div>
          ))}
        </section>
      ))}
    </div>
  ) : (
    <div className="result-group-list">
      {grouped.map((provider) => (
        <section className="result-group-section" key={provider.key}>
          <div className="result-group-header">
            <div>
              <Space>
                <ApiOutlined />
                <Typography.Text strong>{t("results.providerGroup", { name: provider.providerName, count: provider.results.length })}</Typography.Text>
              </Space>
              <Typography.Text className="table-subtext" type="secondary">{provider.providerBaseUrl || "-"}</Typography.Text>
            </div>
            {renderGroupMeta(provider.results)}
          </div>
          {provider.models.map((model) => (
            <div className="result-subgroup" key={model.key}>
              <div className="result-subgroup-header">
                <Typography.Text strong>{model.modelId}</Typography.Text>
                {renderGroupMeta(model.results)}
              </div>
              {resultTable(model.results, model.key)}
            </div>
          ))}
        </section>
      ))}
    </div>
  );

  if (loading || !data) {
    return <LoadingState />;
  }

  return (
    <PageScaffold
      title={t("page.results.title")}
      description={t("page.results.description")}
      actions={
        <>
          <Tooltip title={lastUpdatedAt ? t("common.lastUpdated", { time: new Date(lastUpdatedAt).toLocaleTimeString() }) : t("common.autoRefresh")}>
            <Tag color={refreshing ? "processing" : "default"}>{refreshing ? t("common.updating") : t("common.autoRefresh")}</Tag>
          </Tooltip>
          <Button icon={<ReloadOutlined spin={refreshing} />} onClick={reload}>{t("common.refresh")}</Button>
        </>
      }
    >
      <Panel>
        <div className="filter-row">
          <Input prefix={<FilterOutlined />} placeholder={t("results.filterPlaceholder")} value={query} onChange={(event) => setQuery(event.target.value)} allowClear />
          <Select
            value={runFilter}
            onChange={setRunFilter}
            style={{ width: 260 }}
            options={[
              { value: "latest", label: latestRunId ? t("results.latestRunOption", { run: latestRunId }) : t("results.latestRun") },
              { value: "all", label: t("results.allLoadedRuns") },
              ...runOptions.map((run) => ({ value: run.runId, label: t("results.runOption", { run: run.runId, count: run.results }) })),
            ]}
          />
          <Segmented
            value={groupMode}
            onChange={(value) => setGroupMode(value as GroupMode)}
            options={[
              { value: "run_case", label: t("results.groupByRunCase") },
              { value: "provider_model", label: t("results.groupByProviderModel") },
            ]}
          />
          <Select
            placeholder={t("common.status")}
            value={statusFilter}
            onChange={setStatusFilter}
            allowClear
            style={{ width: 180 }}
            options={["passed", "failed", "error", "skipped", "canceled", "timed_out"].map((value) => ({ value, label: labels.result[value as keyof typeof labels.result] || value }))}
          />
        </div>
        {filtered.length > 0 ? groupedContent : <Empty description={t("common.empty")} image={Empty.PRESENTED_IMAGE_SIMPLE} />}
      </Panel>

      <Modal
        className="media-preview-modal"
        title={activeMedia ? t("results.mediaPreviewFor", { model: activeMedia.result.modelId }) : t("results.mediaPreview")}
        open={Boolean(activeMedia)}
        onCancel={() => setMediaViewerIndex(null)}
        footer={null}
        width="min(1180px, 92vw)"
      >
        {activeMedia ? (
          <div className="media-preview-layout">
            <div className="media-preview-main">
              <Button className="media-preview-nav left" aria-label={t("common.previous")} icon={<LeftOutlined />} onClick={() => moveMediaViewer(-1)} disabled={mediaItems.length <= 1} />
              <div className="media-preview-stage">
                {renderArtifactPreview(activeMedia.artifact) || <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t("results.noPreviewableArtifacts")} />}
              </div>
              <Button className="media-preview-nav right" aria-label={t("common.next")} icon={<RightOutlined />} onClick={() => moveMediaViewer(1)} disabled={mediaItems.length <= 1} />
            </div>
            <div className="media-preview-info">
              <div>
                <Typography.Title level={5}>{artifactLabel(activeMedia.artifact)}</Typography.Title>
                <Typography.Text type="secondary">{activeMedia.result.providerName} / {activeMedia.result.modelId}</Typography.Text>
              </div>
              <Space wrap>
                <ResultStatusTag status={activeMedia.result.status} />
                <Tag>{labels.capability[activeMedia.result.capability]}</Tag>
                <Tag>{formatLatency(activeMedia.result.latencyMs)}</Tag>
              </Space>
              <Space wrap>
                {artifactDownloadUrl(activeMedia.artifact) ? (
                  <Button icon={<DownloadOutlined />} href={artifactDownloadUrl(activeMedia.artifact)} target="_blank" rel="noreferrer">
                    {t("common.download")}
                  </Button>
                ) : null}
                <Button icon={<FileSearchOutlined />} onClick={() => setSelectedResult(activeMedia.result)}>
                  {t("results.openResultDetail")}
                </Button>
              </Space>
            </div>
            <div className="media-preview-filmstrip" role="list">
              {mediaItems.map((item, index) => {
                const kind = artifactMediaKind(item.artifact);
                const preview = kind === "image" ? renderArtifactPreview(item.artifact) : null;
                const icon = kind === "audio" ? <CustomerServiceOutlined /> : kind === "video" ? <VideoCameraOutlined /> : <PictureOutlined />;
                return (
                  <button
                    className={index === mediaViewerIndex ? "media-filmstrip-item active" : "media-filmstrip-item"}
                    key={item.key}
                    type="button"
                    onClick={() => setMediaViewerIndex(index)}
                    aria-label={t("results.switchMedia", { index: index + 1 })}
                  >
                    <span className="media-filmstrip-thumb">{preview || icon}</span>
                    <span>{item.result.modelId}</span>
                  </button>
                );
              })}
            </div>
          </div>
        ) : null}
      </Modal>

      <Drawer title={selectedResult ? t("results.detail", { id: selectedResult.id }) : t("common.detail")} open={Boolean(selectedResult)} onClose={() => setSelectedResult(null)} width={980}>
        {selectedResult ? (
          <Space direction="vertical" style={{ width: "100%" }} size={18}>
            <Descriptions bordered size="small" column={2}>
              <Descriptions.Item label={t("common.status")}><ResultStatusTag status={selectedResult.status} /></Descriptions.Item>
              <Descriptions.Item label={t("common.capability")}>{labels.capability[selectedResult.capability]}</Descriptions.Item>
              <Descriptions.Item label={t("common.provider")}>{selectedResult.providerName}</Descriptions.Item>
              <Descriptions.Item label={t("common.model")}>{selectedResult.modelId}</Descriptions.Item>
              <Descriptions.Item label={t("results.modelBrand")}>{selectedResult.modelBrand || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.modelFamily")}>{selectedResult.modelFamily || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.modelModality")}>{selectedResult.modelModality || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.adapter")}>{selectedResult.adapterId || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.invocationProfile")}>{selectedResult.invocationProfile || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.invocationMode")}>{selectedResult.invocationMode || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.endpointFamily")}>{selectedResult.endpointFamily || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.profileSource")}>{selectedResult.profileSource || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.baseUrl")} span={2}>{selectedResult.providerBaseUrl || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.httpStatus")}>{selectedResult.providerStatusCode || "-"}</Descriptions.Item>
              <Descriptions.Item label={t("results.assertions")}>{selectedResult.assertionsPassed}/{selectedResult.assertionsTotal}</Descriptions.Item>
              <Descriptions.Item label={t("common.latency")}>{formatLatency(selectedResult.latencyMs)}</Descriptions.Item>
              <Descriptions.Item label={t("results.ttfb")}>{formatLatency(selectedResult.ttfbMs)}</Descriptions.Item>
              <Descriptions.Item label={t("common.cost")}>{formatCurrency(selectedResult.costUsd)}</Descriptions.Item>
              <Descriptions.Item label={t("results.streamEvents")}>{selectedResult.streamEvents}</Descriptions.Item>
              <Descriptions.Item label={t("common.error")} span={2}>{selectedResult.errorClass ? `${selectedResult.errorClass}: ${selectedResult.errorMessage || ""}` : "-"}</Descriptions.Item>
            </Descriptions>

            <div className="result-media-section">
              <div className="result-media-header">
                <Space size={8}>
                  <PictureOutlined />
                  <Typography.Title level={5}>{t("results.mediaPreview")}</Typography.Title>
                  <Tag>{t("results.artifactCount", { count: selectedResult.artifacts.length })}</Tag>
                </Space>
                <Typography.Text type="secondary">{t("results.largePayloadHint")}</Typography.Text>
              </div>
              {mediaArtifacts(selectedResult).length > 0 ? (
                <div className="artifact-gallery">
                  {mediaArtifacts(selectedResult).map((artifact) => renderArtifactTile(artifact, t("common.download")))}
                </div>
              ) : (
                <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t("results.noPreviewableArtifacts")} />
              )}
            </div>

            <Tabs
              items={[
                {
                  key: "summary",
                  label: t("common.details"),
                  children: (
                    <Space direction="vertical" style={{ width: "100%" }} size={12}>
                      <div className="drawer-grid">
                        <div>
                          <Typography.Title level={5}>{t("results.route")}</Typography.Title>
                          <JsonBlock value={selectedResult.profileSnapshot || {
                            adapterId: selectedResult.adapterId,
                            endpointFamily: selectedResult.endpointFamily,
                            invocationMode: selectedResult.invocationMode,
                            invocationProfile: selectedResult.invocationProfile,
                            profileSource: selectedResult.profileSource,
                          }} />
                        </div>
                        <div>
                          <Typography.Title level={5}>{t("results.outputSummary")}</Typography.Title>
                          <JsonBlock value={selectedResult.outputSummary || selectedResult.normalizedResponse} />
                        </div>
                        <div>
                          <Typography.Title level={5}>{t("results.assertionSummary")}</Typography.Title>
                          <JsonBlock value={selectedResult.assertionSummary || { passed: selectedResult.assertionsPassed, total: selectedResult.assertionsTotal }} />
                        </div>
                      </div>
                      <div className="drawer-grid">
                        <div>
                          <Typography.Title level={5}>{t("results.requestBody")}</Typography.Title>
                          <JsonBlock value={requestBody(selectedResult)} maxHeight={220} />
                        </div>
                        <div>
                          <Typography.Title level={5}>{t("results.responseBody")}</Typography.Title>
                          <JsonBlock value={responseBody(selectedResult)} maxHeight={220} />
                        </div>
                      </div>
                    </Space>
                  ),
                },
                {
                  key: "request",
                  label: t("results.rawRequest"),
                  children: (
                    <Space direction="vertical" style={{ width: "100%" }} size={12}>
                      <JsonBlock value={selectedResult.rawRequest || selectedResult.normalizedRequest} maxHeight={260} />
                      <Typography.Title level={5}>{t("results.requestBody")}</Typography.Title>
                      <JsonBlock value={requestBody(selectedResult)} />
                    </Space>
                  ),
                },
                {
                  key: "response",
                  label: t("results.rawResponse"),
                  children: (
                    <Space direction="vertical" style={{ width: "100%" }} size={12}>
                      <JsonBlock value={selectedResult.rawResponse || selectedResult.normalizedResponse} maxHeight={260} />
                      <Typography.Title level={5}>{t("results.responseBody")}</Typography.Title>
                      <JsonBlock value={responseBody(selectedResult)} />
                    </Space>
                  ),
                },
                {
                  key: "attempts",
                  label: t("tabs.attempts"),
                  children: (
                    <Timeline
                      items={selectedResult.attempts.map((attempt) => ({
                        color: attempt.status === "passed" ? "green" : attempt.status === "failed" ? "red" : "blue",
                        children: (
                          <Space direction="vertical" style={{ width: "100%" }} size={8}>
                            <Space wrap>
                              <Typography.Text strong>{t("results.attemptLine", { status: labels.result[attempt.status], duration: formatLatency(attempt.durationMs) })}</Typography.Text>
                              {attempt.errorClass ? <Tag color="error">{attempt.errorClass}</Tag> : null}
                              {attempt.retryReason ? <Tag color="warning">{attempt.retryReason}</Tag> : null}
                            </Space>
                            <Typography.Text type="secondary">{attempt.startedAt} / {attempt.traceId || "-"}</Typography.Text>
                            <div className="drawer-grid">
                              <JsonBlock value={attempt.requestMetadata || {}} maxHeight={220} />
                              <JsonBlock value={attempt.responseMetadata || {}} maxHeight={220} />
                            </div>
                          </Space>
                        ),
                      }))}
                    />
                  ),
                },
                {
                  key: "stream",
                  label: t("results.streamMetrics"),
                  children: <JsonBlock value={selectedResult.streamMetrics || { event_count: selectedResult.streamEvents }} />,
                },
              ]}
            />

            <Typography.Title level={5}>{t("results.artifacts")}</Typography.Title>
            <List
              size="small"
              dataSource={selectedResult.artifacts}
              locale={{ emptyText: t("results.noArtifacts") }}
              renderItem={(artifact) => (
                <List.Item
                  actions={[
                    <Tag key="redaction" color={artifact.redactionState === "redacted" ? "warning" : "success"}>{artifact.redactionState || "safe"}</Tag>,
                    artifactDownloadUrl(artifact) ? (
                      <Button key="download" size="small" icon={<DownloadOutlined />} href={artifactDownloadUrl(artifact)} target="_blank" rel="noreferrer">
                        {t("common.download")}
                      </Button>
                    ) : null,
                  ]}
                >
                  <List.Item.Meta
                    title={artifact.name || `${artifact.kind} #${artifact.id}`}
                    description={
                      <Space direction="vertical" size={6}>
                        <Typography.Text type="secondary">{`${artifact.mimeType || "application/octet-stream"} / ${Math.round((artifact.sizeBytes || 0) / 1024)} KB`}</Typography.Text>
                        {canPreviewArtifact(artifact) ? renderArtifactTile(artifact, t("common.download"), true) : null}
                      </Space>
                    }
                  />
                </List.Item>
              )}
            />
          </Space>
        ) : null}
      </Drawer>
    </PageScaffold>
  );
}
