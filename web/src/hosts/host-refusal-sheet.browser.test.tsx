import { useSyncExternalStore } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { DaemonHelloRejection } from "@/daemon/daemon-connection";
import type { HostRuntimeSnapshot } from "@/runtime/host-runtime";

const mocks = vi.hoisted(() => ({
  snapshots: new Map<string, HostRuntimeSnapshot | null>(),
  listeners: new Set<() => void>(),
  hosts: [] as Array<{ serverId: string; label: string }>,
  pendingConfirmation: null as unknown,
  submitHostPassword: vi.fn(),
  runProbeCycleNow: vi.fn(),
  push: vi.fn(),
  openExternalUrl: vi.fn(async () => {}),
}));

function emitSnapshots(): void {
  for (const listener of mocks.listeners) listener();
}

vi.mock("@/runtime/host-runtime", () => ({
  useHosts: () => mocks.hosts,
  useHostRuntimeSnapshot: (serverId: string) =>
    useSyncExternalStore(
      (onStoreChange) => {
        mocks.listeners.add(onStoreChange);
        return () => {
          mocks.listeners.delete(onStoreChange);
        };
      },
      () => mocks.snapshots.get(serverId) ?? null,
      () => mocks.snapshots.get(serverId) ?? null,
    ),
  useHostMutations: () => ({
    submitHostPassword: mocks.submitHostPassword,
  }),
  getHostRuntimeStore: () => ({
    subscribeHostConfirmation: () => () => {},
    getPendingHostConfirmation: () => mocks.pendingConfirmation,
    getSnapshot: (serverId: string) => mocks.snapshots.get(serverId) ?? null,
    runProbeCycleNow: mocks.runProbeCycleNow,
  }),
}));

vi.mock("@/platform/navigation", () => ({
  useRouter: () => ({ push: mocks.push }),
}));

vi.mock("@/platform/open-external-url", () => ({
  openExternalUrl: mocks.openExternalUrl,
}));

import { HostRefusalAlert } from "./host-refusal-alert";
import { HostRefusalSheetHost } from "./host-refusal-sheet";
import {
  openHostRefusalSheet,
  resetHostRefusalSheetState,
  useActiveRefusalHost,
  useHostRefusalSheetStore,
} from "./host-refusal-sheet-state";

function snapshot(
  serverId: string,
  overrides: Partial<HostRuntimeSnapshot> = {},
): HostRuntimeSnapshot {
  return {
    serverId,
    activeConnectionId: null,
    activeConnection: null,
    connectionStatus: "error",
    daemonConnection: null,
    lastError: null,
    helloRejection: null,
    helloRejectionEpisode: 0,
    lastOnlineAt: null,
    agentDirectoryStatus: "idle",
    agentDirectoryError: null,
    hasEverLoadedAgentDirectory: false,
    probeByConnectionId: new Map(),
    connectionGeneration: 0,
    connectionEpoch: 0,
    ...overrides,
  };
}

function setSnapshot(serverId: string, value: HostRuntimeSnapshot | null): void {
  flushSync(() => {
    mocks.snapshots.set(serverId, value);
    emitSnapshots();
  });
}

function Harness({ activeServerId }: { activeServerId: string | null }) {
  useActiveRefusalHost(activeServerId);
  return <HostRefusalSheetHost />;
}

const PASSWORD_REJECTION: DaemonHelloRejection = {
  reason: "password_required",
  accepts: ["password"],
};

let root: Root | undefined;
let container: HTMLDivElement | undefined;

function mount(element: React.ReactElement): void {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() => root!.render(<I18nextProvider i18n={i18n}>{element}</I18nextProvider>));
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  resetHostRefusalSheetState();
  mocks.snapshots.clear();
  mocks.listeners.clear();
  mocks.hosts.length = 0;
  mocks.pendingConfirmation = null;
  mocks.submitHostPassword.mockReset();
  mocks.runProbeCycleNow.mockReset();
  mocks.push.mockReset();
  mocks.openExternalUrl.mockReset();
});

afterEach(() => {
  if (root) {
    flushSync(() => root!.unmount());
    root = undefined;
  }
  container?.remove();
  container = undefined;
  document.body.replaceChildren();
  resetHostRefusalSheetState();
});

it("auto-opens only for the active host, scopes dismissal to the episode, and reopens manually", async () => {
  mocks.hosts.push({ serverId: "srv_active", label: "Laptop" });
  mocks.hosts.push({ serverId: "srv_bg", label: "Background" });
  mocks.snapshots.set(
    "srv_active",
    snapshot("srv_active", { helloRejection: PASSWORD_REJECTION, helloRejectionEpisode: 1 }),
  );
  mocks.snapshots.set(
    "srv_bg",
    snapshot("srv_bg", { helloRejection: PASSWORD_REJECTION, helloRejectionEpisode: 1 }),
  );
  mount(<Harness activeServerId="srv_active" />);

  const sheet = page.getByTestId("host-refusal-sheet");
  await expect.element(sheet).toBeVisible();
  expect(page.getByTestId("host-refusal-sheet-title").element().textContent).toBe(
    "Password required",
  );

  await page.getByTestId("host-refusal-sheet-dismiss").click();
  await expect.element(sheet).not.toBeInTheDocument();

  // The background host's refusal stays quiet while the active host is healthy.
  setSnapshot("srv_active", snapshot("srv_active", { connectionStatus: "online" }));
  expect(page.getByTestId("host-refusal-sheet").query()).toBeNull();

  // A new refusal episode re-opens automatically even though episode 1 was dismissed.
  setSnapshot(
    "srv_active",
    snapshot("srv_active", {
      helloRejection: { reason: "incorrect_password", accepts: ["password"] },
      helloRejectionEpisode: 2,
    }),
  );
  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  expect(page.getByTestId("host-refusal-sheet-title").element().textContent).toBe(
    "Incorrect password",
  );

  await page.getByTestId("host-refusal-sheet-dismiss").click();
  await expect.element(page.getByTestId("host-refusal-sheet")).not.toBeInTheDocument();

  flushSync(() => openHostRefusalSheet("srv_active"));
  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  expect(page.getByTestId("host-refusal-sheet-title").element().textContent).toBe(
    "Incorrect password",
  );
});

it("shows a wrong-password error inline and closes after the right password connects", async () => {
  mocks.hosts.push({ serverId: "srv_active", label: "Laptop" });
  setSnapshot(
    "srv_active",
    snapshot("srv_active", { helloRejection: PASSWORD_REJECTION, helloRejectionEpisode: 1 }),
  );
  mocks.submitHostPassword.mockImplementation(async (_serverId: string, password: string) => {
    if (password === "right-password") {
      setSnapshot("srv_active", snapshot("srv_active", { connectionStatus: "online" }));
      return { status: "online" };
    }
    return {
      status: "rejected",
      rejection: { reason: "incorrect_password", accepts: ["password"] },
    };
  });
  mount(<Harness activeServerId="srv_active" />);

  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  await page.getByTestId("host-refusal-password-input").fill("wrong-password");
  await page.getByTestId("host-refusal-primary").click();
  await expect
    .element(page.getByTestId("host-refusal-error"))
    .toHaveTextContent("Incorrect password");
  expect(mocks.submitHostPassword).toHaveBeenLastCalledWith("srv_active", "wrong-password");

  await page.getByTestId("host-refusal-password-input").fill("right-password");
  await page.getByTestId("host-refusal-primary").click();
  await expect.element(page.getByTestId("host-refusal-sheet")).not.toBeInTheDocument();
  expect(mocks.submitHostPassword).toHaveBeenLastCalledWith("srv_active", "right-password");
});

it("leads invite refusals with pairing actions and switches to the password form only when asked", async () => {
  mocks.hosts.push({ serverId: "srv_active", label: "Laptop" });
  setSnapshot(
    "srv_active",
    snapshot("srv_active", {
      helloRejection: { reason: "auth_required", accepts: ["invite", "password"] },
      helloRejectionEpisode: 1,
    }),
  );
  mount(<Harness activeServerId="srv_active" />);

  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  expect(page.getByTestId("host-refusal-sheet-title").element().textContent).toBe(
    "Invite required",
  );
  expect(page.getByTestId("host-refusal-sheet-primary-action").element().textContent).toBe(
    "Paste invite link",
  );
  expect(page.getByTestId("host-refusal-password-input").query()).toBeNull();

  await page.getByTestId("host-refusal-sheet-secondary-enter_password").click();
  expect(page.getByTestId("host-refusal-sheet-title").element().textContent).toBe(
    "Password required",
  );
  await expect.element(page.getByTestId("host-refusal-password-input")).toBeVisible();
  expect(page.getByTestId("host-refusal-primary").element().textContent).toBe("Connect");
});

it("shows update guidance and routes to About for an incompatible host", async () => {
  mocks.hosts.push({ serverId: "srv_active", label: "Laptop" });
  setSnapshot(
    "srv_active",
    snapshot("srv_active", {
      helloRejection: { reason: "incompatible_protocol", accepts: [] },
      helloRejectionEpisode: 1,
    }),
  );
  mount(<Harness activeServerId="srv_active" />);

  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  expect(page.getByTestId("host-refusal-sheet-title").element().textContent).toBe(
    "Update BySpace to connect",
  );
  expect(page.getByTestId("host-refusal-sheet-primary-action").element().textContent).toBe(
    "Check for updates",
  );
  await page.getByTestId("host-refusal-sheet-primary-action").click();
  expect(mocks.push).toHaveBeenCalledWith("/settings/about");
});

it("keeps a failed retry open with an actionable error and leaves the refusal reason intact", async () => {
  mocks.hosts.push({ serverId: "srv_active", label: "Build Box" });
  const rejection: DaemonHelloRejection = {
    reason: "maintenance",
    accepts: [],
    message: "Back in 5m",
  };
  setSnapshot(
    "srv_active",
    snapshot("srv_active", { helloRejection: rejection, helloRejectionEpisode: 1 }),
  );
  mocks.runProbeCycleNow.mockImplementation(async (serverId: string) => {
    setSnapshot(
      serverId,
      snapshot(serverId, {
        connectionStatus: "offline",
        lastError: "Connection timed out",
        helloRejectionEpisode: 1,
      }),
    );
  });
  mount(<Harness activeServerId="srv_active" />);

  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  expect(page.getByTestId("host-refusal-sheet-title").element().textContent).toBe(
    "Connection refused by Build Box",
  );
  expect(page.getByTestId("host-refusal-sheet-host-message").element().textContent).toBe(
    "Message from Build Box: “Back in 5m”",
  );
  await page.getByTestId("host-refusal-sheet-primary-action").click();
  expect(mocks.runProbeCycleNow).toHaveBeenCalledWith("srv_active", { clearRefusals: true });
  await expect
    .element(page.getByTestId("host-refusal-sheet-error"))
    .toHaveTextContent("Connection timed out");
  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  expect(page.getByTestId("host-refusal-sheet-title").element().textContent).toBe(
    "Connection refused by Build Box",
  );
});

it("renders safe open_url actions, opens them externally, and keeps the sheet open for retry", async () => {
  mocks.hosts.push({ serverId: "srv_active", label: "Laptop" });
  setSnapshot(
    "srv_active",
    snapshot("srv_active", {
      helloRejection: {
        reason: "sso_required",
        accepts: [],
        message: "Sign in with SSO",
        action: { type: "open_url", url: "https://idp.example.com/login", label: "Open SSO" },
      },
      helloRejectionEpisode: 1,
    }),
  );
  mount(<Harness activeServerId="srv_active" />);

  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  expect(page.getByTestId("host-refusal-sheet-primary-action").element().textContent).toBe(
    "Open SSO",
  );
  expect(page.getByTestId("host-refusal-sheet-retry").element().textContent).toBe("Retry");
  await page.getByTestId("host-refusal-sheet-primary-action").click();
  expect(mocks.openExternalUrl).toHaveBeenCalledWith("https://idp.example.com/login");
  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
});

it("reopens a dismissed refusal on the password form from the host alert", async () => {
  const rejection: DaemonHelloRejection = {
    reason: "auth_required",
    accepts: ["invite", "password"],
  };
  mocks.hosts.push({ serverId: "srv_active", label: "Laptop" });
  setSnapshot(
    "srv_active",
    snapshot("srv_active", { helloRejection: rejection, helloRejectionEpisode: 1 }),
  );
  mount(
    <>
      <HostRefusalAlert
        serverId="srv_active"
        hostName="Laptop"
        rejection={rejection}
        testID="host-connection-error"
      />
      <Harness activeServerId="srv_active" />
    </>,
  );

  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  await page.getByTestId("host-refusal-sheet-dismiss").click();
  await expect.element(page.getByTestId("host-refusal-sheet")).not.toBeInTheDocument();

  await page.getByTestId("host-connection-error-secondary-enter_password").click();
  await expect.element(page.getByTestId("host-refusal-sheet")).toBeVisible();
  expect(page.getByTestId("host-refusal-sheet-title").element().textContent).toBe(
    "Password required",
  );
  await expect.element(page.getByTestId("host-refusal-password-input")).toBeVisible();
  expect(useHostRefusalSheetStore.getState().manualOpen?.serverId).toBe("srv_active");
});
