import { useState } from "react";
import { DownloadOutlined, FileAddOutlined, ReloadOutlined } from "@ant-design/icons";
import { App, Button, Descriptions, Form, Input, Modal, Select, Space, Table, Tag, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { LoadingState } from "../components/LoadingState";
import { MetricStrip } from "../components/MetricStrip";
import { PageScaffold, Panel } from "../components/PageScaffold";
import { formatPercent } from "../lib/format";
import { platformApi } from "../api/platformApi";
import { useApiResource } from "../hooks";
import { useI18n } from "../i18n";
import type { ReportExport } from "../types";

export function ReportsPage() {
  const { message } = App.useApp();
  const { status: labels, t } = useI18n();
  const { data, loading, reload } = useApiResource(() => platformApi.listReports());
  const [exportOpen, setExportOpen] = useState(false);
  const [form] = Form.useForm();

  const columns: ColumnsType<ReportExport> = [
    { title: t("reports.export"), dataIndex: "name", width: 240 },
    { title: t("common.format"), dataIndex: "format", width: 100, render: (format) => <Tag>{format}</Tag> },
    { title: t("common.status"), dataIndex: "status", width: 110, render: (status) => <Tag color={status === "ready" ? "success" : status === "failed" ? "error" : "processing"}>{labels.export[status as keyof typeof labels.export] || status}</Tag> },
    { title: t("common.scope"), dataIndex: "scope" },
    { title: t("reports.requestedBy"), dataIndex: "requestedBy", width: 180 },
    { title: t("common.created"), dataIndex: "createdAt", width: 220 },
    {
      title: t("common.download"),
      key: "download",
      width: 130,
      render: (_, record) => (
        <Button size="small" icon={<DownloadOutlined />} disabled={record.status !== "ready" || !record.artifact?.downloadUrl} href={record.artifact?.downloadUrl} target="_blank" rel="noreferrer">
          {t("common.download")}
        </Button>
      ),
    },
  ];

  if (loading || !data) {
    return <LoadingState />;
  }

  return (
    <PageScaffold
      title={t("page.reports.title")}
      description={t("page.reports.description")}
      actions={
        <>
          <Button icon={<ReloadOutlined />} onClick={reload}>{t("common.refresh")}</Button>
          <Button type="primary" icon={<FileAddOutlined />} onClick={() => setExportOpen(true)}>{t("reports.createExport")}</Button>
        </>
      }
    >
      <MetricStrip
        metrics={[
          { label: t("reports.newlyFailing"), value: data.comparison.newlyFailing },
          { label: t("reports.newlyPassing"), value: data.comparison.newlyPassing },
          { label: t("reports.latencyDrift"), value: formatPercent(data.comparison.latencyDriftPct) },
          { label: t("reports.costDrift"), value: formatPercent(data.comparison.costDriftPct) },
          { label: t("reports.capabilityDrift"), value: data.comparison.capabilityDrift.length },
        ]}
      />

      <div className="dashboard-grid">
        <Panel>
          <Typography.Title level={4}>{t("reports.runComparison")}</Typography.Title>
          <Descriptions bordered size="small" column={1}>
            <Descriptions.Item label={t("reports.baseRun")}>{data.comparison.baseRunId || "-"}</Descriptions.Item>
            <Descriptions.Item label={t("reports.compareRun")}>{data.comparison.compareRunId || "-"}</Descriptions.Item>
            <Descriptions.Item label={t("reports.changedCapabilityEvidence")}>
              <Space direction="vertical" size={4}>
                {data.comparison.capabilityDrift.map((item) => <Typography.Text key={item}>{item}</Typography.Text>)}
              </Space>
            </Descriptions.Item>
          </Descriptions>
        </Panel>
        <Panel className="wide-panel">
          <div className="panel-title-row">
            <Typography.Title level={4}>{t("reports.exportHistory")}</Typography.Title>
            <Typography.Text type="secondary">{t("reports.exportHint")}</Typography.Text>
          </div>
          <Table rowKey="id" size="small" columns={columns} dataSource={data.exports} scroll={{ x: 1180 }} pagination={false} />
        </Panel>
      </div>

      <Modal
        title={t("reports.createModal")}
        open={exportOpen}
        onCancel={() => setExportOpen(false)}
        onOk={async () => {
          const values = await form.validateFields();
          await platformApi.createExport(values);
          message.success(t("reports.exportQueued"));
          setExportOpen(false);
          form.resetFields();
          await reload();
        }}
        okText={t("reports.queueExport")}
      >
        <Form form={form} layout="vertical" initialValues={{ format: "xlsx", scope: "Latest smoke run" }}>
          <Form.Item name="name" label={t("reports.exportName")} rules={[{ required: true }]}>
            <Input placeholder="Weekly smoke summary" />
          </Form.Item>
          <Form.Item name="format" label={t("common.format")} rules={[{ required: true }]}>
            <Select options={["json", "csv", "xlsx", "html"].map((value) => ({ value, label: value }))} />
          </Form.Item>
          <Form.Item name="scope" label={t("common.scope")} rules={[{ required: true }]}>
            <Input />
          </Form.Item>
        </Form>
      </Modal>
    </PageScaffold>
  );
}
