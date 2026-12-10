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

// The page under test renders its own copy through the real i18n instance (English).
void testI18n;

const { hosts, removeHostMock } = vi.hoisted(() => ({
  hosts: [] as HostProfile[],
  removeHostMock: vi.fn(async (_serverId: string) => {}),
}));

vi.mock("@/runtime/host-runtime", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/runtime/host-runtime")>()),
  useHosts: () => hosts,
  useHostMutations: () => ({ removeHost: removeHostMock }),
  useHostRuntimeIsConnected: () => false,
  useHostRuntimeSnapshot: () => null,
  useHostRuntimeClient: () => null,
  useHostRuntimeConnectionStatuses: () => new Map(),
  useHostLastSeen: () => undefined,
}));

// Sibling sections of the page; the remove control is what this test is about.
vi.mock("@/settings/network-section", () => ({ NetworkSection: () => null }));
vi.mock("@/settings/daemon-service-section", () => ({ DaemonServiceSection: () => null }));
vi.mock("@/settings/host-appearance-section", () => ({ HostAppearanceSection: () => null }));
vi.mock("@/settings/default-shell-section", () => ({ DefaultShellSection: () => null }));
vi.mock("@/settings/pair-device-modal", () => ({ PairDeviceModal: () => null }));

import { HostSettingsPage } from "./host-page";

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
    preferredConnectionId: null,
    createdAt: "",
    updatedAt: "",
  };
}

describe("HostSettingsPage", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    hosts.length = 0;
    hosts.push(hostServingThisPage());
    removeHostMock.mockClear();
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
        <QueryClientProvider client={new QueryClient()}>
          <HostSettingsPage serverId="srv_local" onHostRemoved={onHostRemoved} />
        </QueryClientProvider>,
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

    expect(document.body.textContent).toContain("Remove host");
    expect(document.body.textContent).toContain(
      "Remove Workstation? This will delete its saved connections.",
    );
    expect(document.body.textContent).not.toContain("localhost");

    const confirmButton = document.querySelector<HTMLButtonElement>(
      '[data-testid="remove-host-confirm"]',
    );
    expect(confirmButton).not.toBeNull();

    await act(async () => {
      confirmButton?.click();
    });

    expect(removeHostMock).toHaveBeenCalledWith("srv_local");
    expect(onHostRemoved).toHaveBeenCalledTimes(1);
  });
});
