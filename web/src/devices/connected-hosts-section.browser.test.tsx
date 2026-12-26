import React from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { afterEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { DaemonSessionSummary, HostDirectory } from "@/protocol/messages";
import { ConnectedHostsSection } from "./connected-hosts-section";

const runtime = vi.hoisted(() => {
  const handlers = new Map<
    string,
    Set<(message: { type: string; payload: Record<string, unknown> }) => void>
  >();
  const on = (
    type: string,
    handler: (message: { type: string; payload: Record<string, unknown> }) => void,
  ) => {
    const set = handlers.get(type) ?? new Set();
    set.add(handler);
    handlers.set(type, set);
    return () => set.delete(handler);
  };
  const observeHosts = vi.fn();
  const releaseHosts = vi.fn().mockResolvedValue(undefined);
  const connection = {
    on,
    observeHosts,
    releaseHosts,
    listConnectedClients: vi.fn(),
    host: { on, observeHosts, releaseHosts },
  };
  return { connection, handlers };
});

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: () => runtime.connection,
  useHostRuntimeSnapshot: () => ({ connectionStatus: "online", connectionEpoch: 1 }),
  useHostRuntimeIsConnected: () => true,
  useHostRuntimeClient: () => runtime.connection,
  useHosts: () => [],
}));

vi.mock("@/stores/session-store", () => {
  const store = {
    sessions: {
      srv_1: {
        serverInfo: {
          features: { connectedClients: true, connectedHosts: true },
          permissions: [
            "daemon.read",
            "daemon.manage",
            "tunnel.manage",
            "access.manage",
            "workspace.read",
            "workspace.write",
            "workspace.manage",
            "automation.manage",
          ],
        },
      },
    },
  } as Record<string, unknown>;
  store.useSessionStore = (selector: (state: unknown) => unknown) => selector(store);
  return store;
});

let root: Root | undefined;
afterEach(() => {
  flushSync(() => root?.unmount());
  document.body.replaceChildren();
  vi.clearAllMocks();
});

function render(element: React.ReactElement) {
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() => root!.render(<I18nextProvider i18n={i18n}>{element}</I18nextProvider>));
}

function session(overrides: Partial<DaemonSessionSummary>): DaemonSessionSummary {
  return {
    sessionId: "sess_default",
    principalId: "owner",
    isCurrentSession: false,
    name: null,
    platform: null,
    clientType: "browser",
    appVersion: "0.37.1",
    transport: "direct",
    authMethod: "unprotected",
    permissions: [
      "daemon.read",
      "daemon.manage",
      "tunnel.manage",
      "access.manage",
      "workspace.read",
      "workspace.write",
      "workspace.manage",
      "automation.manage",
    ],
    connectedAt: new Date().toISOString(),
    socketCount: 1,
    ...overrides,
  };
}

const directory: HostDirectory = {
  self: { serverId: "srv_1", label: "Me" },
  hosts: [
    {
      registrationId: "hst_online",
      serverId: "srv_b",
      label: "Build box",
      source: { id: "owner", key: "k1" },
      metadata: {},
      enabled: true,
      status: "online",
      targetDescription: "tcp://10.0.0.5:6777",
      lastOnlineAt: new Date().toISOString(),
      nextRetryAt: null,
      error: null,
      version: "0.37.1",
      permissions: ["daemon.read"],
      connectedAt: new Date().toISOString(),
    },
    {
      registrationId: "hst_error",
      serverId: "srv_c",
      label: "Old lab",
      source: { id: "owner", key: "k2" },
      metadata: {},
      enabled: true,
      status: "error",
      targetDescription: "tcp://10.0.0.6:6777",
      lastOnlineAt: null,
      nextRetryAt: null,
      error: { code: "server_id_mismatch", message: "Daemon identity changed" },
    },
  ],
};

it("lists inbound host links with routed sessions and outbound host statuses", async () => {
  await i18n.changeLanguage("en");
  runtime.connection.observeHosts.mockResolvedValue({
    directory,
    subscriptionId: "sub_hosts",
  });
  runtime.connection.listConnectedClients.mockResolvedValue({
    requestId: "clients",
    subscriptionId: "sub_clients",
    sessions: [
      session({
        sessionId: "sess_host_link",
        name: "Peer daemon",
        clientType: "cli",
        servesHostLink: true,
        transport: "direct",
      }),
      session({
        sessionId: "sess_routed",
        name: "Routed app",
        transport: "via",
        viaSessionId: "sess_host_link",
      }),
    ],
  });

  render(<ConnectedHostsSection serverId="srv_1" />);
  const section = page.getByTestId("devices-connected-hosts-card");
  await expect.element(section).toBeVisible();
  const inbound = page.getByTestId("devices-inbound-host-sess_host_link");
  await expect.element(inbound).toHaveTextContent("Peer daemon");
  await expect.element(inbound).toHaveTextContent("Inbound");
  await expect.element(inbound).toHaveTextContent("1 routed");
  await inbound.click();
  await expect.element(page.getByTestId("devices-routed-session-sess_routed")).toBeVisible();

  const online = page.getByTestId("devices-outbound-host-hst_online");
  await expect.element(online).toHaveTextContent("Build box");
  await expect.element(online).toHaveTextContent("Outbound");
  const errorRow = page.getByTestId("devices-outbound-host-hst_error");
  await expect.element(errorRow).toHaveTextContent("Old lab");
  await expect.element(errorRow).toHaveTextContent("Error");
  await errorRow.click();
  await expect.element(errorRow).toBeVisible();
  await expect.element(page.getByText("Daemon identity changed")).toBeVisible();
});
