import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Provider as JotaiProvider } from "jotai";
import { MemoryRouter } from "react-router-dom";
import { App as AntdApp, ConfigProvider } from "antd";
import { describe, expect, it } from "vitest";
import { appStore } from "../../state/appStore";
import { ProvidersPage } from "../ProvidersPage";

function renderPage() {
  return render(
    <ConfigProvider>
      <AntdApp>
        <JotaiProvider store={appStore}>
          <MemoryRouter>
            <ProvidersPage />
          </MemoryRouter>
        </JotaiProvider>
      </AntdApp>
    </ConfigProvider>,
  );
}

describe("ProvidersPage", () => {
  it("shows async media profile fields when creating an async provider", async () => {
    renderPage();

    await screen.findAllByText("New API East");
    fireEvent.click(screen.getByRole("button", { name: /Add provider/i }));
    fireEvent.mouseDown(screen.getByLabelText("Protocol kind"));
    fireEvent.click(await screen.findByTitle("async-media"));

    await waitFor(() => expect(screen.getByText("Async media invocation profile")).toBeInTheDocument());
    expect(screen.getByLabelText("Create task path")).toHaveValue("/tasks");
    expect(screen.getByLabelText("Poll path")).toHaveValue("/tasks/{task_id}");
    expect(screen.getByLabelText("Artifact URL JSON path")).toHaveValue("data.outputs");
  });
});
