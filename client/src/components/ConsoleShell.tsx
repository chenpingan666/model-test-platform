import type { ReactNode } from "react";
import { useMemo } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { useAtomValue } from "jotai";
import {
  ApiOutlined,
  BarChartOutlined,
  CloudServerOutlined,
  DashboardOutlined,
  ExperimentOutlined,
  FileSearchOutlined,
  PlayCircleOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  TranslationOutlined,
} from "@ant-design/icons";
import { Avatar, Badge, Button, Layout, Menu, Select, Space, Tabs, Typography } from "antd";
import { compactModeAtom, lastRequestIdAtom, selectedWorkspaceAtom } from "../state/appStore";
import { useI18n } from "../i18n";

const { Header, Content } = Layout;

const primaryNav = [
  { key: "/overview", icon: <DashboardOutlined />, labelKey: "nav.overview" },
  { key: "/providers", icon: <CloudServerOutlined />, labelKey: "nav.providers" },
  { key: "/models", icon: <ApiOutlined />, labelKey: "nav.models" },
  { key: "/suites", icon: <ExperimentOutlined />, labelKey: "nav.suites" },
  { key: "/runs", icon: <PlayCircleOutlined />, labelKey: "nav.runs" },
  { key: "/results", icon: <FileSearchOutlined />, labelKey: "nav.results" },
  { key: "/reports", icon: <BarChartOutlined />, labelKey: "nav.reports" },
  { key: "/settings", icon: <SettingOutlined />, labelKey: "nav.settings" },
];

const secondaryTabs: Record<string, Array<{ key: string; labelKey: string }>> = {
  "/overview": [
    { key: "health", labelKey: "tabs.health" },
    { key: "failures", labelKey: "tabs.failures" },
    { key: "cost", labelKey: "tabs.cost" },
  ],
  "/providers": [
    { key: "providers", labelKey: "tabs.providers" },
    { key: "keys", labelKey: "tabs.keys" },
    { key: "audit", labelKey: "tabs.audit" },
  ],
  "/models": [
    { key: "catalog", labelKey: "tabs.catalog" },
    { key: "matrix", labelKey: "tabs.matrix" },
    { key: "discovery", labelKey: "tabs.discovery" },
  ],
  "/suites": [
    { key: "suites", labelKey: "tabs.suites" },
    { key: "cases", labelKey: "tabs.cases" },
    { key: "fixtures", labelKey: "tabs.fixtures" },
    { key: "budgets", labelKey: "tabs.budgets" },
  ],
  "/runs": [
    { key: "active", labelKey: "tabs.active" },
    { key: "history", labelKey: "tabs.history" },
    { key: "jobs", labelKey: "tabs.jobs" },
  ],
  "/results": [
    { key: "results", labelKey: "tabs.results" },
    { key: "attempts", labelKey: "tabs.attempts" },
    { key: "artifacts", labelKey: "tabs.artifacts" },
  ],
  "/reports": [
    { key: "compare", labelKey: "tabs.compare" },
    { key: "exports", labelKey: "tabs.exports" },
    { key: "downloads", labelKey: "tabs.downloads" },
  ],
  "/settings": [
    { key: "profile", labelKey: "tabs.profile" },
    { key: "security", labelKey: "tabs.security" },
    { key: "runtime", labelKey: "tabs.runtime" },
  ],
};

function routeKey(pathname: string) {
  const match = primaryNav.find((item) => pathname === item.key || pathname.startsWith(`${item.key}/`));
  return match?.key || "/overview";
}

export function ConsoleShell({ children }: { children: ReactNode }) {
  const { language, setLanguage, t } = useI18n();
  const location = useLocation();
  const navigate = useNavigate();
  const currentRoute = routeKey(location.pathname);
  const workspace = useAtomValue(selectedWorkspaceAtom);
  const compact = useAtomValue(compactModeAtom);
  const lastRequestId = useAtomValue(lastRequestIdAtom);
  const tabs = useMemo(
    () => (secondaryTabs[currentRoute] || secondaryTabs["/overview"]).map((item) => ({ key: item.key, label: t(item.labelKey) })),
    [currentRoute, t],
  );
  const menuItems = useMemo(
    () => primaryNav.map((item) => ({ key: item.key, icon: item.icon, label: t(item.labelKey) })),
    [t],
  );

  return (
    <Layout className="console-shell" data-density={compact ? "compact" : "comfortable"}>
      <Header className="console-header">
        <Link to="/overview" className="console-brand" aria-label={t("app.homeAria")}>
          <SafetyCertificateOutlined className="console-brand-icon" />
          <span className="console-brand-text">{t("app.brand")}</span>
        </Link>
        <Menu
          className="console-main-menu"
          theme="dark"
          mode="horizontal"
          selectedKeys={[currentRoute]}
          onClick={({ key }) => navigate(key)}
          items={menuItems}
        />
        <Space className="console-user" size={12}>
          <Badge status="processing" text={workspace} className="console-workspace" />
          <Typography.Text className="request-chip" title={lastRequestId || "No request yet"}>
            {lastRequestId ? lastRequestId.slice(0, 14) : t("app.request.none")}
          </Typography.Text>
          <Select
            aria-label={t("app.language")}
            className="language-select"
            size="small"
            value={language}
            suffixIcon={<TranslationOutlined />}
            onChange={setLanguage}
            options={[
              { value: "zh-CN", label: t("app.language.zh") },
              { value: "en-US", label: t("app.language.en") },
            ]}
          />
          <Button size="small" type="text" className="console-icon-button" icon={<SettingOutlined />} aria-label={t("app.settingsAria")} onClick={() => navigate("/settings")} />
          <Avatar size={24}>OP</Avatar>
        </Space>
      </Header>
      <div className="secondary-tabs">
        <Tabs size="small" activeKey={tabs[0]?.key} items={tabs} tabBarGutter={18} />
      </div>
      <Content className="console-content">{children}</Content>
    </Layout>
  );
}
