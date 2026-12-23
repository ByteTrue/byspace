import { useSyncExternalStore } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { DaemonPairingOffer, MutableDaemonConfig, RelayEndpoint } from "@/protocol/messages";

const mocks = vi.hoisted(() => {
  const listeners = new Set<() => void>();
  return {
    listeners,
    config: null as MutableDaemonConfig | null,
    relayStatuses: [] as unknown[],
    offers: [] as DaemonPairingOffer[],
    permissions: undefined as readonly string[] | undefined,
    activeEndpoint: "relay-home.example.com:443" as string | null,
    confirmResult: true,
    patchConfig: vi.fn(),
    getDaemonStatus: vi.fn(),
    getDaemonPairingOffer: vi.fn(),
    confirmDialog: vi.fn(),
  };
});

function emitConfigChange() {
  for (const listener of mocks.listeners) listener();
}

vi.mock("@/hooks/use-daemon-config", () => ({
  useDaemonConfig: () => {
    const config = useSyncExternalStore(
      (listener) => {
        mocks.listeners.add(listener);
        return () => mocks.listeners.delete(listener);
      },
      () => mocks.config,
    );
    return {
      config,
      readError: null,
      isLoading: false,
      isFetching: false,
      refetchConfig: async () => {},
      patchConfig: mocks.patchConfig,
    };
  },
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: () => ({
    getDaemonStatus: mocks.getDaemonStatus,
    getDaemonPairingOffer: mocks.getDaemonPairingOffer,
  }),
  useHostRuntimeSnapshot: () => ({
    connectionStatus: "online",
    activeConnection:
      mocks.activeEndpoint === null
        ? null
        : { type: "relay", endpoint: mocks.activeEndpoint, display: "relay" },
  }),
}));

vi.mock("@/stores/session-store", () => ({
  useSessionStore: (selector: (state: unknown) => unknown) =>
    selector({
      sessions: {
        srv_local: {
          serverInfo: {
            permissions: mocks.permissions,
          },
        },
      },
    }),
}));

vi.mock("@/utils/confirm-dialog", () => ({
  confirmDialog: (...args: unknown[]) => {
    mocks.confirmDialog(...args);
    return Promise.resolve(mocks.confirmResult);
  },
}));

import { HostRelayPage } from "./host-relay-section";

function makeEndpoint(overrides: Partial<RelayEndpoint> = {}): RelayEndpoint {
  return {
    id: "relay_home",
    label: "Home VPS",
    address: "relay-home.example.com:443",
    useTls: true,
    internalAddress: null,
    internalUseTls: null,
    enabled: true,
    ...overrides,
  };
}

function makeConfig(
  endpoints: RelayEndpoint[],
  webBaseUrl = "https://app.example",
): MutableDaemonConfig {
  return {
    relayEndpoints: endpoints,
    app: { baseUrl: webBaseUrl },
    providers: {},
    metadataGeneration: { providers: [] },
    autoArchiveAfterMerge: false,
    idleRuntimeCleanup: true,
    appendSystemPrompt: "",
    update: {
      autoCheck: true,
      autoDownload: true,
      idleAutoRestart: true,
      checkIntervalMinutes: 360,
    },
    keepAwake: "system",
    startAtLogin: false,
  };
}

function statusFor(endpoint: RelayEndpoint, overrides: Record<string, unknown> = {}) {
  return {
    ...endpoint,
    status: endpoint.enabled ? "connected" : "disabled",
    lastError: null,
    connectedSince: endpoint.enabled ? "2026-01-01T00:00:00.000Z" : null,
    ...overrides,
  };
}

function offerFor(endpoint: RelayEndpoint, baseUrl = "https://app.example"): DaemonPairingOffer {
  return {
    endpointId: endpoint.id,
    label: endpoint.label,
    address: endpoint.address,
    useTls: endpoint.useTls,
    url: `${baseUrl}/#offer=${endpoint.id}`,
    qr: "QR",
  };
}

let root: Root | undefined;
let container: HTMLDivElement | undefined;
let queryClient: QueryClient | undefined;

function mount(): void {
  container = document.createElement("div");
  document.body.append(container);
  queryClient = new QueryClient();
  root = createRoot(container);
  flushSync(() =>
    root!.render(
      <QueryClientProvider client={queryClient!}>
        <I18nextProvider i18n={i18n}>
          <HostRelayPage serverId="srv_local" />
        </I18nextProvider>
      </QueryClientProvider>,
    ),
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mocks.config = makeConfig([
    makeEndpoint(),
    makeEndpoint({
      id: "relay_official",
      label: "Official relay",
      address: "app.byspace.cc.cd:443",
      enabled: false,
    }),
    makeEndpoint({
      id: "relay_work",
      label: "Work",
      address: "relay-work.example.com:8080",
      useTls: false,
    }),
  ]);
  mocks.relayStatuses = [
    statusFor(makeEndpoint()),
    statusFor(makeEndpoint({ id: "relay_official", enabled: false })),
    statusFor(
      makeEndpoint({
        id: "relay_work",
        label: "Work",
        address: "relay-work.example.com:8080",
        useTls: false,
      }),
      { status: "error", lastError: "connect ECONNREFUSED", connectedSince: null },
    ),
  ];
  mocks.offers = [offerFor(makeEndpoint())];
  mocks.permissions = ["daemon.manage", "access.manage"];
  mocks.activeEndpoint = "relay-home.example.com:443";
  mocks.confirmResult = true;
  mocks.patchConfig.mockReset();
  mocks.patchConfig.mockImplementation(async (patch: Record<string, unknown>) => {
    const current = mocks.config!;
    let next = current;
    if (Array.isArray(patch.relayEndpoints)) {
      next = { ...next, relayEndpoints: patch.relayEndpoints as RelayEndpoint[] };
    }
    const appPatch = patch.app as { baseUrl?: string } | undefined;
    if (appPatch && appPatch.baseUrl !== undefined) {
      next = { ...next, app: { baseUrl: appPatch.baseUrl } };
    }
    mocks.config = next;
    emitConfigChange();
    return next;
  });
  mocks.getDaemonStatus.mockReset();
  mocks.getDaemonStatus.mockImplementation(async () => {
    const known = new Map(
      (mocks.relayStatuses as Array<{ id: string }>).map((state) => [state.id, state]),
    );
    return {
      relayEndpoints: (mocks.config?.relayEndpoints ?? []).map((endpoint) => {
        const existing = known.get(endpoint.id);
        if (existing) return existing;
        return statusFor(endpoint, {
          status: endpoint.enabled ? "error" : "disabled",
          lastError: endpoint.enabled ? "connect ECONNREFUSED" : null,
          connectedSince: null,
        });
      }),
    };
  });
  mocks.getDaemonPairingOffer.mockReset();
  mocks.getDaemonPairingOffer.mockImplementation(async () => ({
    offers: mocks.offers,
  }));
  mocks.confirmDialog.mockReset();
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

it("shows endpoint rows with independent status, error and connected-since, and pairing links only for enabled endpoints", async () => {
  mount();
  await expect.element(page.getByTestId("relay-endpoint-row-relay_home")).toBeVisible();
  await expect
    .element(page.getByTestId("relay-endpoint-status-relay_home"))
    .toHaveTextContent("Connected");
  await expect
    .element(page.getByTestId("relay-endpoint-connected-since-relay_home"))
    .toHaveTextContent("Connected since");
  await expect
    .element(page.getByTestId("relay-endpoint-status-relay_work"))
    .toHaveTextContent("Error");
  await expect
    .element(page.getByTestId("relay-endpoint-last-error-relay_work"))
    .toHaveTextContent("connect ECONNREFUSED");
  await expect
    .element(page.getByTestId("relay-endpoint-status-relay_official"))
    .toHaveTextContent("Disabled");
  await expect
    .element(page.getByTestId("relay-endpoint-insecure-warning-relay_work"))
    .toBeVisible();
  await expect
    .element(page.getByTestId("relay-endpoint-insecure-warning-relay_home"))
    .not.toBeInTheDocument();

  await expect.element(page.getByTestId("host-relay-pairing-offer-relay_home")).toBeVisible();
  await expect
    .element(page.getByTestId("host-relay-pairing-offer-relay_home").getByRole("textbox"))
    .toHaveValue("https://app.example/#offer=relay_home");
  await expect
    .element(
      page
        .getByTestId("host-relay-pairing-offer-relay_home")
        .getByRole("img", { name: "Pairing QR code" }),
    )
    .toBeVisible();
  await expect
    .element(page.getByTestId("host-relay-pairing-offer-relay_official"))
    .not.toBeInTheDocument();
});

it("adds, edits, toggles, removes endpoints and validates invalid or duplicate addresses", async () => {
  mocks.activeEndpoint = null;
  mount();
  await expect.element(page.getByTestId("host-relay-endpoints-card")).toBeVisible();

  await page.getByTestId("relay-endpoint-edit-relay_home").click();
  await expect.element(page.getByTestId("relay-endpoint-form-sheet")).toBeVisible();
  await page.getByTestId("relay-endpoint-form-label").fill("Home VPS updated");
  await page.getByTestId("relay-endpoint-form-address").fill("wss://relay-home.example.com/ws");
  await page.getByTestId("relay-endpoint-form-save").click();
  await expect.poll(() => mocks.patchConfig.mock.calls.length).toBe(1);
  const edited = mocks.patchConfig.mock.calls[0]?.[0]?.relayEndpoints as RelayEndpoint[];
  expect(edited.find((endpoint) => endpoint.id === "relay_home")).toMatchObject({
    label: "Home VPS updated",
    address: "relay-home.example.com:443",
    useTls: true,
  });
  await expect.element(page.getByTestId("relay-endpoint-form-sheet")).not.toBeInTheDocument();

  await page.getByTestId("host-relay-add-endpoint").click();
  await page.getByTestId("relay-endpoint-form-label").fill("Bad");
  await page.getByTestId("relay-endpoint-form-address").fill("not a host");
  await page.getByTestId("relay-endpoint-form-save").click();
  await expect.element(page.getByText("Enter a host:port or ws(s):// address")).toBeVisible();
  expect(mocks.patchConfig).toHaveBeenCalledTimes(1);

  await page.getByTestId("relay-endpoint-form-address").fill("wss://RELAY-HOME.example.com");
  await page.getByTestId("relay-endpoint-form-save").click();
  await expect.element(page.getByText("This relay endpoint already exists")).toBeVisible();
  expect(mocks.patchConfig).toHaveBeenCalledTimes(1);

  await page.getByTestId("relay-endpoint-form-address").fill("ws://relay-new.example.com:8080");
  mocks.patchConfig.mockRejectedValueOnce(new Error("daemon rejected the save"));
  await page.getByTestId("relay-endpoint-form-save").click();
  await expect
    .element(page.getByTestId("relay-endpoint-form-error"))
    .toHaveTextContent("daemon rejected the save");
  await expect.element(page.getByTestId("relay-endpoint-form-sheet")).toBeVisible();

  await page.getByTestId("relay-endpoint-form-save").click();
  await expect.element(page.getByTestId("relay-endpoint-form-sheet")).not.toBeInTheDocument();
  const added = mocks.config!.relayEndpoints.find((endpoint) => endpoint.label === "Bad");
  expect(added).toMatchObject({
    address: "relay-new.example.com:8080",
    useTls: false,
    enabled: true,
  });
  await expect.element(page.getByTestId(`relay-endpoint-row-${added!.id}`)).toBeVisible();
  await expect
    .element(page.getByTestId(`relay-endpoint-status-${added!.id}`))
    .toHaveTextContent("Error");
  await expect
    .element(page.getByTestId(`relay-endpoint-last-error-${added!.id}`))
    .toHaveTextContent("connect ECONNREFUSED");

  const beforeToggle = mocks.patchConfig.mock.calls.length;
  await page.getByTestId("relay-endpoint-toggle-relay_work").click();
  await expect.poll(() => mocks.patchConfig.mock.calls.length).toBe(beforeToggle + 1);
  expect(
    (mocks.config!.relayEndpoints.find((endpoint) => endpoint.id === "relay_work") ?? {}).enabled,
  ).toBe(false);

  const beforeRemove = mocks.patchConfig.mock.calls.length;
  await page.getByTestId("relay-endpoint-remove-relay_work").click();
  await expect.poll(() => mocks.patchConfig.mock.calls.length).toBe(beforeRemove + 1);
  expect(mocks.confirmDialog).toHaveBeenCalled();
  expect(mocks.config!.relayEndpoints.some((endpoint) => endpoint.id === "relay_work")).toBe(false);
});

it("warns before editing, disabling or removing the endpoint carrying the current session, and still applies when confirmed", async () => {
  mount();
  await expect.element(page.getByTestId("relay-endpoint-row-relay_home")).toBeVisible();

  mocks.confirmResult = false;
  await page.getByTestId("relay-endpoint-edit-relay_home").click();
  await page.getByTestId("relay-endpoint-form-label").fill("Cancelled edit");
  await page.getByTestId("relay-endpoint-form-save").click();
  await expect.poll(() => mocks.confirmDialog.mock.calls.length).toBe(1);
  expect(mocks.confirmDialog.mock.calls[0]?.[0]).toMatchObject({
    title: "Relay endpoint in use",
  });
  const firstConfirm = mocks.confirmDialog.mock.calls[0]?.[0] as { message: string } | undefined;
  expect(firstConfirm?.message).toContain("Home VPS");
  expect(mocks.patchConfig).not.toHaveBeenCalled();
  await expect.element(page.getByTestId("relay-endpoint-form-sheet")).toBeVisible();
  await page
    .getByTestId("relay-endpoint-form-sheet")
    .getByRole("button", { name: "Cancel" })
    .click();

  mocks.confirmResult = true;
  await page.getByTestId("relay-endpoint-toggle-relay_home").click();
  await expect.poll(() => mocks.patchConfig.mock.calls.length).toBe(1);
  expect(mocks.confirmDialog.mock.calls.length).toBe(2);
  expect(
    mocks.config!.relayEndpoints.find((endpoint) => endpoint.id === "relay_home")?.enabled,
  ).toBe(false);

  await page.getByTestId("relay-endpoint-remove-relay_home").click();
  await expect.poll(() => mocks.patchConfig.mock.calls.length).toBe(2);
  expect(mocks.confirmDialog.mock.calls.length).toBe(3);
  expect(mocks.config!.relayEndpoints.some((endpoint) => endpoint.id === "relay_home")).toBe(false);
});

it("edits the independent Web base URL and pairing links use the new origin", async () => {
  mount();
  await expect
    .element(page.getByTestId("host-relay-web-base-url-input"))
    .toHaveValue("https://app.example");
  await expect.element(page.getByTestId("host-relay-pairing-offer-relay_home")).toBeVisible();
  await expect
    .element(page.getByTestId("host-relay-pairing-offer-relay_home").getByRole("textbox"))
    .toHaveValue("https://app.example/#offer=relay_home");

  mocks.getDaemonPairingOffer.mockImplementation(async () => ({
    offers: [offerFor(makeEndpoint(), mocks.config?.app?.baseUrl ?? "https://app.example")],
  }));

  await page.getByTestId("host-relay-web-base-url-input").fill("ftp://bad.example");
  await expect.element(page.getByText("Enter an http:// or https:// URL")).toBeVisible();
  await expect.element(page.getByTestId("host-relay-web-base-url-save")).toBeDisabled();
  expect(mocks.patchConfig).not.toHaveBeenCalled();

  await page.getByTestId("host-relay-web-base-url-input").fill("https://web.example.test/");
  await page.getByTestId("host-relay-web-base-url-save").click();
  await expect.poll(() => mocks.patchConfig.mock.calls.length).toBe(1);
  expect(mocks.patchConfig.mock.calls[0]?.[0]).toEqual({
    app: { baseUrl: "https://web.example.test" },
  });
  await expect.element(page.getByTestId("host-relay-web-base-url-saved")).toBeVisible();
  await expect
    .element(page.getByTestId("host-relay-pairing-offer-relay_home").getByRole("textbox"))
    .toHaveValue("https://web.example.test/#offer=relay_home");
});

it("gates endpoint management and pairing links by their existing permissions", async () => {
  mocks.permissions = ["access.manage"];
  mount();
  await expect.element(page.getByTestId("host-relay-manage-permission")).toBeVisible();
  await expect.element(page.getByTestId("relay-endpoint-edit-relay_home")).toBeDisabled();
  await expect.element(page.getByTestId("relay-endpoint-toggle-relay_home")).toBeDisabled();
  await expect.element(page.getByTestId("host-relay-web-base-url-input")).toBeDisabled();
  await expect.element(page.getByTestId("host-relay-pairing-offer-relay_home")).toBeVisible();

  if (root) flushSync(() => root!.unmount());
  root = undefined;
  container?.remove();
  container = undefined;
  queryClient?.clear();
  queryClient = undefined;
  mocks.permissions = ["daemon.manage"];
  mount();
  await expect.element(page.getByTestId("host-relay-pairing-permission")).toBeVisible();
  await expect.element(page.getByTestId("relay-endpoint-edit-relay_home")).toBeEnabled();
  await expect.element(page.getByTestId("host-relay-web-base-url-input")).toBeEnabled();
});

it("adds the official relay back when it was removed", async () => {
  mocks.activeEndpoint = null;
  mocks.config = makeConfig([makeEndpoint({ id: "relay_custom", label: "Custom" })]);
  mocks.relayStatuses = [statusFor(makeEndpoint({ id: "relay_custom", label: "Custom" }))];
  mocks.offers = [offerFor(makeEndpoint({ id: "relay_custom", label: "Custom" }))];
  mount();
  await expect.element(page.getByTestId("host-relay-add-official")).toBeVisible();
  await page.getByTestId("host-relay-add-official").click();
  await expect.poll(() => mocks.patchConfig.mock.calls.length).toBe(1);
  const endpoints = mocks.patchConfig.mock.calls[0]?.[0]?.relayEndpoints as RelayEndpoint[];
  expect(endpoints.some((endpoint) => endpoint.id === "relay_official")).toBe(true);
});
