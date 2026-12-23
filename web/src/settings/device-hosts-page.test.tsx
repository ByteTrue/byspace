/**
 * @vitest-environment jsdom
 */
import React, { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { i18n as testI18n } from "@/i18n/i18next";
import { normalizeEndpoint } from "@/protocol/daemon-endpoints";
import type { HostProfile } from "@/types/host-connection";
import type { ConfirmDialogInput } from "@/utils/confirm-dialog";

// The page under test renders its own copy through the real i18n instance (English).
void testI18n;

const { hosts, snapshots, removeHostMock, confirmDialogMock } = vi.hoisted(() => ({
  hosts: [] as HostProfile[],
  snapshots: new Map<string, unknown>(),
  removeHostMock: vi.fn(async (_serverId: string) => {}),
  confirmDialogMock: vi.fn(async (_input: ConfirmDialogInput) => true),
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHosts: () => hosts,
  useHostMutations: () => ({ removeHost: removeHostMock }),
  useHostRuntimeSnapshot: (serverId: string) => snapshots.get(serverId) ?? null,
  useHostRuntimeConnectionStatus: () => "error",
  getHostRuntimeStore: () => ({ runProbeCycleNow: vi.fn(async () => {}) }),
}));

// Sibling sections of the detail page; the remove control is what this test is about.
vi.mock("@/settings/host-page", () => ({
  ConnectionsSection: () => null,
  HostConnectionError: () => null,
}));
vi.mock("@/settings/host-appearance-section", () => ({ HostAppearanceSection: () => null }));
vi.mock("@/utils/confirm-dialog", () => ({ confirmDialog: confirmDialogMock }));

import { HostDetailPage, HostsSection } from "./device-hosts-page";

function hostServingThisPage(): HostProfile {
  return {
    serverId: "srv_local",
    label: "Workstation",
    appearance: { color: "none", badgeDisplay: "auto" },
    lifecycle: {},
    connections: [
      {
        id: "conn_local",
        type: "directTcp",
        endpoint: normalizeEndpoint(window.location.host),
        useTls: false,
      },
    ],
    pinnedConnectionId: null,
    createdAt: "",
    updatedAt: "",
  };
}

describe("HostDetailPage", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    hosts.length = 0;
    snapshots.clear();
    hosts.push(hostServingThisPage());
    removeHostMock.mockClear();
    confirmDialogMock.mockClear();
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(() => {
    act(() => {
      root.unmount();
    });
    container.remove();
  });

  it("removes the host that serves this page like any other host", async () => {
    const onHostRemoved = vi.fn();

    await act(async () => {
      root.render(
        <HostDetailPage serverId="srv_local" onBack={() => {}} onHostRemoved={onHostRemoved} />,
      );
    });

    expect(container.textContent).toContain("Remove host");
    expect(container.textContent).toContain(
      "Removes this host and its saved connections from this device",
    );
    expect(container.textContent).not.toContain("localhost");

    const removeButton = container.querySelector<HTMLButtonElement>(
      '[data-testid="host-page-remove-host-button"]',
    );
    expect(removeButton).not.toBeNull();

    await act(async () => {
      removeButton?.click();
    });

    expect(confirmDialogMock).toHaveBeenCalledWith(
      expect.objectContaining({
        title: "Remove host",
        message: "Remove Workstation? This will delete its saved connections.",
        confirmLabel: "Remove",
      }),
    );
    expect(removeHostMock).toHaveBeenCalledWith("srv_local");
    expect(onHostRemoved).toHaveBeenCalledTimes(1);
  });

  it("shows the refusal short status in the hosts list when a host is refused", async () => {
    snapshots.set("srv_local", {
      serverId: "srv_local",
      connectionStatus: "error",
      helloRejection: { reason: "password_required", accepts: ["password"] },
      probeByConnectionId: new Map(),
      activeConnection: null,
      activeConnectionId: null,
      daemonConnection: null,
      lastError: "Password required",
      lastOnlineAt: null,
      agentDirectoryStatus: "idle",
      agentDirectoryError: null,
      hasEverLoadedAgentDirectory: false,
      helloRejectionEpisode: 1,
      connectionGeneration: 0,
      connectionEpoch: 0,
    });

    const queryClient = new QueryClient();
    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <HostsSection onSelectHost={() => {}} onAddHost={() => {}} />
        </QueryClientProvider>,
      );
    });

    const row = container.querySelector('[data-testid="client-host-row-srv_local"]');
    expect(row?.textContent).toContain("Password required");
  });

  it("shows the pinned route identity and its failure reason in the hosts list", async () => {
    const pinned: HostProfile = {
      ...hostServingThisPage(),
      serverId: "srv_pinned",
      label: "Pinned Host",
      connections: [
        {
          id: "direct:localhost:6777",
          type: "directTcp",
          endpoint: "localhost:6777",
          useTls: false,
        },
        {
          id: "relay:wss:relay.example.com:443",
          type: "relay",
          relayEndpoint: "relay.example.com:443",
          useTls: true,
          daemonPublicKeyB64: "pk",
          label: "Home VPS",
        },
      ],
      pinnedConnectionId: "relay:wss:relay.example.com:443",
    };
    hosts.splice(0, hosts.length, pinned);
    snapshots.set("srv_pinned", {
      serverId: "srv_pinned",
      connectionStatus: "error",
      activeConnection: null,
      activeConnectionId: null,
      probeByConnectionId: new Map([
        [
          "relay:wss:relay.example.com:443",
          {
            status: "unavailable",
            latencyMs: null,
            failure: "connect ECONNREFUSED",
          },
        ],
      ]),
      helloRejection: null,
      daemonConnection: null,
      lastError: "connect ECONNREFUSED",
      lastOnlineAt: null,
      agentDirectoryStatus: "idle",
      agentDirectoryError: null,
      hasEverLoadedAgentDirectory: false,
      helloRejectionEpisode: 0,
      connectionGeneration: 0,
      connectionEpoch: 0,
    });

    const queryClient = new QueryClient();
    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <HostsSection onSelectHost={() => {}} onAddHost={() => {}} />
        </QueryClientProvider>,
      );
    });

    const row = container.querySelector('[data-testid="client-host-row-srv_pinned"]');
    expect(row?.textContent).toContain("Relay · Home VPS");
    expect(row?.textContent).toContain("Offline");
    expect(row?.textContent).toContain("Could not reach the relay");
  });

  it("orders the local host first in the saved hosts list", async () => {
    const remote: HostProfile = {
      ...hostServingThisPage(),
      serverId: "srv_remote",
      label: "Remote box",
      connections: [
        {
          id: "direct:192.168.1.20:6777",
          type: "directTcp",
          endpoint: "192.168.1.20:6777",
          useTls: false,
        },
      ],
    };
    hosts.push(remote);

    const queryClient = new QueryClient();
    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <HostsSection onSelectHost={() => {}} onAddHost={() => {}} />
        </QueryClientProvider>,
      );
    });

    const rows = Array.from(
      container.querySelectorAll<HTMLElement>('[data-testid^="client-host-row-"]'),
    );
    expect(rows.map((row) => row.dataset.testid)).toEqual([
      "client-host-row-srv_local",
      "client-host-row-srv_remote",
    ]);
  });
});
