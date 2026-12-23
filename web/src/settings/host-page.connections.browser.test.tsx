import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { HostProfile } from "@/types/host-connection";

const mocks = vi.hoisted(() => ({
  host: null as HostProfile | null,
  snapshot: null as unknown,
  removeConnection: vi.fn(async () => {}),
  reorderConnections: vi.fn(async () => {}),
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeSnapshot: () => mocks.snapshot,
  useHostRuntimeConnection: () => null,
  useHostRuntimeIsConnected: () => false,
  useHostMutations: () => ({
    removeConnection: mocks.removeConnection,
    reorderConnections: mocks.reorderConnections,
    setPinnedConnection: vi.fn(async () => {}),
    upsertConnectionFromOfferUrl: vi.fn(async () => mocks.host),
  }),
  getHostRuntimeStore: () => ({ runProbeCycleNow: vi.fn(async () => {}) }),
}));

vi.mock("@/app/theme-object", async () => {
  const { darkTheme } = await import("@/styles/theme");
  return { useThemeObject: () => darkTheme };
});

vi.mock("@/hosts/add-host-modal", async () => {
  const React = await import("react");
  return {
    AddHostModal: ({ visible, onClose }: { visible: boolean; onClose: () => void }) =>
      visible
        ? React.createElement(
            "button",
            { type: "button", "data-testid": "add-host-modal", onClick: onClose },
            "Add host modal",
          )
        : null,
  };
});

import { ConnectionsSection } from "./connections-section";

function makeHost(): HostProfile {
  return {
    serverId: "srv_local",
    label: "Workstation",
    appearance: { color: "none", badgeDisplay: "auto" },
    lifecycle: {},
    connections: [
      {
        id: "direct:localhost:6777",
        type: "directTcp",
        endpoint: "localhost:6777",
        useTls: false,
      },
      {
        id: "routed:srv_origin",
        type: "routed",
        originServerId: "srv_origin",
      },
    ],
    pinnedConnectionId: null,
    createdAt: "2026-01-01T00:00:00.000Z",
    updatedAt: "2026-01-01T00:00:00.000Z",
  };
}

let root: Root | undefined;
let container: HTMLDivElement | undefined;
let queryClient: QueryClient | undefined;

function mount(element: React.ReactElement): void {
  container = document.createElement("div");
  document.body.append(container);
  queryClient = new QueryClient();
  root = createRoot(container);
  flushSync(() =>
    root!.render(
      <QueryClientProvider client={queryClient!}>
        <I18nextProvider i18n={i18n}>{element}</I18nextProvider>
      </QueryClientProvider>,
    ),
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mocks.host = makeHost();
  mocks.snapshot = {
    serverId: "srv_local",
    activeConnectionId: "direct:localhost:6777",
    probeByConnectionId: new Map(),
    helloRejection: null,
  };
  mocks.removeConnection.mockClear();
  mocks.reorderConnections.mockClear();
});

afterEach(() => {
  if (root) {
    flushSync(() => root!.unmount());
    root = undefined;
  }
  container?.remove();
  container = undefined;
  queryClient?.clear();
  queryClient = undefined;
  document.body.replaceChildren();
});

it("shows the active route badge and adds a route from host detail", async () => {
  mount(
    <ConnectionsSection
      host={mocks.host!}
      originLabelFor={(serverId) => (serverId === "srv_origin" ? "Build Box" : null)}
    />,
  );

  const activeBadge = page.getByTestId("host-route-active-direct:localhost:6777");
  await expect.element(activeBadge).toBeVisible();
  expect(activeBadge.element().textContent).toBe("Active");
  expect(page.getByTestId("host-route-active-routed:srv_origin").query()).toBeNull();
  expect(page.getByText("Routed (Build Box)").query()).not.toBeNull();
  expect(
    page.getByText("How this device reaches Workstation, tried in order.").query(),
  ).not.toBeNull();

  const addButton = page.getByTestId("host-page-add-connection");
  await expect.element(addButton).toBeVisible();
  expect(addButton.element().textContent).toContain("Add route");
  expect(page.getByTestId("add-host-modal").query()).toBeNull();
  await addButton.click();
  await expect.element(page.getByTestId("add-host-modal")).toBeVisible();
});

it("shows saved Remote SSH as unsupported and removes it", async () => {
  mocks.host = {
    ...makeHost(),
    connections: [
      {
        id: "ssh:me%40box::",
        type: "remoteSsh",
        host: "me@box",
        sshPort: 2222,
      },
    ],
    pinnedConnectionId: null,
  };
  mount(<ConnectionsSection host={mocks.host} />);

  const unsupported = page.getByTestId("host-connection-unsupported-ssh:me%40box::");
  await expect.element(unsupported).toBeVisible();
  expect(unsupported.element().textContent).toContain("Remote SSH is not supported");
  expect(page.getByText("Unsupported").query()).not.toBeNull();
  const removeButton = page.getByRole("button", { name: "Remove" });
  await expect.element(removeButton).toBeVisible();
  await removeButton.click();
  const confirm = page.getByTestId("remove-connection-confirm");
  await expect.element(confirm).toBeVisible();
  await confirm.click();
  expect(mocks.removeConnection).toHaveBeenCalledWith("srv_local", "ssh:me%40box::");
});
