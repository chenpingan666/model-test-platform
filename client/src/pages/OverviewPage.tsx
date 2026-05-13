import { useState } from "react";
import { AreaChartOutlined, ReloadOutlined } from "@ant-design/icons";
import { Button, Drawer, List, Progress, Space, Table, Tag, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { LoadingState } from "../components/LoadingState";
import { MetricStrip } from "../components/MetricStrip";
import { PageScaffold, Panel } from "../components/PageScaffold";
import { formatCurrency, formatLatency, formatPercent, progressPercent } from "../lib/format";
import { HealthTag, KeyStatusTag, RunStatusTag } from "../lib/status";
import { platformApi } from "../api/platformApi";
import { useApiResource } from "../hooks";
import { useI18n } from "../i18n";
import type { OverviewSummary, RunRecord } from "../types";

function FailureTrend({ summary, onOpen }: { summary: OverviewSummary; onOpen: () => void }) {
  const { t } = useI18n();
  const max = Math.max(...summary.failureTrends.map((item) => item.count), 1);
  if (summary.failureTrends.length === 0) {
    return <Typography.Text type="secondary">{t("overview.empty.trends")}</Typography.Text>;
  }

  return (
    <div className="trend-strip" role="button" tabIndex={0} onClick={onOpen} onKeyDown={(event) => event.key === "Enter" && onOpen()}>
      {summary.failureTrends.map((item) => (
        <div className="trend-day" key={`${item.day}-${item.errorClass}`}>
          <div className="trend-bar" style={{ height: `${Math.max(18, (item.count / max) * 92)}%` }} />
          <span>{item.day.replace("May ", "5/")}</span>
          <Typography.Text type="secondary">{item.count}</Typography.Text>
        </div>
      ))}
    </div>
  );
}

export function OverviewPage() {
  const { t } = useI18n();
  const { data, loading, reload } = useApiResource(() => platformApi.getOverview());
  const [trendOpen, setTrendOpen] = useState(false);

  const runColumns: ColumnsType<RunRecord> = [
    { title: t("common.run"), dataIndex: "id", width: 150 },
    { title: t("common.suite"), dataIndex: "suiteName" },
    {
      title: t("common.status"),
      dataIndex: "status",
      width: 96,
      render: (status) => <RunStatusTag status={status} />,
    },
    {
      title: t("runs.activeProgress"),
      dataIndex: "progress",
      width: 180,
      render: (progress: number, run) => <Progress percent={progressPercent(progress)} size="small" status={run.status === "failed" ? "exception" : undefined} />,
    },
    { title: t("runs.passed"), dataIndex: "passed", width: 88 },
    { title: t("runs.failed"), dataIndex: "failed", width: 88 },
    {
      title: t("common.cost"),
      dataIndex: "estimatedCostUsd",
      width: 110,
      render: formatCurrency,
    },
  ];

  if (loading || !data) {
    return <LoadingState />;
  }

  return (
    <PageScaffold
      title={t("page.overview.title")}
      description={t("page.overview.description")}
      actions={<Button icon={<ReloadOutlined />} onClick={reload}>{t("common.refresh")}</Button>}
    >
      <MetricStrip
        metrics={[
          { label: t("overview.metrics.activeProviders"), value: data.activeProviders },
          { label: t("overview.metrics.activeKeys"), value: data.activeKeys },
          { label: t("overview.metrics.availableModels"), value: data.availableModels },
          { label: t("overview.metrics.runningRuns"), value: data.runningRuns },
          { label: t("overview.metrics.passRate"), value: formatPercent(data.passRate) },
          { label: t("overview.metrics.failureRate"), value: formatPercent(data.failureRate) },
          { label: t("overview.metrics.avgLatency"), value: formatLatency(data.avgLatencyMs) },
          { label: t("overview.metrics.estCost"), value: formatCurrency(data.estimatedCostUsd) },
        ]}
      />

      <div className="dashboard-grid">
        <Panel>
          <div className="panel-title-row">
            <Typography.Title level={4}>{t("overview.providerHealth")}</Typography.Title>
            <Tag color="processing">{t("overview.p95Latency")}</Tag>
          </div>
          <List
            size="small"
            dataSource={data.providerHealth}
            renderItem={(item) => (
              <List.Item actions={[<HealthTag key="health" status={item.status} />, <Typography.Text key="latency">{formatLatency(item.latencyMs)}</Typography.Text>]}>
                <Typography.Text strong>{item.name}</Typography.Text>
              </List.Item>
            )}
          />
        </Panel>
        <Panel>
          <div className="panel-title-row">
            <Typography.Title level={4}>{t("overview.keyIssues")}</Typography.Title>
            <Tag color="warning">{t("overview.needReview", { count: data.keyIssues.length })}</Tag>
          </div>
          <List
            size="small"
            dataSource={data.keyIssues}
            renderItem={(item) => (
              <List.Item actions={[<KeyStatusTag key="status" status={item.status} />, <Typography.Text key="models">{t("overview.modelsCount", { count: item.accessibleModels })}</Typography.Text>]}>
                <Space direction="vertical" size={0}>
                  <Typography.Text strong>{item.label}</Typography.Text>
                  <Typography.Text type="secondary">{t("overview.keyIssueDetail", { quota: item.quotaRemaining, failures: item.recentFailures })}</Typography.Text>
                </Space>
              </List.Item>
            )}
          />
        </Panel>
        <Panel className="wide-panel">
          <div className="panel-title-row">
            <Typography.Title level={4}>{t("overview.failureTrend")}</Typography.Title>
            <Button size="small" icon={<AreaChartOutlined />} onClick={() => setTrendOpen(true)}>{t("overview.openDetails")}</Button>
          </div>
          <FailureTrend summary={data} onOpen={() => setTrendOpen(true)} />
        </Panel>
      </div>

      <Panel>
        <div className="panel-title-row">
          <Typography.Title level={4}>{t("overview.latestRuns")}</Typography.Title>
          <Typography.Text type="secondary">{t("overview.autoRefresh")}</Typography.Text>
        </div>
        <Table rowKey="id" size="small" columns={runColumns} dataSource={data.latestRuns} pagination={false} scroll={{ x: 760 }} />
      </Panel>

      <Drawer title={t("overview.failureTrendDetails")} open={trendOpen} onClose={() => setTrendOpen(false)} width={520}>
        <List
          dataSource={data.failureTrends}
          renderItem={(item) => (
              <List.Item actions={[<Tag key="class" color="error">{item.errorClass}</Tag>]}>
              <List.Item.Meta title={item.day} description={t("overview.classifiedFailures", { count: item.count })} />
            </List.Item>
          )}
        />
      </Drawer>
    </PageScaffold>
  );
}
