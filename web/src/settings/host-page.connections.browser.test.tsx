import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { HostProfile } from "@/types/host-connection";
import type { DaemonPairingOffer } from "@/protocol/messages";

const mocks = vi.hoisted(() => ({
  host: null as HostProfile | null,
  snapshot: null as unknown,
  removeConnection: vi.fn(async () => {}),
  reorderConnections: vi.fn(async () => {}),
  setPinnedConnection: vi.fn(async (_serverId: string, _connectionId: string | null) => {}),
  testRoutes: vi.fn(async () => {}),
  upsertConnectionFromOfferUrl: vi.fn(async () => mocks.host),
  connection: {
    getDaemonPairingOffer: vi.fn<() => Promise<{ offers: DaemonPairingOffer[] }>>(async () => ({
      offers: [],
    })),
  },
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeSnapshot: () => mocks.snapshot,
  useHostRuntimeConnection: () => mocks.connection,
  useHostMutations: () => ({
    removeConnection: mocks.removeConnection,
    reorderConnections: mocks.reorderConnections,
    setPinnedConnection: mocks.setPinnedConnection,
    upsertConnectionFromOfferUrl: mocks.upsertConnectionFromOfferUrl,
  }),
  getHostRuntimeStore: () => ({ testRoutes: mocks.testRoutes }),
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

function offerFor(input: { endpointId: string; label: string; address: string; useTls: boolean }) {
  return {
    ...input,
    url: `https://app.example/#offer=${input.endpointId}`,
    qr: null,
  };
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mocks.host = makeHost();
  mocks.snapshot = {
    serverId: "srv_local",
    connectionStatus: "online",
    activeConnectionId: "direct:localhost:6777",
    probeByConnectionId: new Map(),
    helloRejection: null,
  };
  mocks.removeConnection.mockClear();
  mocks.reorderConnections.mockClear();
  mocks.setPinnedConnection.mockClear();
  mocks.testRoutes.mockClear();
  mocks.upsertConnectionFromOfferUrl.mockReset();
  mocks.upsertConnectionFromOfferUrl.mockImplementation(async () => mocks.host);
  mocks.connection.getDaemonPairingOffer.mockReset();
  mocks.connection.getDaemonPairingOffer.mockResolvedValue({ offers: [] });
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

it("shows automatic route selection and pins a route from Connections", async () => {
  mount(
    <ConnectionsSection
      host={mocks.host!}
      originLabelFor={(serverId) => (serverId === "srv_origin" ? "Build Box" : null)}
    />,
  );

  await expect
    .element(page.getByTestId("host-connections-selection-mode"))
    .toHaveTextContent("Automatic");
  expect(page.getByTestId("host-route-pinned-routed:srv_origin").query()).toBeNull();

  const pinButton = page.getByTestId("host-route-pin-routed:srv_origin");
  await expect.element(pinButton).toHaveTextContent("Pin");
  await pinButton.click();
  await vi.waitFor(() => {
    expect(mocks.setPinnedConnection).toHaveBeenCalledWith("srv_local", "routed:srv_origin");
  });
});

it("shows the pinned route distinctly and unpins it back to automatic selection", async () => {
  mocks.host = {
    ...makeHost(),
    pinnedConnectionId: "routed:srv_origin",
  };
  mount(
    <ConnectionsSection
      host={mocks.host}
      originLabelFor={(serverId) => (serverId === "srv_origin" ? "Build Box" : null)}
    />,
  );

  await expect
    .element(page.getByTestId("host-connections-selection-mode"))
    .toHaveTextContent("Pinned to Routed (Build Box)");
  await expect
    .element(page.getByTestId("host-route-pinned-routed:srv_origin"))
    .toHaveTextContent("Pinned");
  expect(page.getByTestId("host-route-pinned-direct:localhost:6777").query()).toBeNull();

  const unpinButton = page.getByTestId("host-route-pin-routed:srv_origin");
  await expect.element(unpinButton).toHaveTextContent("Unpin");
  await expect
    .element(page.getByTestId("host-route-pin-direct:localhost:6777"))
    .toHaveTextContent("Pin");
  await unpinButton.click();
  await vi.waitFor(() => {
    expect(mocks.setPinnedConnection).toHaveBeenCalledWith("srv_local", null);
  });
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

it("shows relay route labels and falls back to the endpoint when the label is absent", async () => {
  mocks.host = {
    ...makeHost(),
    connections: [
      {
        id: "relay:wss:relay-a.example.com:443",
        type: "relay",
        relayEndpoint: "relay-a.example.com:443",
        useTls: true,
        daemonPublicKeyB64: "pk",
        label: "Home VPS",
      },
      {
        id: "relay:relay-b.example.com:8080",
        type: "relay",
        relayEndpoint: "relay-b.example.com:8080",
        daemonPublicKeyB64: "pk",
      },
    ],
  };
  mount(<ConnectionsSection host={mocks.host} />);

  await expect
    .element(page.getByTestId("host-connection-relay:wss:relay-a.example.com:443"))
    .toHaveTextContent("Relay (Home VPS)");
  await expect
    .element(page.getByTestId("host-connection-relay:relay-b.example.com:8080"))
    .toHaveTextContent("Relay (relay-b.example.com:8080)");
});

it("lists daemon relay endpoints and adds one route only when the user asks", async () => {
  mocks.connection.getDaemonPairingOffer.mockResolvedValue({
    offers: [
      offerFor({
        endpointId: "relay_home",
        label: "Home VPS",
        address: "relay-home.example.com:443",
        useTls: true,
      }),
      offerFor({
        endpointId: "relay_work",
        label: "Work",
        address: "relay-work.example.com:8080",
        useTls: false,
      }),
    ],
  });
  mount(<ConnectionsSection host={mocks.host!} />);

  await expect
    .element(page.getByTestId("host-relay-endpoint-relay_home"))
    .toHaveTextContent("Home VPS");
  await expect
    .element(page.getByTestId("host-relay-endpoint-relay_work"))
    .toHaveTextContent("Work");
  expect(mocks.upsertConnectionFromOfferUrl).not.toHaveBeenCalled();

  await page.getByTestId("host-relay-endpoint-add-relay_work").click();
  await vi.waitFor(() => {
    expect(mocks.upsertConnectionFromOfferUrl).toHaveBeenCalledWith(
      "https://app.example/#offer=relay_work",
    );
  });
  await expect
    .element(page.getByTestId("host-relay-endpoint-add-relay_work"))
    .toHaveTextContent("Added");
});

it("keeps an added route failure visible and allows retrying", async () => {
  mocks.connection.getDaemonPairingOffer.mockResolvedValue({
    offers: [
      offerFor({
        endpointId: "relay_home",
        label: "Home VPS",
        address: "relay-home.example.com:443",
        useTls: true,
      }),
    ],
  });
  mocks.upsertConnectionFromOfferUrl.mockRejectedValueOnce(new Error("route save failed"));
  mount(<ConnectionsSection host={mocks.host!} />);

  await page.getByTestId("host-relay-endpoint-add-relay_home").click();
  await expect
    .element(page.getByTestId("host-relay-endpoint-add-error"))
    .toHaveTextContent("route save failed");
  await expect.element(page.getByTestId("host-relay-endpoint-add-relay_home")).toBeEnabled();

  await page.getByTestId("host-relay-endpoint-add-relay_home").click();
  await vi.waitFor(() => {
    expect(mocks.upsertConnectionFromOfferUrl).toHaveBeenCalledTimes(2);
  });
  await expect.element(page.getByTestId("host-relay-endpoint-add-error")).not.toBeInTheDocument();
});

it("keeps saved route order across direct and local IPC routes without promoting local IPC", async () => {
  const socket = {
    id: "socket:/tmp/byspace.sock",
    type: "directSocket" as const,
    path: "/tmp/byspace.sock",
  };
  mocks.host = {
    ...makeHost(),
    connections: [mocks.host!.connections[0]!, socket],
  };
  mount(<ConnectionsSection host={mocks.host} />);

  const rows = Array.from(
    document.querySelectorAll<HTMLElement>('[data-testid^="host-connection-"]'),
  );
  expect(rows.map((row) => row.dataset.testid)).toEqual([
    "host-connection-direct:localhost:6777",
    "host-connection-socket:/tmp/byspace.sock",
  ]);
});

it("shows route status, last-known latency, failure details, and runs a manual test", async () => {
  mocks.host = {
    ...makeHost(),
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
  };
  mocks.snapshot = {
    ...(mocks.snapshot as Record<string, unknown>),
    probeByConnectionId: new Map([
      ["direct:localhost:6777", { status: "available", latencyMs: 12 }],
      [
        "relay:wss:relay.example.com:443",
        {
          status: "unavailable",
          latencyMs: 48,
          failure: "connect ECONNREFUSED",
        },
      ],
    ]),
  };
  mount(<ConnectionsSection host={mocks.host} />);

  await expect
    .element(page.getByTestId("host-route-status-direct:localhost:6777"))
    .toHaveTextContent("Available");
  await expect
    .element(page.getByTestId("host-route-latency-direct:localhost:6777"))
    .toHaveTextContent("12ms");
  await expect
    .element(page.getByTestId("host-route-status-relay:wss:relay.example.com:443"))
    .toHaveTextContent("Relay unreachable");
  await expect
    .element(page.getByTestId("host-route-latency-relay:wss:relay.example.com:443"))
    .toHaveTextContent("48ms");
  await expect
    .element(page.getByTestId("host-connection-failure-relay:wss:relay.example.com:443"))
    .toHaveTextContent("connect ECONNREFUSED");

  await page.getByTestId("host-route-test-relay:wss:relay.example.com:443").click();
  await vi.waitFor(() => {
    expect(mocks.testRoutes).toHaveBeenCalledWith("srv_local");
  });
});

it("shows a disabled testing state while a route probe is pending", async () => {
  mocks.snapshot = {
    ...(mocks.snapshot as Record<string, unknown>),
    probeByConnectionId: new Map([["direct:localhost:6777", { status: "pending", latencyMs: 12 }]]),
  };
  mount(<ConnectionsSection host={mocks.host!} />);

  await expect
    .element(page.getByTestId("host-route-status-direct:localhost:6777"))
    .toHaveTextContent("Testing...");
  await expect
    .element(page.getByTestId("host-route-latency-direct:localhost:6777"))
    .toHaveTextContent("12ms");
  await expect.element(page.getByTestId("host-route-test-direct:localhost:6777")).toBeDisabled();
});
