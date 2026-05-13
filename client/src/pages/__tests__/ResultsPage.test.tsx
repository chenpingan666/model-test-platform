import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Provider as JotaiProvider } from "jotai";
import { MemoryRouter } from "react-router-dom";
import { App as AntdApp, ConfigProvider } from "antd";
import { describe, expect, it } from "vitest";
import { appStore } from "../../state/appStore";
import { REDACTION_MARKER } from "../../api/client";
import { ResultsPage } from "../ResultsPage";

function renderPage() {
  return render(
    <ConfigProvider>
      <AntdApp>
        <JotaiProvider store={appStore}>
          <MemoryRouter>
            <ResultsPage />
          </MemoryRouter>
        </JotaiProvider>
      </AntdApp>
    </ConfigProvider>,
  );
}

describe("ResultsPage", () => {
  it("renders result detail evidence with secret redaction", async () => {
    renderPage();

    await screen.findByText("Chat basic completion");
    fireEvent.click(screen.getAllByRole("button", { name: /Drill down/i })[0]);

    await waitFor(() => expect(screen.getByText("Result detail: result-1")).toBeInTheDocument());
    const evidence = screen.getAllByTestId("json-evidence");
    expect(evidence.some((block) => block.textContent?.includes(REDACTION_MARKER))).toBe(true);
    expect(screen.queryByText(/sk-live-secret-value-should-not-render/)).not.toBeInTheDocument();
  });

  it("surfaces previewable media artifacts in result tables and opens a media viewer", async () => {
    renderPage();

    await screen.findByText("Image artifact smoke");
    fireEvent.click(screen.getAllByText("1/1")[0]);

    await waitFor(() => expect(screen.getByText("Media preview: gpt-image-2")).toBeInTheDocument());
    expect(screen.getAllByAltText("image-smoke-preview.svg").length).toBeGreaterThan(0);
    expect(screen.getByRole("link", { name: /Download/i })).toBeInTheDocument();
  });
});
