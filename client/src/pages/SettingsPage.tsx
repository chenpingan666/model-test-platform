import { useAtom } from "jotai";
import { Button, Descriptions, Form, Input, Select, Space, Switch, Tag, Typography } from "antd";
import { PageScaffold, Panel } from "../components/PageScaffold";
import { compactModeAtom, selectedWorkspaceAtom } from "../state/appStore";
import { useI18n } from "../i18n";

export function SettingsPage() {
  const { t } = useI18n();
  const [workspace, setWorkspace] = useAtom(selectedWorkspaceAtom);
  const [compact, setCompact] = useAtom(compactModeAtom);

  return (
    <PageScaffold title={t("page.settings.title")} description={t("page.settings.description")}>
      <div className="dashboard-grid">
        <Panel>
          <Typography.Title level={4}>{t("settings.preferences")}</Typography.Title>
          <Form layout="vertical">
            <Form.Item label={t("settings.workspace")}>
              <Select
                value={workspace}
                onChange={setWorkspace}
                options={["Production", "Staging", "Local"].map((value) => ({ value, label: value }))}
              />
            </Form.Item>
            <Form.Item label={t("settings.tableDensity")}>
              <Space>
                <Switch checked={compact} onChange={setCompact} />
                <Typography.Text>{compact ? t("settings.compact") : t("settings.comfortable")}</Typography.Text>
              </Space>
            </Form.Item>
            <Form.Item label={t("settings.apiBaseUrl")}>
              <Input value={import.meta.env.VITE_API_BASE_URL || "/api"} readOnly />
            </Form.Item>
            <Button type="primary">{t("settings.savePreferences")}</Button>
          </Form>
        </Panel>
        <Panel>
          <Typography.Title level={4}>{t("settings.securityPosture")}</Typography.Title>
          <Descriptions bordered size="small" column={1}>
            <Descriptions.Item label={t("settings.secretRendering")}><Tag color="success">{t("settings.redactedOnly")}</Tag></Descriptions.Item>
            <Descriptions.Item label={t("settings.requestIdHeader")}><Tag>X-Request-ID</Tag></Descriptions.Item>
            <Descriptions.Item label={t("settings.exportPolicy")}><Tag color="warning">{t("settings.redactedEvidence")}</Tag></Descriptions.Item>
            <Descriptions.Item label={t("settings.roles")}><Tag>{t("settings.adminPlaceholder")}</Tag></Descriptions.Item>
          </Descriptions>
        </Panel>
        <Panel className="wide-panel">
          <Typography.Title level={4}>{t("settings.runtimePlaceholders")}</Typography.Title>
          <Descriptions bordered size="small" column={2}>
            <Descriptions.Item label={t("settings.apiReadiness")}>{t("settings.pendingServerWorker")}</Descriptions.Item>
            <Descriptions.Item label={t("settings.redisQueues")}>{t("settings.queueList")}</Descriptions.Item>
            <Descriptions.Item label={t("settings.tracing")}>{t("settings.tracingPlaceholder")}</Descriptions.Item>
            <Descriptions.Item label={t("settings.pollingInterval")}>{t("settings.pollingValue")}</Descriptions.Item>
          </Descriptions>
        </Panel>
      </div>
    </PageScaffold>
  );
}
