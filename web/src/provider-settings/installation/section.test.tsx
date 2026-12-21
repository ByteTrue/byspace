// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ProviderInstallationSection } from "./section";

const connection = vi.hoisted(() => ({
  inspectProviderInstallation: vi.fn(),
  checkProviderInstallation: vi.fn(),
  getProviderInstallationUpdate: vi.fn(),
  updateProviderInstallation: vi.fn(),
  cancelProviderInstallationUpdate: vi.fn(),
}));
vi.mock("@/runtime/host-runtime", () => ({ useHostRuntimeConnection: () => connection }));
vi.mock("react-i18next", () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
function mount(enabled = true) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ProviderInstallationSection serverId="host" provider="pi" enabled={enabled} />
    </QueryClientProvider>,
  );
}
afterEach(cleanup);
beforeEach(() => {
  vi.clearAllMocks();
  connection.inspectProviderInstallation.mockResolvedValue({
    error: null,
    installation: {
      status: "installed",
      version: "1.3.0",
      installUrl: "https://pi.dev/docs/latest/quickstart",
      updateUrl: "",
      canUpdate: true,
      message: "",
    },
  });
  connection.checkProviderInstallation.mockResolvedValue({
    error: null,
    check: { status: "available", versions: ["1.5.2"], message: "" },
  });
  connection.getProviderInstallationUpdate.mockResolvedValue({ error: null, operation: null });
});
describe("Provider installation settings", () => {
  it("reports the installation independently of model discovery and explicitly starts the updater", async () => {
    connection.updateProviderInstallation.mockResolvedValue({
      error: null,
      operation: {
        id: "u1",
        status: "running",
        output: "downloading",
        truncated: false,
        message: "",
        startedAt: "now",
        finishedAt: "",
      },
    });
    mount();
    await screen.findByText("settings.providers.installation.updateAvailable");
    fireEvent.click(screen.getByTestId("provider-installation-update"));
    await screen.findByText("downloading");
    expect(connection.updateProviderInstallation).toHaveBeenCalledWith("pi");
    expect(screen.getByTestId("provider-installation-update").hasAttribute("disabled")).toBe(true);
  });
  it("forces a new inspection even when the initial read is still in flight", async () => {
    connection.inspectProviderInstallation.mockImplementationOnce(() => new Promise(() => {}));
    mount();
    await waitFor(() =>
      expect(connection.inspectProviderInstallation).toHaveBeenCalledWith("pi", false),
    );
    fireEvent.click(screen.getByTestId("provider-installation-refresh"));
    await waitFor(() =>
      expect(connection.inspectProviderInstallation).toHaveBeenCalledWith("pi", true),
    );
    await screen.findByText("settings.providers.installation.installedVersion");
  });

  it("never reads or launches a disabled provider", () => {
    mount(false);
    expect(connection.inspectProviderInstallation).not.toHaveBeenCalled();
    expect(connection.checkProviderInstallation).not.toHaveBeenCalled();
    expect(connection.getProviderInstallationUpdate).not.toHaveBeenCalled();
  });
  it("keeps failures visible and retries with a forced refresh", async () => {
    connection.inspectProviderInstallation.mockRejectedValueOnce(new Error("fixture unavailable"));
    mount();
    await screen.findByText("fixture unavailable");
    fireEvent.click(screen.getByTestId("provider-installation-refresh"));
    await waitFor(() =>
      expect(connection.inspectProviderInstallation).toHaveBeenCalledWith("pi", true),
    );
    await screen.findByText("settings.providers.installation.installedVersion");
  });
});
