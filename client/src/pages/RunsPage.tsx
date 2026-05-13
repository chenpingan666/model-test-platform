import { useMemo, useState } from "react";
import { ApiOutlined, PauseCircleOutlined, PlayCircleOutlined, StopOutlined, SyncOutlined } from "@ant-design/icons";
import { App, Button, Descriptions, Drawer, Empty, Popconfirm, Progress, Space, Spin, Table, Tag, Tooltip, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { LoadingState } from "../components/LoadingState";
import { MetricStrip } from "../components/MetricStrip";
import { PageScaffold, Panel } from "../components/PageScaffold";
import { formatCurrency, formatLatency, progressPercent } from "../lib/format";
import { RunStatusTag } from "../lib/status";
import { platformApi } from "../api/platformApi";
import { useApiResource } from "../hooks";
import { useI18n } from "../i18n";
import type { RunJob, RunRecord } from "../types";

type JobModelGroup = {
  key: string;
  providerName: string;
  providerBaseUrl?: string;
  modelId: string;
  jobs: RunJob[];
};

type JobProviderGroup = {
  key: string;
  providerName: string;
  providerBaseUrl?: string;
  jobs: RunJob[];
  models: JobModelGroup[];
};

function groupJobs(jobs: RunJob[]): JobProviderGroup[] {
  const providers = new Map<string, JobProviderGroup>();
  for (const job of jobs) {
    const providerKey = job.providerId || job.providerName;
    let provider = providers.get(providerKey);
    if (!provider) {
      provider = {
        key: providerKey,
        providerName: job.providerName,
        providerBaseUrl: job.providerBaseUrl,
        jobs: [],
        models: [],
      };
      providers.set(providerKey, provider);
    }
    provider.jobs.push(job);
  }

  return Array.from(providers.values()).map((provider) => {
    const models = new Map<string, JobModelGroup>();
    for (const job of provider.jobs) {
      const modelKey = `${provider.key}:${job.modelRecordId || job.modelId}`;
      let model = models.get(modelKey);
      if (!model) {
        model = {
          key: modelKey,
          providerName: job.providerName,
          providerBaseUrl: job.providerBaseUrl,
          modelId: job.modelId,
          jobs: [],
        };
        models.set(modelKey, model);
      }
      model.jobs.push(job);
    }
    return { ...provider, models: Array.from(models.values()) };
  });
}

export function RunsPage() {
  const { message } = App.useApp();
  const { status: labels, t } = useI18n();
  const { data, loading, refreshing, lastUpdatedAt, reload } = useApiResource(() => platformApi.listRuns(), {
    pollIntervalMs: (records) => records?.some((run) => ["pending", "queued", "running"].includes(run.status)) ? 5000 : 15000,
    hiddenPollIntervalMs: 60000,
  });
  const [selectedRun, setSelectedRun] = useState<RunRecord | null>(null);
  const [runDetailLoading, setRunDetailLoading] = useState(false);
  const runs = data || [];
  const activeRun = runs.find((run) => run.status === "running") || runs[0];
  const selectedJobGroups = useMemo(() => groupJobs(selectedRun?.jobs || []), [selectedRun]);

  const handleAction = async (run: RunRecord, action: "pause" | "resume" | "cancel") => {
    await platformApi.runAction(run.id, action);
    message.success(t("runs.actionConfirmed", { action: t(`common.${action}`).toLowerCase(), id: run.id }));
    await reload();
  };

  const openRunDetail = async (run: RunRecord) => {
    setSelectedRun(run);
    setRunDetailLoading(true);
    try {
      const response = await platformApi.getRun(run.id);
      setSelectedRun(response.data);
    } catch {
      // The API client already surfaces the request error with its request id.
    } finally {
      setRunDetailLoading(false);
    }
  };

  const runColumns: ColumnsType<RunRecord> = [
    { title: t("common.run"), dataIndex: "id", width: 140 },
    { title: t("common.suite"), dataIndex: "suiteName", width: 220 },
    { title: t("common.status"), dataIndex: "status", width: 110, render: (status) => <RunStatusTag status={status} /> },
    {
      title: t("runs.activeProgress"),
      dataIndex: "progress",
      width: 190,
      render: (progress: number, run) => <Progress percent={progressPercent(progress)} size="small" status={run.status === "failed" ? "exception" : undefined} />,
    },
    { title: t("runs.totalJobs"), dataIndex: "totalJobs", width: 90 },
    { title: t("runs.passed"), dataIndex: "passed", width: 90 },
    { title: t("runs.failed"), dataIndex: "failed", width: 90 },
    { title: t("runs.errored"), dataIndex: "errored", width: 90 },
    { title: t("common.cost"), dataIndex: "estimatedCostUsd", width: 120, render: formatCurrency },
    {
      title: t("common.actions"),
      key: "actions",
      width: 260,
      render: (_, run) => (
        <Space>
          <Button size="small" onClick={() => openRunDetail(run)}>{t("common.detail")}</Button>
          <Button size="small" icon={<PauseCircleOutlined />} disabled={run.status !== "running"} onClick={() => handleAction(run, "pause")}>{t("common.pause")}</Button>
          <Button size="small" icon={<PlayCircleOutlined />} disabled={run.status !== "paused"} onClick={() => handleAction(run, "resume")}>{t("common.resume")}</Button>
          <Popconfirm title={t("runs.cancelConfirm")} onConfirm={() => handleAction(run, "cancel")}>
            <Button size="small" danger icon={<StopOutlined />} disabled={!["running", "paused", "queued"].includes(run.status)}>{t("common.cancel")}</Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  const jobColumns: ColumnsType<RunJob> = [
    { title: "Job", dataIndex: "id", width: 90 },
    { title: t("common.case"), dataIndex: "caseName", width: 220 },
    { title: t("common.capability"), dataIndex: "capability", width: 120, render: (capability) => capability ? <Tag>{labels.capability[capability as keyof typeof labels.capability] || capability}</Tag> : "-" },
    { title: t("common.status"), dataIndex: "status", width: 110, render: (status) => <Tag color={status === "finished" ? "success" : status === "retrying" ? "warning" : "processing"}>{status === "retrying" ? "retrying" : labels.run[status as keyof typeof labels.run] || status}</Tag> },
    { title: t("common.attempts"), dataIndex: "attempts", width: 90 },
    { title: t("common.queue"), dataIndex: "queue", width: 100 },
    { title: t("common.latency"), dataIndex: "latencyMs", width: 100, render: formatLatency },
    { title: t("results.errorClass"), dataIndex: "errorClass", width: 160, render: (error) => error ? <Tag color="error">{error}</Tag> : "-" },
  ];

  const providerColumns: ColumnsType<JobProviderGroup> = [
    {
      title: t("results.groupByProviderModel"),
      dataIndex: "providerName",
      render: (_, group) => (
        <Space direction="vertical" size={0}>
          <Space>
            <ApiOutlined />
            <Typography.Text strong>{t("results.providerGroup", { name: group.providerName, count: group.jobs.length })}</Typography.Text>
          </Space>
          <Typography.Text className="table-subtext" type="secondary">{group.providerBaseUrl || "-"}</Typography.Text>
        </Space>
      ),
    },
  ];

  const modelColumns: ColumnsType<JobModelGroup> = [
    {
      title: t("common.model"),
      dataIndex: "modelId",
      render: (_, group) => (
        <Space direction="vertical" size={0}>
          <Typography.Text strong>{t("results.modelGroup", { model: group.modelId, count: group.jobs.length })}</Typography.Text>
          <Typography.Text className="table-subtext" type="secondary">{group.providerBaseUrl || "-"}</Typography.Text>
        </Space>
      ),
    },
  ];

  if (loading || !data) {
    return <LoadingState />;
  }

  const groupedJobTable = (groups: JobProviderGroup[]) => (
    <Table
      rowKey="key"
      size="small"
      columns={providerColumns}
      dataSource={groups}
      pagination={false}
      locale={{ emptyText: t("runs.noActiveJobs") }}
      expandable={{
        defaultExpandAllRows: false,
        expandedRowRender: (provider) => (
          <Table
            rowKey="key"
            size="small"
            columns={modelColumns}
            dataSource={provider.models}
            pagination={false}
            expandable={{
              defaultExpandAllRows: false,
              expandedRowRender: (model) => (
                <Table
                  rowKey="id"
                  size="small"
                  columns={jobColumns}
                  dataSource={model.jobs}
                  scroll={{ x: 980 }}
                  pagination={{ pageSize: 50, showSizeChanger: true }}
                />
              ),
            }}
          />
        ),
      }}
    />
  );

  return (
    <PageScaffold
      title={t("page.runs.title")}
      description={t("page.runs.description")}
      actions={
        <>
          <Tooltip title={lastUpdatedAt ? t("common.lastUpdated", { time: new Date(lastUpdatedAt).toLocaleTimeString() }) : t("common.autoRefresh")}>
            <Tag color={refreshing ? "processing" : "default"}>{refreshing ? t("common.updating") : t("common.autoRefresh")}</Tag>
          </Tooltip>
          <Button icon={<SyncOutlined spin={refreshing} />} onClick={reload}>{t("common.refresh")}</Button>
        </>
      }
    >
      {activeRun ? (
        <MetricStrip
          metrics={[
            { label: t("runs.activeProgress"), value: `${progressPercent(activeRun.progress)}%` },
            { label: t("runs.totalJobs"), value: activeRun.totalJobs },
            { label: t("runs.passed"), value: activeRun.passed },
            { label: t("runs.failed"), value: activeRun.failed },
            { label: t("runs.errored"), value: activeRun.errored },
            { label: t("runs.queued"), value: activeRun.queued },
            { label: t("runs.runCost"), value: formatCurrency(activeRun.estimatedCostUsd) },
          ]}
        />
      ) : null}

      <Panel>
        <div className="panel-title-row">
          <Typography.Title level={4}>{t("runs.history")}</Typography.Title>
          <Typography.Text type="secondary">{t("runs.pollingHint")}</Typography.Text>
        </div>
        <Table
          rowKey="id"
          size="small"
          columns={runColumns}
          dataSource={runs}
          scroll={{ x: 1320 }}
          pagination={false}
          locale={{ emptyText: <Empty description={t("runs.noRunsDescription")} image={Empty.PRESENTED_IMAGE_SIMPLE} /> }}
        />
      </Panel>

      {activeRun ? (
        <Panel>
          <div className="panel-title-row">
            <Typography.Title level={4}>{t("runs.activeJobs")}</Typography.Title>
            <Tag>{activeRun.id}</Tag>
          </div>
          <Empty description={t("runs.jobsLazyHint")}>
            <Button size="small" onClick={() => openRunDetail(activeRun)}>{t("runs.openJobDetail")}</Button>
          </Empty>
        </Panel>
      ) : (
        <Panel>
          <Empty description={t("runs.noRunsTitle")} />
        </Panel>
      )}

      <Drawer title={selectedRun ? t("runs.detail", { id: selectedRun.id }) : t("common.detail")} open={Boolean(selectedRun)} onClose={() => setSelectedRun(null)} width={880}>
        {selectedRun ? (
          <Space direction="vertical" style={{ width: "100%" }} size={16}>
            <Descriptions bordered size="small" column={2}>
              <Descriptions.Item label={t("common.suite")}>{selectedRun.suiteName}</Descriptions.Item>
              <Descriptions.Item label={t("common.status")}><RunStatusTag status={selectedRun.status} /></Descriptions.Item>
              <Descriptions.Item label={t("runs.activeProgress")}>{progressPercent(selectedRun.progress)}%</Descriptions.Item>
              <Descriptions.Item label={t("common.cost")}>{formatCurrency(selectedRun.estimatedCostUsd)}</Descriptions.Item>
              <Descriptions.Item label={t("runs.initiatedBy")}>{selectedRun.initiatedBy}</Descriptions.Item>
              <Descriptions.Item label={t("common.started")}>{selectedRun.startedAt}</Descriptions.Item>
            </Descriptions>
            {runDetailLoading ? (
              <Spin />
            ) : selectedRun.jobs.length > 0 ? (
              <>
                {selectedRun.jobs.length < selectedRun.totalJobs ? (
                  <Typography.Text type="secondary">{t("runs.partialJobs", { shown: selectedRun.jobs.length, total: selectedRun.totalJobs })}</Typography.Text>
                ) : null}
                {groupedJobTable(selectedJobGroups)}
              </>
            ) : (
              <Empty description={t("runs.noActiveJobs")} image={Empty.PRESENTED_IMAGE_SIMPLE} />
            )}
          </Space>
        ) : null}
      </Drawer>
    </PageScaffold>
  );
}
