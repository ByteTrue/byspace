import "@/index.css";
import React, { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import type { DaemonPermission } from "@/protocol/daemon-permissions";
import type { McpServerStatus } from "@/protocol/messages";
import type { TunnelProviderInfo } from "@/protocol/tunnels";
import { getPendingConfirmDialog } from "@/utils/confirm-dialog";
import { ToastProvider } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import { AccessSection } from "./access-section";
import { ConnectAppSteps } from "./connect-app-sheet";
import { CONNECT_APPS } from "./connect-apps";
import { ApprovalSheet } from "./approval-prompt";
import { ApprovalCodeSheet, TokenCreator, TokenSheet } from "./grant-sheets";
import { useMcpServer } from "./host";
import {
  createMcpServerModel,
  type McpServerAccess,
  type McpServerAccessLoad,
  type McpServerClient,
  type McpServerConfigPatch,
  type McpServerLoad,
  type McpServerModel,
} from "./model";
import { ServerSection, UrlsSection } from "./server-section";
import { McpServerSettings } from "./settings-page";
import { fakeApproval, fakeCredential, fakeStatus, fakeTunnelStatus } from "./test-fixtures";

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

let root: Root | null = null;
let container: HTMLDivElement | null = null;

function unmount() {
  act(() => root?.unmount());
  container?.remove();
  root = null;
  container = null;
}

afterEach(() => {
  unmount();
  vi.restoreAllMocks();
});

// Exercise the real adapter, including its temporary textarea. Only the
// browser's two clipboard methods are controlled.
function denyClipboard() {
  vi.spyOn(document, "execCommand").mockReturnValue(false);
  return vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("denied"));
}

interface RecordingModel {
  model: McpServerModel;
  calls: unknown[];
  disconnect(): void;
}
function recordingModel(overrides: Partial<McpServerClient> = {}): RecordingModel {
  const calls: unknown[] = [];
  const observation = <T,>(snapshot: T) => ({
    subscribe: (observer: { snapshot(value: T, id: string): void }) => {
      observer.snapshot(snapshot, "test");
      return () => {};
    },
    release: async () => {},
  });
  const client: McpServerClient = {
    getLastServerInfoMessage: () => ({}),
    observeMcpServerStatus: () => observation({ status: fakeStatus() }),
    observeMcpServerAccess: () => observation({ credentials: [], approvals: [fakeApproval()] }),
    configureMcpServer: async (patch: McpServerConfigPatch) => {
      calls.push({ configure: patch });
      return fakeStatus();
    },
    listTunnelProviders: async () => ({ providers: [] }),
    createMcpServerToken: async (input: { label: string; permissions: DaemonPermission[] }) => {
      calls.push({ createToken: input });
      return {
        credential: fakeCredential({ label: input.label }),
        token: "pmcp_0123456789abcdef_secret",
      };
    },
    revokeMcpServerCredential: async () => true,
    decideMcpServerApproval: async (input) => {
      calls.push({ decide: input });
    },
    createMcpServerApprovalCode: async (permissions: DaemonPermission[]) => {
      calls.push({ createApprovalCode: permissions });
      return { code: "ABCDE-FGHJK", expiresAt: "2026-01-01T00:10:00.000Z" };
    },
    ...overrides,
  };
  let changed = () => {};
  let online = true;
  const model = createMcpServerModel({
    getConnection: () => ({ client: online ? client : null, epoch: 1, generation: 1 }),
    subscribe(listener) {
      changed = listener;
      return () => {};
    },
  });
  model.subscribe(() => {});
  return {
    model,
    calls,
    disconnect() {
      online = false;
      act(() => changed());
    },
  };
}

function mount(node: React.ReactNode) {
  unmount();
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  function rerender(content: React.ReactNode) {
    act(() => {
      root?.render(
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <ToastProvider>{content}</ToastProvider>
          </I18nextProvider>
        </QueryClientProvider>,
      );
    });
  }
  rerender(node);
  return rerender;
}

function byTestId(testID: string): HTMLElement {
  const found = document.querySelector(`[data-testid="${testID}"]`);
  if (!(found instanceof HTMLElement)) throw new Error(`Nothing rendered as ${testID}`);
  return found;
}

async function press(testID: string) {
  await act(async () => {
    byTestId(testID).click();
  });
}

const LISTED_ACCESS: McpServerLoad<McpServerAccess> = {
  kind: "ready",
  value: {
    credentials: [
      fakeCredential(),
      fakeCredential({
        id: "cred-2",
        label: "Build bot",
        permissions: ["daemon.read", "workspace.read", "workspace.write"],
      }),
    ],
    approvals: [],
  },
};

const FORBIDDEN_ACCESS: McpServerAccessLoad = { kind: "forbidden" };
const LOADING_ACCESS: McpServerLoad<McpServerAccess> = { kind: "loading" };
const EMPTY_ACCESS: McpServerLoad<McpServerAccess> = {
  kind: "ready",
  value: { credentials: [], approvals: [] },
};

const ALL_OFF = fakeStatus({ auth: { bearerTokens: false, oauth: false, defaultPermissions: [] } });
const SIGN_IN_ONLY = fakeStatus({
  auth: { bearerTokens: false, oauth: true, defaultPermissions: [] },
});
const BOTH_ON = fakeStatus({ auth: { bearerTokens: true, oauth: true, defaultPermissions: [] } });
const TUNNEL_BOTH_ON = { ...fakeTunnelStatus("https://abc.tunnel.example"), auth: BOTH_ON.auth };

const SIGNED_IN_ACCESS: McpServerLoad<McpServerAccess> = {
  kind: "ready",
  value: {
    credentials: [
      fakeCredential({
        id: "cred-oauth",
        label: "Claude",
        authKind: "oauth",
        redirectHost: "claude.ai",
      }),
    ],
    approvals: [fakeApproval("approval-1", { clientName: "ChatGPT", redirectHost: "chatgpt.com" })],
  },
};

function noop() {}

function AccessWithApprovalPrompt({
  model,
  status,
}: {
  model: McpServerModel;
  status: McpServerStatus;
}) {
  const state = useMcpServer(model);
  if (state.host !== "online" || state.access.kind === "error") return null;
  return (
    <>
      <AccessSection model={model} status={status} access={state.access} />
      {state.prompt ? (
        <ApprovalSheet model={model} approval={state.prompt} hostLabel="Laptop" />
      ) : null}
    </>
  );
}

describe("access", () => {
  it("lists each token with its access while tokens are required", () => {
    const { model } = recordingModel();
    mount(<AccessSection model={model} status={fakeStatus()} access={LISTED_ACCESS} />);

    expect(byTestId("mcp-server-credential-cred-1").textContent).toContain(
      "Read-only · Never used",
    );
    expect(byTestId("mcp-server-credential-cred-2").textContent).toContain(
      "Orchestrate · Never used",
    );
    expect(byTestId("mcp-server-create-token")).toBeTruthy();
    expect(document.querySelector('[data-testid="mcp-server-no-auth-warning"]')).toBeNull();
  });

  it("shows a loading state while tokens are still loading", () => {
    const { model } = recordingModel();
    mount(<AccessSection model={model} status={fakeStatus()} access={LOADING_ACCESS} />);
    expect(byTestId("mcp-server-access-loading").textContent).toContain("Loading...");
  });

  it("shows nothing, not even the approval-code action, to a device that cannot manage access", () => {
    const { model } = recordingModel();
    mount(<AccessSection model={model} status={fakeStatus()} access={FORBIDDEN_ACCESS} />);
    expect(document.querySelector('[data-testid="mcp-server-create-token"]')).toBeNull();
    expect(document.querySelector('[data-testid="mcp-server-credentials"]')).toBeNull();
    expect(document.body.textContent?.trim()).toBe("");
  });

  it("shows an empty list before the first token", () => {
    const { model } = recordingModel();
    mount(<AccessSection model={model} status={fakeStatus()} access={EMPTY_ACCESS} />);
    expect(byTestId("mcp-server-credentials").textContent).toBe("No tokens or sign-ins yet.");
  });

  it("with tokens and sign-in off, says every app gets the default access and keeps tokens revocable", () => {
    const { model } = recordingModel();
    mount(<AccessSection model={model} status={ALL_OFF} access={LISTED_ACCESS} />);

    expect(byTestId("mcp-server-no-auth-warning").textContent).toContain(
      "Every client that can reach an MCP URL gets the default access below.",
    );
    expect(byTestId("mcp-server-default-access").textContent).toContain("None (no tools)");
    expect(document.querySelector('[data-testid="mcp-server-create-token"]')).toBeNull();
    expect(byTestId("mcp-server-revoke-cred-1")).toBeTruthy();
  });

  it("with tokens and sign-in off and none issued, shows no token list", () => {
    const { model } = recordingModel();
    mount(<AccessSection model={model} status={ALL_OFF} access={EMPTY_ACCESS} />);
    expect(document.querySelector('[data-testid="mcp-server-credentials"]')).toBeNull();
  });

  it("turns tokens off from the switch when no tunnel is configured", async () => {
    const { model, calls } = recordingModel();
    mount(<AccessSection model={model} status={fakeStatus()} access={EMPTY_ACCESS} />);
    await act(async () => {
      byTestId("mcp-server-auth-bearer").querySelector<HTMLElement>('[role="switch"]')?.click();
    });
    expect(calls).toEqual([{ configure: { auth: { bearerTokens: false } } }]);
  });

  it("locks the last way in on while a tunnel is configured", async () => {
    const { model, calls } = recordingModel();
    mount(
      <AccessSection
        model={model}
        status={fakeTunnelStatus("https://abc.tunnel.example")}
        access={EMPTY_ACCESS}
      />,
    );
    const row = byTestId("mcp-server-auth-bearer");
    expect(row.textContent).toContain(
      "Required while a tunnel is set. Turn on the other one or stop the tunnel first.",
    );
    await act(async () => {
      row.querySelector<HTMLElement>('[role="switch"]')?.click();
    });
    expect(calls).toEqual([]);

    // With both on, either one can go: the other keeps the tunnel authenticated.
    mount(<AccessSection model={model} status={TUNNEL_BOTH_ON} access={EMPTY_ACCESS} />);
    await act(async () => {
      byTestId("mcp-server-auth-bearer").querySelector<HTMLElement>('[role="switch"]')?.click();
    });
    expect(calls).toEqual([{ configure: { auth: { bearerTokens: false } } }]);
  });

  it("turns OAuth on from its own switch", async () => {
    const { model, calls } = recordingModel();
    mount(<AccessSection model={model} status={fakeStatus()} access={EMPTY_ACCESS} />);
    await act(async () => {
      byTestId("mcp-server-auth-sign-in").querySelector<HTMLElement>('[role="switch"]')?.click();
    });
    expect(calls).toEqual([{ configure: { auth: { oauth: true } } }]);
  });

  it("with only OAuth on, lists signed-in clients and waiting sign-ins, and offers an approval code from the OAuth menu", async () => {
    let emitAccess: ((snapshot: McpServerAccess) => void) | null = null;
    const { model } = recordingModel({
      observeMcpServerAccess: () => ({
        subscribe: (observer) => {
          emitAccess = (value) => observer.snapshot(value, "test");
          return () => {};
        },
        release: async () => {},
      }),
    });
    act(() => {
      emitAccess?.(SIGNED_IN_ACCESS.value);
      model.dismissPrompt("approval-1");
    });
    mount(<AccessWithApprovalPrompt model={model} status={SIGN_IN_ONLY} />);

    expect(byTestId("mcp-server-credential-cred-oauth").textContent).toContain(
      "Signed in · claude.ai · Read-only · Never used",
    );
    expect(byTestId("mcp-server-approval-approval-1").textContent).toContain(
      "Returns to chatgpt.com · Code 123-456",
    );
    expect(document.querySelector('[data-testid="mcp-server-create-token"]')).toBeNull();
    expect(document.querySelector('[data-testid="mcp-server-create-code"]')).toBeNull();
    expect(document.querySelector('[data-testid="mcp-server-no-auth-warning"]')).toBeNull();
    expect(document.querySelector('[data-testid="mcp-server-approval-approve"]')).toBeNull();

    // Review reopens the prompt for a sign-in the owner closed.
    await act(async () => {
      byTestId("mcp-server-approval-approval-1")
        .querySelector<HTMLElement>('[role="button"]')
        ?.click();
    });
    expect(byTestId("mcp-server-approval-redirect").textContent).toBe("chatgpt.com");
    expect(byTestId("mcp-server-approval-approve")).toBeTruthy();
  });

  it("creates an approval code from the OAuth menu, which only exists while OAuth is on", async () => {
    const { model } = recordingModel();
    mount(<AccessSection model={model} status={fakeStatus()} access={EMPTY_ACCESS} />);
    expect(document.querySelector('[data-testid="mcp-server-oauth-menu"]')).toBeNull();

    mount(<AccessSection model={model} status={BOTH_ON} access={EMPTY_ACCESS} />);
    expect(byTestId("mcp-server-create-token")).toBeTruthy();
    await press("mcp-server-oauth-menu");
    await press("mcp-server-create-code");
    expect(byTestId("mcp-server-code-create")).toBeTruthy();
  });
});

describe("tokens", () => {
  it("creates a read-only token and shows it once with a warning to copy it", async () => {
    const { model, calls } = recordingModel();
    mount(<TokenCreator model={model} defaultName="Build script" />);
    await press("mcp-server-token-create");

    expect(calls).toEqual([
      { createToken: { label: "Build script", permissions: ["daemon.read", "workspace.read"] } },
    ]);
    expect(byTestId("mcp-server-token-value").textContent).toBe("pmcp_0123456789abcdef_secret");
    expect(document.body.textContent).toContain("Copy this token now.");
    expect(document.querySelector('[data-testid="mcp-server-token-create"]')).toBeNull();
  });

  it("keeps the same one-time token available for manual copy and retry after both writes fail", async () => {
    const { model, calls } = recordingModel();
    const sheet = (visible: boolean) => (
      <TokenSheet visible={visible} model={model} onClose={noop} />
    );
    const rerender = mount(sheet(true));
    await press("mcp-server-token-create");
    const token = byTestId("mcp-server-token-value");
    // Keep the synthetic grant out of automatic failure screenshots.
    token.style.color = "transparent";
    const button = page.getByTestId("mcp-server-token-value-copy");
    const write = denyClipboard();

    await act(async () => button.click());

    await expect.element(page.getByText("Unable to copy")).toBeVisible();
    await expect.element(button).toHaveTextContent("Retry");
    expect(document.body.textContent).not.toContain("Copied");
    expect(getComputedStyle(token).userSelect).toBe("all");
    const secret = token.innerText;
    expect(document.body.innerText.split(secret).length).toBe(2);

    let matched = false;
    write.mockImplementation(async (value) => {
      matched = value === secret;
    });
    byTestId("mcp-server-token-value-copy").focus();
    await act(async () => userEvent.keyboard("{Enter}"));
    await expect.element(button).toHaveTextContent("Copied");
    expect(matched).toBe(true);
    expect(calls).toHaveLength(1);
    expect(document.body.textContent).not.toContain("Unable to copy");
    rerender(sheet(false));
    rerender(sheet(true));
    expect(document.body.textContent?.includes(secret)).toBe(false);
    const create = page.getByTestId("mcp-server-token-create");
    await expect.element(create).toBeVisible();
    await expect.element(create).toBeEnabled();
  });

  it("creates a read-only approval code and shows it", async () => {
    const { model, calls } = recordingModel();
    mount(<ApprovalCodeSheet model={model} visible onClose={noop} />);
    await press("mcp-server-code-create");

    expect(calls).toEqual([{ createApprovalCode: ["daemon.read", "workspace.read"] }]);
    expect(byTestId("mcp-server-code-value").textContent).toContain("ABCDE-FGHJK");
  });
});

describe("sign-in approval", () => {
  it("shows where the app returns and the code its page shows, then approves read-only", async () => {
    const { model, calls } = recordingModel();
    mount(<ApprovalSheet model={model} approval={fakeApproval("approval-1")} hostLabel="Laptop" />);

    expect(byTestId("mcp-server-approval-redirect").textContent).toBe("claude.ai");
    expect(byTestId("mcp-server-approval-code").textContent).toBe("123-456");
    await press("mcp-server-approval-approve");
    expect(calls).toEqual([
      {
        decide: {
          approvalId: "approval-1",
          decision: "approve",
          permissions: ["daemon.read", "workspace.read"],
        },
      },
    ]);
  });

  it("does not queue a decision for network recovery when the local host is still reachable", async () => {
    const { model, calls } = recordingModel();
    mount(<ApprovalSheet model={model} approval={fakeApproval("approval-1")} hostLabel="Laptop" />);
    onlineManager.setOnline(false);
    try {
      await press("mcp-server-approval-deny");
      expect(calls).toEqual([{ decide: { approvalId: "approval-1", decision: "deny" } }]);
    } finally {
      await act(async () => onlineManager.setOnline(true));
    }
    expect(calls).toHaveLength(1);
  });

  it("denies a sign-in", async () => {
    const { model, calls } = recordingModel();
    mount(<ApprovalSheet model={model} approval={fakeApproval("approval-1")} hostLabel="Laptop" />);
    await press("mcp-server-approval-deny");
    expect(calls).toEqual([{ decide: { approvalId: "approval-1", decision: "deny" } }]);
  });
});

function tunnelStatus(
  tunnel: Partial<NonNullable<McpServerStatus["tunnel"]>>,
  overrides: Partial<McpServerStatus> = {},
): McpServerStatus {
  return fakeStatus({
    tunnel: {
      providerId: "cloudflared",
      state: "connecting",
      url: null,
      stability: null,
      detail: null,
      error: null,
      ...tunnel,
    },
    ...overrides,
  });
}

const CLOUDFLARE: TunnelProviderInfo = {
  id: "cloudflared",
  pluginId: "cloudflared-tunnel",
  label: "Cloudflare Tunnel",
  availability: { status: "available" },
};
const TAILSCALE_MISSING: TunnelProviderInfo = {
  id: "tailscale",
  pluginId: "tailscale-funnel",
  label: "Tailscale Funnel",
  availability: {
    status: "unavailable",
    reason: "Tailscale is not installed.",
    fixHint: "Install Tailscale and sign in.",
  },
};

function tunnelRowText(): string {
  return byTestId("mcp-server-tunnel").textContent ?? "";
}

describe("server settings", () => {
  it("shows the stopped server and empty access when changes beat both snapshots", () => {
    const { model } = recordingModel({
      observeMcpServerStatus: () => ({
        subscribe(observer) {
          observer.update({
            type: "mcp_server.status.changed",
            payload: {
              subscriptionId: "status",
              status: fakeStatus({ enabled: false, mcpUrls: [] }),
            },
          });
          observer.snapshot({ status: fakeStatus() }, "status");
          return () => {};
        },
        release: async () => {},
      }),
      observeMcpServerAccess: () => ({
        subscribe(observer) {
          observer.update({
            type: "mcp_server.access.changed",
            payload: { subscriptionId: "access", credentials: [], approvals: [] },
          });
          observer.snapshot(
            { credentials: [fakeCredential()], approvals: [fakeApproval()] },
            "access",
          );
          return () => {};
        },
        release: async () => {},
      }),
    });
    mount(<McpServerSettings serverId="srv" model={model} />);
    expect(byTestId("mcp-server-status").textContent).toContain("Stopped");
    expect(byTestId("mcp-server-urls").textContent).toContain("Turn on MCP Server to get a URL");
    expect(byTestId("mcp-server-credentials").textContent).toBe("No tokens or sign-ins yet.");
    expect(model.getSnapshot()).toMatchObject({ prompt: null });
  });

  it("withdraws the credential confirmation when the host goes offline", async () => {
    const { model, disconnect } = recordingModel({
      observeMcpServerAccess: () => ({
        subscribe(observer) {
          observer.snapshot(LISTED_ACCESS.value, "test");
          return () => {};
        },
        release: async () => {},
      }),
    });
    mount(<McpServerSettings serverId="srv" model={model} />);
    await press("mcp-server-revoke-cred-2");
    expect(getPendingConfirmDialog()?.input.title).toContain("Build bot");
    disconnect();
    expect(getPendingConfirmDialog()).toBeNull();
  });

  it("recovers the full page after status failure and hides the setup sheet on interruption", async () => {
    let fail = true;
    const { model, disconnect } = recordingModel({
      observeMcpServerStatus: () => ({
        subscribe(observer) {
          if (fail) observer.error?.(new Error("status unavailable"));
          else observer.snapshot({ status: fakeStatus() }, "test");
          return () => {};
        },
        release: async () => {},
      }),
      observeMcpServerAccess: () => ({
        subscribe(observer) {
          observer.snapshot({ credentials: [fakeCredential()], approvals: [] }, "test");
          return () => {};
        },
        release: async () => {},
      }),
    });
    mount(<McpServerSettings serverId="srv-1" model={model} />);
    expect(container?.textContent).toContain("status unavailable");
    fail = false;
    await press("mcp-server-retry");
    expect(byTestId("mcp-server-urls").textContent).toContain("127.0.0.1");
    await press("mcp-server-connect-app");
    expect(byTestId("mcp-server-connect-codex").textContent).toContain("Codex");
    disconnect();
    expect(byTestId("mcp-server-offline").textContent).toContain("Offline");
    expect(container?.textContent).toContain("Setup guides");
    expect(document.body.textContent).not.toContain("127.0.0.1");
    expect(document.body.textContent).not.toContain("Claude Code");
    expect(document.querySelector("[data-testid=mcp-server-connect]")).toBeNull();
  });

  it("shows a loading spinner while the host status is loading", () => {
    const { model } = recordingModel({
      observeMcpServerStatus: () => ({ subscribe: () => () => {}, release: async () => {} }),
    });
    mount(<McpServerSettings serverId="srv-1" model={model} />);
    expect(byTestId("mcp-server-loading")).toBeTruthy();
  });

  it("clears URL feedback on failure and ignores an old Host's pending copy", async () => {
    await page.viewport(1440, 900);
    const { model } = recordingModel();
    const section = (serverId: string) => <McpServerSettings serverId={serverId} model={model} />;
    const rerender = mount(section("srv-1"));
    const row = page.getByTestId("mcp-server-url");
    const write = denyClipboard().mockResolvedValue(undefined);

    await press("mcp-server-url");
    expect(write).toHaveBeenCalledWith("http://127.0.0.1:6777/mcp");
    await expect.element(row).toHaveTextContent("Copied");
    write.mockRejectedValueOnce(new Error("denied"));
    await press("mcp-server-url");
    await expect.element(row).toHaveTextContent("Unable to copy");
    await act(async () => page.getByText("http://127.0.0.1:6777/mcp", { exact: true }).click());
    expect(window.getSelection()?.toString()).toBe("http://127.0.0.1:6777/mcp");
    expect(document.body.textContent).not.toContain("Copied");
    const pending = Promise.withResolvers<void>();
    write.mockReturnValueOnce(pending.promise);
    await press("mcp-server-url-copy");
    await expect.element(row).toBeDisabled();
    await expect.element(row).toHaveTextContent("Copy...");
    rerender(section("srv-2"));
    await act(async () => pending.resolve());
    await expect.element(row).toHaveTextContent("Copy");
    expect(row.element().textContent).not.toContain("Copied");
  });

  it("shows the live status, then every URL in one section: this computer, a tunnel to add, and a custom URL to add", () => {
    const { model } = recordingModel();
    mount(
      <>
        <ServerSection model={model} status={fakeStatus()} />
        <UrlsSection serverId="srv-1" model={model} status={fakeStatus()} />
      </>,
    );

    expect(byTestId("mcp-server-status").textContent).toContain("Listening");
    expect(byTestId("mcp-server-url").textContent).toContain("http://127.0.0.1:6777/mcp");
    expect(byTestId("mcp-server-url").textContent).toContain("This computer");
    expect(tunnelRowText()).toContain("A public HTTPS URL for clients in the cloud");
    expect(byTestId("mcp-server-tunnel-add").textContent).toContain("Add tunnel");
    expect(byTestId("mcp-server-public-url-add").textContent).toContain("Add custom URL");
    expect(document.querySelector('[data-testid="mcp-server-listener"]')).toBeNull();
  });

  it("disables Add tunnel with the reason while Bearer tokens and OAuth are off", () => {
    const { model } = recordingModel();
    mount(<UrlsSection serverId="srv-1" model={model} status={ALL_OFF} />);

    expect(tunnelRowText()).toContain("Turn on Bearer tokens or OAuth to use a tunnel");
    expect(byTestId("mcp-server-tunnel-add").getAttribute("aria-disabled")).toBe("true");

    // OAuth alone is enough for a tunnel.
    mount(<UrlsSection serverId="srv-1" model={model} status={SIGN_IN_ONLY} />);
    expect(tunnelRowText()).not.toContain("Turn on Bearer tokens");
    expect(byTestId("mcp-server-tunnel-add").getAttribute("aria-disabled")).not.toBe("true");
  });

  it("lists an unavailable provider disabled, and shows the chosen tunnel connecting at once", async () => {
    let finishConfigure!: () => void;
    const { model, calls } = recordingModel({
      listTunnelProviders: async () => ({ providers: [CLOUDFLARE, TAILSCALE_MISSING] }),
      configureMcpServer: (patch: McpServerConfigPatch) => {
        calls.push({ configure: patch });
        return new Promise((resolve) => {
          finishConfigure = () => resolve(fakeStatus());
        });
      },
    });
    mount(<UrlsSection serverId="srv-1" model={model} status={fakeStatus()} />);

    await press("mcp-server-tunnel-add");
    await vi.waitFor(() => byTestId("mcp-server-tunnel-provider-cloudflared"));
    const missing = byTestId("mcp-server-tunnel-provider-tailscale");
    expect(missing.textContent).toContain("Unavailable");
    expect(missing.getAttribute("aria-disabled")).toBe("true");

    await press("mcp-server-tunnel-provider-cloudflared");
    expect(calls).toEqual([{ configure: { tunnelProviderId: "cloudflared" } }]);
    expect(tunnelRowText()).toContain("Connecting...");
    await act(async () => finishConfigure());
  });

  it("never shows a saved tunnel as stopped while the server is on", async () => {
    const { model } = recordingModel();
    const local = "http://127.0.0.1:6777/mcp";
    const tunnelUrl = "https://abc.tunnel.example";

    mount(<UrlsSection serverId="srv-1" model={model} status={tunnelStatus({})} />);
    expect(tunnelRowText()).toContain("Connecting...");

    // The server reopens a tunnel the host closed, so it is still on its way up.
    mount(
      <UrlsSection serverId="srv-1" model={model} status={tunnelStatus({ state: "closed" })} />,
    );
    expect(tunnelRowText()).toContain("Connecting...");

    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={tunnelStatus(
          { state: "reconnecting", url: tunnelUrl },
          { mcpUrls: [`${tunnelUrl}/mcp`, local] },
        )}
      />,
    );
    expect(tunnelRowText()).toContain(`${tunnelUrl}/mcp`);
    expect(tunnelRowText()).toContain("Reconnecting...");

    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={fakeTunnelStatus(tunnelUrl, "ephemeral")}
      />,
    );
    expect(tunnelRowText()).toContain(`${tunnelUrl}/mcp`);
    expect(tunnelRowText()).toContain("cloudflared · Changes when it restarts");
    expect(byTestId("mcp-server-tunnel-copy").textContent).toBe("Copy");
    // The tunnel URL has its own row, so the host rows list only this computer.
    expect(document.querySelectorAll('[data-testid="mcp-server-url"]')).toHaveLength(1);

    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={tunnelStatus({}, { enabled: false, mcpUrls: [] })}
      />,
    );
    expect(tunnelRowText()).toContain("cloudflared · Opens when MCP Server is on");
    expect(byTestId("mcp-server-urls").textContent).toContain("Turn on MCP Server to get a URL");
  });

  it("shows why a tunnel failed and retries the same provider", async () => {
    const { model, calls } = recordingModel();
    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={tunnelStatus({
          state: "error",
          error: "cloudflared is not installed or not on PATH. Install cloudflared and retry.",
        })}
      />,
    );

    expect(tunnelRowText()).toContain("Could not open the tunnel");
    expect(byTestId("mcp-server-tunnel-error").textContent).toBe(
      "cloudflared is not installed or not on PATH. Install cloudflared and retry.",
    );
    await press("mcp-server-tunnel-retry");
    expect(calls).toEqual([{ configure: { tunnelProviderId: "cloudflared" } }]);

    // A closed tunnel with the server on is on its way back up.
    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={tunnelStatus({ state: "closed", error: "cloudflared exited" })}
      />,
    );
    expect(tunnelRowText()).toContain("Connecting...");
  });

  it("offers the complete selectable URL beside a failed tunnel or custom copy", async () => {
    const { model } = recordingModel();
    const tunnel = "https://tunnel.example.org";
    const custom = "https://custom.example.org";
    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={tunnelStatus(
          { state: "ready", url: tunnel, stability: "stable" },
          { publicUrl: custom, mcpUrls: [`${tunnel}/mcp`, `${custom}/mcp`] },
        )}
      />,
    );
    denyClipboard();

    for (const [id, url] of [
      ["mcp-server-tunnel", tunnel],
      ["mcp-server-public-url", custom],
    ] as const) {
      await press(`${id}-copy`);
      const row = byTestId(id);
      expect(row.textContent).toContain("Unable to copy");
      expect(
        getComputedStyle(page.getByText(`${url}/mcp`, { exact: true }).element()).userSelect,
      ).toBe("all");
      expect(row.textContent).not.toContain("Copied");
    }
  });

  it.each([
    ["mcp-server-tunnel", "stop"],
    ["mcp-server-public-url", "remove"],
  ])("keeps both errors visible when copy and %s %s fail", async (id, action) => {
    const { model } = recordingModel({
      configureMcpServer: async () => {
        throw new Error("Configuration refused");
      },
    });
    const tunnel = "https://tunnel.example.org";
    const custom = "https://custom.example.org";
    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={tunnelStatus(
          { state: "ready", url: tunnel, stability: "stable" },
          { publicUrl: custom, mcpUrls: [`${tunnel}/mcp`, `${custom}/mcp`] },
        )}
      />,
    );
    denyClipboard();
    await press(`${id}-copy`);
    const row = page.getByTestId(id);
    await expect.element(row.getByText("Unable to copy")).toBeVisible();
    await press(`${id}-menu`);
    await press(`${id}-${action}`);
    await expect.element(row.getByText("Configuration refused")).toBeVisible();
    await expect.element(row.getByText("Unable to copy")).toBeVisible();
    await expect.element(page.getByTestId(`${id}-copy`)).toBeEnabled();
  });

  it("shows a ready tunnel whose URL is also the custom URL", () => {
    const { model } = recordingModel();
    const shared = "https://mcp.example.com";
    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={tunnelStatus(
          { state: "ready", url: shared, stability: "stable" },
          { publicUrl: shared, mcpUrls: [`${shared}/mcp`, "http://127.0.0.1:6777/mcp"] },
        )}
      />,
    );
    expect(tunnelRowText()).toContain(`${shared}/mcp`);
    expect(byTestId("mcp-server-tunnel-copy").textContent).toBe("Copy");
  });

  it("stops a tunnel from its menu", async () => {
    const { model, calls } = recordingModel();
    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={fakeTunnelStatus("https://abc.tunnel.example")}
      />,
    );
    await press("mcp-server-tunnel-menu");
    await press("mcp-server-tunnel-stop");
    expect(calls).toEqual([{ configure: { tunnelProviderId: null } }]);
  });

  it("adds a custom URL from its add row, and removes a saved one from its menu", async () => {
    const { model, calls } = recordingModel();
    mount(<UrlsSection serverId="srv-1" model={model} status={fakeStatus()} />);
    await press("mcp-server-public-url-add");
    expect(byTestId("mcp-server-public-url-input")).toBeTruthy();

    const custom = "https://mcp.example.com";
    mount(
      <UrlsSection
        serverId="srv-1"
        model={model}
        status={fakeStatus({
          publicUrl: custom,
          mcpUrls: [`${custom}/mcp`, "http://127.0.0.1:6777/mcp"],
        })}
      />,
    );
    expect(byTestId("mcp-server-public-url").textContent).toContain(`${custom}/mcp`);
    expect(byTestId("mcp-server-public-url").textContent).toContain("Custom URL");
    await press("mcp-server-public-url-menu");
    await press("mcp-server-public-url-remove");
    expect(calls).toEqual([{ configure: { publicUrl: null } }]);
  });
});

function connectApp(id: (typeof CONNECT_APPS)[number]["id"]) {
  const found = CONNECT_APPS.find((entry) => entry.id === id);
  if (!found) throw new Error(`No app ${id}`);
  return found;
}

describe("setup guides", () => {
  it("puts a new token into the Claude Code command", async () => {
    const { model } = recordingModel();
    mount(<ConnectAppSteps model={model} status={fakeStatus()} app={connectApp("claude-code")} />);
    expect(byTestId("mcp-server-connect-snippet").textContent).toContain("Bearer <token>");

    await press("mcp-server-token-create");
    expect(byTestId("mcp-server-connect-snippet").textContent).toBe(
      "claude mcp add --transport http byspace http://127.0.0.1:6777/mcp --header 'Authorization: Bearer pmcp_0123456789abcdef_secret'",
    );
  });

  it("copies the full setup command and clears its feedback when the guide changes", async () => {
    const { model } = recordingModel();
    const guide = (status: McpServerStatus) => (
      <ConnectAppSteps model={model} status={status} app={connectApp("codex")} />
    );
    const rerender = mount(guide(SIGN_IN_ONLY));
    const write = denyClipboard();
    await press("mcp-server-connect-snippet-copy");
    expect(byTestId("mcp-server-connect-snippet-copy").textContent).toBe("Retry");
    write.mockResolvedValue(undefined);
    await press("mcp-server-connect-snippet-copy");
    expect(write).toHaveBeenLastCalledWith(
      "codex mcp add byspace --url http://127.0.0.1:6777/mcp\ncodex mcp login byspace",
    );
    expect(byTestId("mcp-server-connect-snippet-copy").textContent).toBe("Copied");
    rerender(guide(ALL_OFF));
    expect(byTestId("mcp-server-connect-snippet-copy").textContent).toBe("Copy");
  });

  it("with tokens and sign-in off, warns and offers no token", () => {
    const { model } = recordingModel();
    mount(<ConnectAppSteps model={model} status={ALL_OFF} app={connectApp("codex")} />);
    expect(byTestId("mcp-server-connect-no-auth")).toBeTruthy();
    expect(document.querySelector('[data-testid="mcp-server-token-create"]')).toBeNull();
    expect(byTestId("mcp-server-connect-snippet").textContent).toBe(
      "codex mcp add byspace --url http://127.0.0.1:6777/mcp",
    );
  });

  it("with only sign-in on, has a local app sign in instead of sending a token", () => {
    const { model } = recordingModel();
    mount(<ConnectAppSteps model={model} status={SIGN_IN_ONLY} app={connectApp("codex")} />);
    expect(document.querySelector('[data-testid="mcp-server-token-create"]')).toBeNull();
    expect(document.querySelector('[data-testid="mcp-server-connect-no-auth"]')).toBeNull();
    expect(byTestId("mcp-server-connect-snippet").textContent).toBe(
      "codex mcp add byspace --url http://127.0.0.1:6777/mcp\ncodex mcp login byspace",
    );
  });

  it("gives Claude the tunnel's HTTPS URL and a button that opens Claude", () => {
    const { model } = recordingModel();
    mount(<ConnectAppSteps model={model} status={TUNNEL_BOTH_ON} app={connectApp("claude")} />);
    expect(byTestId("mcp-server-connect-url").textContent).toBe("https://abc.tunnel.example/mcp");
    expect(byTestId("mcp-server-connect-open").textContent).toBe("Open Claude");
    expect(document.querySelector('[data-testid="mcp-server-token-create"]')).toBeNull();
    expect(byTestId("mcp-server-connect-docs").textContent).toBe("Claude MCP docs");
  });

  it("puts a new token into Hermes Agent's config.yaml entry and links its MCP docs", async () => {
    const { model } = recordingModel();
    mount(<ConnectAppSteps model={model} status={fakeStatus()} app={connectApp("hermes")} />);
    expect(document.body.textContent).toContain("Add the setup below to ~/.hermes/config.yaml.");

    await press("mcp-server-token-create");
    expect(byTestId("mcp-server-connect-snippet").textContent).toBe(
      [
        "mcp_servers:",
        "  byspace:",
        '    url: "http://127.0.0.1:6777/mcp"',
        "    headers:",
        '      Authorization: "Bearer pmcp_0123456789abcdef_secret"',
      ].join("\n"),
    );
    expect(byTestId("mcp-server-connect-docs").textContent).toBe("Hermes Agent MCP docs");
  });

  it("tells the owner what Claude needs before it can connect", () => {
    const { model } = recordingModel();
    mount(<ConnectAppSteps model={model} status={BOTH_ON} app={connectApp("claude")} />);
    expect(byTestId("mcp-server-connect-needs-public").textContent).toContain(
      "Claude connects from the internet. Add a tunnel or a custom URL first.",
    );

    const tunnelTokensOnly = fakeTunnelStatus("https://abc.tunnel.example");
    mount(<ConnectAppSteps model={model} status={tunnelTokensOnly} app={connectApp("chatgpt")} />);
    expect(byTestId("mcp-server-connect-needs-sign-in").textContent).toContain(
      "ChatGPT cannot send a token. Turn on OAuth first.",
    );
  });
});
