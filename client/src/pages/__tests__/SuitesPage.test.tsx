import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Provider as JotaiProvider } from "jotai";
import { MemoryRouter } from "react-router-dom";
import { App as AntdApp, ConfigProvider } from "antd";
import { describe, expect, it } from "vitest";
import { appStore } from "../../state/appStore";
import { SuitesPage } from "../SuitesPage";

function renderPage() {
  return render(
    <ConfigProvider>
      <AntdApp>
        <JotaiProvider store={appStore}>
          <MemoryRouter>
            <SuitesPage />
          </MemoryRouter>
        </JotaiProvider>
      </AntdApp>
    </ConfigProvider>,
  );
}

describe("SuitesPage", () => {
  it("opens suite expansion preview with estimated jobs and budget", async () => {
    renderPage();

    await screen.findByText("Gateway Smoke Matrix");
    fireEvent.click(screen.getAllByRole("button", { name: /Preview/i })[0]);

    await waitFor(() => expect(screen.getByText("Suite expansion preview")).toBeInTheDocument());
    expect(screen.getByText("84")).toBeInTheDocument();
    expect(screen.getAllByText("42").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByText("Blocked targets")).toBeInTheDocument();
    expect(screen.getByText("$18.20")).toBeInTheDocument();
  });
});
