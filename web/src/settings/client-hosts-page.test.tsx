/**
 * @vitest-environment jsdom
 */
import React, { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { i18n as testI18n } from "@/i18n/i18next";
import { normalizeEndpoint } from "@/protocol/daemon-endpoints";
import type { HostProfile } from "@/types/host-connection";
import type { ConfirmDialogInput } from "@/utils/confirm-dialog";

// The page under test renders its own copy through the real i18n instance (English).
void testI18n;

const { hosts, removeHostMock, confirmDialogMock } = vi.hoisted(() => ({
  hosts: [] as HostProfile[],
  removeHostMock: vi.fn(async (_serverId: string) => {}),
  confirmDialogMock: vi.fn(async (_input: ConfirmDialogInput) => true),
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHosts: () => hosts,
  useHostMutations: () => ({ removeHost: removeHostMock }),
  useHostRuntimeSnapshot: () => null,
  getHostRuntimeStore: () => ({ refreshActiveLatencies: () => {} }),
}));

// Sibling sections of the detail page; the remove control is what this test is about.
vi.mock("@/settings/host-page", () => ({ ConnectionsSection: () => null }));
vi.mock("@/settings/host-appearance-section", () => ({ HostAppearanceSection: () => null }));
vi.mock("@/utils/confirm-dialog", () => ({ confirmDialog: confirmDialogMock }));

import { ClientHostDetailPage } from "./client-hosts-page";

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

describe("ClientHostDetailPage", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    hosts.length = 0;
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
        <ClientHostDetailPage
          serverId="srv_local"
          onBack={() => {}}
          onHostRemoved={onHostRemoved}
        />,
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
});
