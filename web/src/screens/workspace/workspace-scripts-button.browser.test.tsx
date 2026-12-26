import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import { TooltipProvider } from "@/ui/tooltip";
import type { WorkspaceDescriptor } from "@/stores/session-store";
import type { TunnelProviderInfo } from "@/protocol/tunnels";

const mocks = vi.hoisted(() => ({
  state: {
    sessions: {
      srv_1: {
        connection: null as unknown,
        serverInfo: {
          features: {
            workspaceScriptTunnels: true,
            tunnelProviders: true,
          },
        },
      },
    },
  },
  writeText: vi.fn(async () => true),
  toast: { copied: vi.fn(), show: vi.fn(), error: vi.fn() },
  activeConnection: null as unknown,
}));

vi.mock("@/stores/session-store", () => ({
  useSessionStore: (selector: (state: typeof mocks.state) => unknown) => selector(mocks.state),
}));
vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeSnapshot: () => ({ activeConnection: mocks.activeConnection }),
}));
vi.mock("@/platform/clipboard", () => ({
  writeText: mocks.writeText,
}));
vi.mock("@/contexts/toast-context", () => ({
  useToast: () => mocks.toast,
}));

import { WorkspaceScriptsButton, useWorkspaceScriptsContent } from "./workspace-scripts-button";

type Scripts = WorkspaceDescriptor["scripts"];

function serviceScript(
  scriptName: string,
  overrides: Partial<Scripts[number]> = {},
): Scripts[number] {
  return {
    scriptName,
    type: "service",
    port: 3000,
    lifecycle: "running",
    health: "healthy",
    exitCode: null,
    terminalId: "term_1",
    ...overrides,
  };
}

const CLOUDFLARE: TunnelProviderInfo = {
  id: "cloudflared",
  pluginId: "builtin",
  label: "Cloudflare Tunnel",
  description: "Free quick tunnel",
  docsUrl: "https://docs.example.test/cloudflared",
  availability: { status: "available", detail: "installed" },
};

const TAILSCALE_UNAVAILABLE: TunnelProviderInfo = {
  id: "tailscale-funnel",
  pluginId: "builtin",
  label: "Tailscale Funnel",
  availability: {
    status: "unavailable",
    reason: "Tailscale is not running.",
    fixHint: "Run tailscale up.",
    installUrl: "https://tailscale.example.test/download",
  },
};

let root: Root | undefined;

function mountScripts(scripts: Scripts): void {
  const queryClient = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
  function Harness() {
    const controls = useWorkspaceScriptsContent({
      serverId: "srv_1",
      workspaceId: "ws_1",
      scripts,
    });
    return <WorkspaceScriptsButton controls={controls} />;
  }
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() =>
    root!.render(
      <QueryClientProvider client={queryClient}>
        <I18nextProvider i18n={i18n}>
          <TooltipProvider>
            <Harness />
          </TooltipProvider>
        </I18nextProvider>
      </QueryClientProvider>,
    ),
  );
}

function makeConnection() {
  return {
    host: {
      listTunnelProviders: vi.fn(async () => ({ providers: [CLOUDFLARE, TAILSCALE_UNAVAILABLE] })),
    },
    workspaceGit: {
      openWorkspaceScriptTunnel: vi.fn(async () => ({
        script: serviceScript("web", {
          tunnel: {
            exposureId: "service:ws_1:web",
            providerId: "cloudflared",
            state: "ready",
            url: "https://web.trycloudflare.com",
            stability: "ephemeral",
            detail: null,
            error: null,
          },
        }),
        error: null,
      })),
      closeWorkspaceScriptTunnel: vi.fn(async () => ({
        script: serviceScript("web"),
        error: null,
      })),
      startWorkspaceScript: vi.fn(async () => ({ terminalId: "term_2", error: null })),
    },
    terminal: {
      killTerminal: vi.fn(async () => ({ success: true })),
    },
  };
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mocks.state.sessions.srv_1.connection = makeConnection();
  mocks.state.sessions.srv_1.serverInfo.features.workspaceScriptTunnels = true;
  mocks.state.sessions.srv_1.serverInfo.features.tunnelProviders = true;
  mocks.writeText.mockClear();
  mocks.toast.copied.mockClear();
});

afterEach(() => {
  if (root) {
    flushSync(() => root!.unmount());
    root = undefined;
  }
  document.body.replaceChildren();
});

describe("workspace script tunnel menu", () => {
  it("loads providers, shows unavailable reason and docs link, and opens an available provider", async () => {
    const connection = makeConnection();
    let resolveProviders: ((value: { providers: TunnelProviderInfo[] }) => void) | undefined;
    connection.host.listTunnelProviders = vi.fn(
      () =>
        new Promise((resolve) => {
          resolveProviders = resolve;
        }),
    );
    mocks.state.sessions.srv_1.connection = connection;
    mountScripts([serviceScript("web")]);

    await page.getByTestId("workspace-scripts-button").click();
    await page.getByTestId("workspace-scripts-tunnel-action-web").click();
    await expect.element(page.getByTestId("workspace-scripts-tunnel-loading-web")).toBeVisible();
    resolveProviders?.({ providers: [CLOUDFLARE, TAILSCALE_UNAVAILABLE] });

    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-provider-web-cloudflared"))
      .toBeVisible();
    const unavailable = page.getByTestId("workspace-scripts-tunnel-provider-web-tailscale-funnel");
    await expect.element(unavailable).toBeDisabled();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-provider-reason-web-tailscale-funnel"))
      .toHaveTextContent("Tailscale is not running. — Run tailscale up.");
    const docs = page.getByTestId("workspace-scripts-tunnel-provider-docs-web-tailscale-funnel");
    expect(docs.element().getAttribute("href")).toBe("https://tailscale.example.test/download");

    await page.getByTestId("workspace-scripts-tunnel-provider-web-cloudflared").click();
    await vi.waitFor(() => {
      expect(connection.workspaceGit.openWorkspaceScriptTunnel).toHaveBeenCalledWith(
        "ws_1",
        "web",
        "cloudflared",
      );
    });
  });

  it("shows provider loading errors and retries on demand", async () => {
    const connection = makeConnection();
    connection.host.listTunnelProviders = vi
      .fn()
      .mockRejectedValueOnce(new Error("providers unavailable"))
      .mockResolvedValueOnce({ providers: [CLOUDFLARE] });
    mocks.state.sessions.srv_1.connection = connection;
    mountScripts([serviceScript("web")]);

    await page.getByTestId("workspace-scripts-button").click();
    await page.getByTestId("workspace-scripts-tunnel-action-web").click();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-error-web"))
      .toHaveTextContent("providers unavailable");
    await page.getByTestId("workspace-scripts-tunnel-retry-web").click();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-provider-web-cloudflared"))
      .toBeVisible();
    expect(connection.host.listTunnelProviders).toHaveBeenCalledTimes(2);
  });

  it("keeps provider loading and errors scoped to each script", async () => {
    const connection = makeConnection();
    connection.host.listTunnelProviders = vi.fn(
      async (): Promise<{ providers: TunnelProviderInfo[] }> => {
        throw new Error("providers down");
      },
    );
    mocks.state.sessions.srv_1.connection = connection;
    mountScripts([serviceScript("web"), serviceScript("worker")]);

    await page.getByTestId("workspace-scripts-button").click();
    await page.getByTestId("workspace-scripts-tunnel-action-web").click();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-error-web"))
      .toHaveTextContent("providers down");
    expect(page.getByTestId("workspace-scripts-tunnel-error-worker").query()).toBeNull();
    expect(
      page.getByTestId("workspace-scripts-tunnel-provider-web-cloudflared").query(),
    ).toBeNull();

    connection.host.listTunnelProviders = vi.fn(async () => ({ providers: [CLOUDFLARE] }));
    await page.getByTestId("workspace-scripts-tunnel-action-worker").click();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-provider-worker-cloudflared"))
      .toBeVisible();
    expect(
      page.getByTestId("workspace-scripts-tunnel-provider-web-cloudflared").query(),
    ).toBeNull();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-error-web"))
      .toHaveTextContent("providers down");
  });
});

describe("workspace script tunnel states", () => {
  it("shows ready URL, ephemeral hint, copy, and stop actions", async () => {
    const connection = makeConnection();
    mocks.state.sessions.srv_1.connection = connection;
    mountScripts([
      serviceScript("web", {
        tunnel: {
          exposureId: "service:ws_1:web",
          providerId: "cloudflared",
          state: "ready",
          url: "https://demo.trycloudflare.com",
          stability: "ephemeral",
          detail: null,
          error: null,
        },
      }),
    ]);
    await page.getByTestId("workspace-scripts-button").click();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-url-web"))
      .toHaveTextContent("https://demo.trycloudflare.com");
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-ephemeral-web"))
      .toHaveTextContent("temporary URL");
    await page.getByTestId("workspace-scripts-tunnel-copy-web").click();
    expect(mocks.writeText).toHaveBeenCalledWith("https://demo.trycloudflare.com");
    await page.getByTestId("workspace-scripts-tunnel-stop-web").click();
    await vi.waitFor(() => {
      expect(connection.workspaceGit.closeWorkspaceScriptTunnel).toHaveBeenCalledWith(
        "ws_1",
        "web",
      );
    });
  });

  it("renders connecting, reconnecting, error, and closed states without offering stale actions", async () => {
    const scripts = [
      serviceScript("connecting", {
        tunnel: {
          exposureId: "service:ws_1:connecting",
          providerId: "cloudflared",
          state: "connecting",
          url: null,
          stability: null,
          detail: null,
          error: null,
        },
      }),
      serviceScript("reconnecting", {
        tunnel: {
          exposureId: "service:ws_1:reconnecting",
          providerId: "cloudflared",
          state: "reconnecting",
          url: null,
          stability: null,
          detail: null,
          error: null,
        },
      }),
      serviceScript("failed", {
        tunnel: {
          exposureId: "service:ws_1:failed",
          providerId: "cloudflared",
          state: "error",
          url: null,
          stability: null,
          detail: null,
          error: "process exited before reporting a URL",
        },
      }),
      serviceScript("closed", {
        tunnel: {
          exposureId: "service:ws_1:closed",
          providerId: "cloudflared",
          state: "closed",
          url: null,
          stability: null,
          detail: null,
          error: null,
        },
      }),
    ];
    mountScripts(scripts);
    await page.getByTestId("workspace-scripts-button").click();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-action-connecting"))
      .toBeDisabled();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-action-connecting"))
      .toHaveTextContent("Connecting...");
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-action-reconnecting"))
      .toBeDisabled();
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-action-reconnecting"))
      .toHaveTextContent("Reconnecting...");
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-tunnel-error-failed"))
      .toHaveTextContent("process exited before reporting a URL");
    await expect
      .element(page.getByTestId("workspace-scripts-tunnel-action-closed"))
      .toHaveTextContent("Tunnel");
    await expect.element(page.getByTestId("workspace-scripts-tunnel-action-closed")).toBeEnabled();
  });

  it("hides tunnel actions unless both tunnel feature flags are advertised", async () => {
    mocks.state.sessions.srv_1.serverInfo.features.workspaceScriptTunnels = true;
    mocks.state.sessions.srv_1.serverInfo.features.tunnelProviders = false;
    mountScripts([serviceScript("web")]);
    await page.getByTestId("workspace-scripts-button").click();
    await expect.element(page.getByTestId("workspace-scripts-item-web")).toBeVisible();
    expect(page.getByTestId("workspace-scripts-tunnel-web").query()).toBeNull();
    expect(page.getByTestId("workspace-scripts-tunnel-action-web").query()).toBeNull();
  });
});
