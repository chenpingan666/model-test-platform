import { Navigate, Route, Routes } from "react-router-dom";
import { App as AntdApp, ConfigProvider } from "antd";
import { ConsoleShell } from "./components/ConsoleShell";
import { ModelsPage } from "./pages/ModelsPage";
import { OverviewPage } from "./pages/OverviewPage";
import { ProvidersPage } from "./pages/ProvidersPage";
import { ReportsPage } from "./pages/ReportsPage";
import { ResultsPage } from "./pages/ResultsPage";
import { RunsPage } from "./pages/RunsPage";
import { SettingsPage } from "./pages/SettingsPage";
import { SuitesPage } from "./pages/SuitesPage";
import { I18nProvider, useI18n } from "./i18n";

function AppRoutes() {
  const { antdLocale } = useI18n();

  return (
    <ConfigProvider
      locale={antdLocale}
      theme={{
        token: {
          colorPrimary: "#1677ff",
          borderRadius: 6,
          colorBgLayout: "#f5f7fa",
          colorTextBase: "#1f1f1f",
          fontFamily:
            "-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'Helvetica Neue', Arial, 'Noto Sans', sans-serif",
        },
        components: {
          Layout: {
            headerBg: "transparent",
            bodyBg: "#f5f7fa",
            headerHeight: 46,
          },
          Card: {
            borderRadiusLG: 8,
          },
          Table: {
            cellPaddingBlock: 8,
            cellPaddingInline: 10,
            headerBg: "#fafafa",
          },
          Tabs: {
            horizontalMargin: "0",
            titleFontSizeSM: 13,
          },
        },
      }}
    >
      <AntdApp>
        <ConsoleShell>
          <Routes>
            <Route path="/" element={<Navigate to="/overview" replace />} />
            <Route path="/overview" element={<OverviewPage />} />
            <Route path="/providers" element={<ProvidersPage />} />
            <Route path="/models" element={<ModelsPage />} />
            <Route path="/suites" element={<SuitesPage />} />
            <Route path="/runs" element={<RunsPage />} />
            <Route path="/results" element={<ResultsPage />} />
            <Route path="/reports" element={<ReportsPage />} />
            <Route path="/settings" element={<SettingsPage />} />
            <Route path="*" element={<Navigate to="/overview" replace />} />
          </Routes>
        </ConsoleShell>
      </AntdApp>
    </ConfigProvider>
  );
}

export default function App() {
  return (
    <I18nProvider>
      <AppRoutes />
    </I18nProvider>
  );
}
