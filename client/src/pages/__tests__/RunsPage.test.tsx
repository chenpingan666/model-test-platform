import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Provider as JotaiProvider } from "jotai";
import { MemoryRouter } from "react-router-dom";
import { App as AntdApp, ConfigProvider } from "antd";
import { describe, expect, it } from "vitest";
import { appStore } from "../../state/appStore";
import { RunsPage } from "../RunsPage";

function renderPage() {
  return render(
    <ConfigProvider>
      <AntdApp>
        <JotaiProvider store={appStore}>
          <MemoryRouter>
            <RunsPage />
          </MemoryRouter>
        </JotaiProvider>
      </AntdApp>
    </ConfigProvider>,
  );
}

describe("RunsPage", () => {
  it("pauses an active run and refreshes the status table", async () => {
    renderPage();

    await screen.findAllByText("run-20260509-001");
    fireEvent.click(screen.getAllByRole("button", { name: /Pause/i })[0]);

    await waitFor(() => expect(screen.getByText("pause confirmed for run-20260509-001")).toBeInTheDocument());
    expect(await screen.findByText("paused")).toBeInTheDocument();
  });
});
