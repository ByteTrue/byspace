/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import type { TFunction } from "i18next";
import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DaemonClient } from "@/client/daemon-client";
import { useChiefStore } from "@/chief/chief-store";
import { mountServerDataPushRouter } from "@/data/push-router";
import type {
  ChiefConfig,
  ChiefRuntimeStatus,
  MutableDaemonConfig,
  MutableDaemonConfigPatch,
} from "@/protocol/messages";
import { getHostRuntimeStore, type HostRuntimeSnapshot } from "@/runtime/host-runtime";
import {
  buildChiefMemoryDraft,
  buildChiefMemoryPatch,
  ChiefMemorySection,
  validateChiefMemoryDraft,
} from "./chief-memory-section";

const SERVER_ID = "srv-1";

const tStub = ((key: string) => key) as unknown as TFunction;

vi.mock("react-i18next", () => ({
  // Imported transitively by the runtime modules below, which initialise i18next on import.
  initReactI18next: { type: "3rdParty", init: () => undefined },
  useTranslation: () => ({
    t: (key: string, options?: { zone?: string }) =>
      options?.zone ? `${key} ${options.zone}` : key,
  }),
}));

vi.mock("@/components/settings/headings/settings-section", () => ({
  SettingsSection: ({
    title,
    children,
    testID,
  }: {
    title: string;
    children: React.ReactNode;
    testID?: string;
  }) => (
    <section data-testid={testID}>
      <h2>{title}</h2>
      {children}
    </section>
  ),
}));

type FakeWebSocketHandler = (...args: unknown[]) => void;

/** The socket the real DaemonClient talks through; the fake daemon answers on the other end. */
class FakeWebSocket {
  static instances: FakeWebSocket[] = [];
  static onSend: ((data: string) => void) | null = null;

  readyState = 1;
  sent: string[] = [];
  onopen: FakeWebSocketHandler | null = null;
  onmessage: FakeWebSocketHandler | null = null;
  onclose: FakeWebSocketHandler | null = null;
  onerror: FakeWebSocketHandler | null = null;

  constructor(
    readonly url: string,
    readonly protocols?: string | string[],
  ) {
    FakeWebSocket.instances.push(this);
  }

  send(data: string): void {
    this.sent.push(data);
    FakeWebSocket.onSend?.(data);
  }

  close(): void {
    this.readyState = 3;
  }

  open(): void {
    this.onopen?.();
  }

  message(data: string): void {
    this.onmessage?.({ data });
  }
}

interface DaemonRequest {
  type: string;
  requestId: string;
  config?: MutableDaemonConfigPatch;
}

function sessionFrame(message: object): string {
  return JSON.stringify({ type: "session", message });
}

/**
 * A daemon that answers the three RPCs this card uses, the way the real one does: a refused write
 * comes back as set_daemon_config_response carrying the unchanged config plus the reason.
 */
class FakeDaemon {
  readonly requests: DaemonRequest[] = [];
  /** The config the daemon holds; null leaves get_daemon_config unanswered. */
  config: MutableDaemonConfig | null = null;
  /** An rpc_error answer to get_daemon_config, for a config the app cannot read. */
  configError: string | null = null;
  /** The reason the daemon refuses a write; null accepts it. */
  refusal: string | null = null;
  /** The status Chief reports; null with no error leaves chief.get_status unanswered. */
  chiefStatus: ChiefRuntimeStatus | null = null;
  chiefStatusError: string | null = null;

  constructor(private readonly ws: FakeWebSocket) {}

  handleFrame(data: string): void {
    const frame: unknown = JSON.parse(data);
    if (typeof frame !== "object" || frame === null) {
      return;
    }
    const message = (frame as { message?: unknown }).message;
    if (typeof message !== "object" || message === null) {
      return;
    }
    const request = message as DaemonRequest;
    if (typeof request.type !== "string" || typeof request.requestId !== "string") {
      return;
    }
    this.requests.push(request);
    const response = this.respondTo(request);
    if (response) {
      queueMicrotask(() => {
        this.ws.message(sessionFrame(response));
      });
    }
  }

  private respondTo(request: DaemonRequest): object | null {
    if (request.type === "get_daemon_config_request") {
      if (this.configError) {
        return {
          type: "rpc_error",
          payload: { requestId: request.requestId, error: this.configError },
        };
      }
      return this.config
        ? {
            type: "get_daemon_config_response",
            payload: { requestId: request.requestId, config: this.config },
          }
        : null;
    }
    if (request.type === "set_daemon_config_request") {
      if (this.refusal) {
        return {
          type: "set_daemon_config_response",
          payload: {
            requestId: request.requestId,
            config: this.config,
            error: this.refusal,
          },
        };
      }
      const current = this.config ?? daemonConfig();
      // The fake merges like the daemon does; a patch may carry nulls the stored shape does not.
      const chief = { ...current.chief, ...request.config?.chief } as ChiefConfig;
      const next: MutableDaemonConfig = { ...current, chief };
      this.config = next;
      return {
        type: "set_daemon_config_response",
        payload: { requestId: request.requestId, config: next },
      };
    }
    if (request.type === "chief.get_status.request") {
      if (!this.chiefStatus && !this.chiefStatusError) {
        return null;
      }
      return {
        type: "chief.get_status.response",
        payload: {
          requestId: request.requestId,
          status: this.chiefStatus,
          error: this.chiefStatusError,
        },
      };
    }
    return null;
  }
}

function chiefConfig(overrides: Partial<ChiefConfig>): ChiefConfig {
  return { provider: "pi", ...overrides };
}

function daemonConfig(chief?: ChiefConfig): MutableDaemonConfig {
  return {
    providers: {},
    metadataGeneration: { providers: [] },
    autoArchiveAfterMerge: false,
    appendSystemPrompt: "",
    ...(chief ? { chief } : {}),
  };
}

function chiefStatus(timezone: string, timezoneMode: "auto" | "manual"): ChiefRuntimeStatus {
  return {
    workspaceDir: "/workspace",
    mainAgentId: null,
    provider: "pi",
    model: null,
    thinkingOptionId: null,
    modeId: null,
    timezone,
    timezoneMode,
    telegram: { configured: false, connected: false },
    heartbeatEnabled: true,
    heartbeatIntervalMins: 30,
    dreamEnabled: true,
    dreamIntervalHours: 2,
    pendingJournalEntries: 0,
    cronJobs: [],
  };
}

const PERSISTED_CHIEF = chiefConfig({
  sessionTtlMinutes: 45,
  timezone: "Asia/Shanghai",
  timezoneMode: "manual",
  dream: {
    enabled: true,
    intervalHours: 2,
    minEntries: 1,
    cron: "0 3 * * *",
    modelOverride: "anthropic/claude-opus-4-6",
  },
});

/** Points the host runtime hooks at a connected client, or at no connection at all. */
function seedHostRuntime(client: DaemonClient | null): void {
  const store = getHostRuntimeStore() as unknown as {
    controllers: Map<
      string,
      { getSnapshot: () => HostRuntimeSnapshot; getClient: () => DaemonClient | null }
    >;
  };
  if (!client) {
    store.controllers.delete(SERVER_ID);
    return;
  }
  const snapshot: HostRuntimeSnapshot = {
    serverId: SERVER_ID,
    activeConnectionId: "conn-1",
    activeConnection: {
      type: "directTcp",
      endpoint: "ws://daemon.test",
      display: "ws://daemon.test",
    },
    connectionStatus: "online",
    client,
    lastError: null,
    lastOnlineAt: null,
    agentDirectoryStatus: "ready",
    agentDirectoryError: null,
    hasEverLoadedAgentDirectory: true,
    probeByConnectionId: new Map(),
    clientGeneration: 1,
    connectionEpoch: 1,
  };
  store.controllers.set(SERVER_ID, {
    getSnapshot: () => snapshot,
    getClient: () => client,
  });
}

interface Harness {
  client: DaemonClient;
  daemon: FakeDaemon;
  ws: FakeWebSocket;
  queryClient: QueryClient;
}

async function setup(
  options: {
    config?: MutableDaemonConfig;
    configError?: string | null;
    status?: ChiefRuntimeStatus | null;
    statusError?: string | null;
    refusal?: string | null;
    connected?: boolean;
  } = {},
): Promise<Harness> {
  vi.stubGlobal("WebSocket", FakeWebSocket);
  const client = new DaemonClient({
    url: "ws://daemon.test",
    clientId: "chief-memory-test",
    reconnect: { enabled: false },
  });
  const connectPromise = client.connect();
  const ws = FakeWebSocket.instances.at(-1);
  if (!ws) {
    throw new Error("The client opened no socket");
  }
  const daemon = new FakeDaemon(ws);
  daemon.config = options.config ?? null;
  daemon.configError = options.configError ?? null;
  daemon.chiefStatus = options.status ?? null;
  daemon.chiefStatusError = options.statusError ?? null;
  daemon.refusal = options.refusal ?? null;
  FakeWebSocket.onSend = (data) => daemon.handleFrame(data);

  ws.open();
  expect(JSON.parse(ws.sent.at(-1) ?? "{}").type).toBe("hello");
  ws.message(
    sessionFrame({
      type: "status",
      payload: { status: "server_info", serverId: SERVER_ID, hostname: null, version: null },
    }),
  );
  await connectPromise;

  seedHostRuntime(options.connected === false ? null : client);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return { client, daemon, ws, queryClient };
}

function renderCard(harness: Harness): void {
  render(
    <QueryClientProvider client={harness.queryClient}>
      <ChiefMemorySection serverId={SERVER_ID} />
    </QueryClientProvider>,
  );
}

describe("chief memory helpers", () => {
  it("reads the idle window the daemon would use, including the alias and the default", () => {
    expect(buildChiefMemoryDraft(undefined)).toEqual({
      idleWindowMinutes: "15",
      timezone: "",
      timezoneMode: "auto",
      dreamCron: "",
      dreamModelOverride: "",
    });
    expect(buildChiefMemoryDraft(chiefConfig({ sessionTtlMinutes: 0 })).idleWindowMinutes).toBe(
      "0",
    );
    expect(
      buildChiefMemoryDraft(chiefConfig({ idleCompactAfterMinutes: 30 })).idleWindowMinutes,
    ).toBe("30");
    // The canonical key wins over the alias, the way the daemon reads it.
    expect(
      buildChiefMemoryDraft(chiefConfig({ sessionTtlMinutes: 5, idleCompactAfterMinutes: 30 }))
        .idleWindowMinutes,
    ).toBe("5");
  });

  it("infers manual for a zone pinned without a mode, the way the daemon does", () => {
    expect(buildChiefMemoryDraft(chiefConfig({ timezone: "Europe/Berlin" })).timezoneMode).toBe(
      "manual",
    );
    expect(
      buildChiefMemoryDraft(chiefConfig({ timezone: "Europe/Berlin", timezoneMode: "auto" }))
        .timezoneMode,
    ).toBe("auto");
    expect(buildChiefMemoryDraft(chiefConfig({ timezoneMode: "manual" })).timezoneMode).toBe(
      "manual",
    );
  });

  it("falls back to the mode Chief schedules in when the stored mode is not one it honours", () => {
    // A hand-edited mode the daemon refuses: it reports the mode it actually runs in.
    expect(buildChiefMemoryDraft(chiefConfig({ timezoneMode: "utc" }), "manual").timezoneMode).toBe(
      "manual",
    );
    expect(buildChiefMemoryDraft(chiefConfig({ timezoneMode: "utc" }), "auto").timezoneMode).toBe(
      "auto",
    );
    // A mode the daemon honours is the stored one.
    expect(
      buildChiefMemoryDraft(
        chiefConfig({ timezoneMode: "auto", timezone: "Europe/Berlin" }),
        "manual",
      ).timezoneMode,
    ).toBe("auto");
  });

  it("patches the canonical idle window key and drops the pin in auto mode", () => {
    expect(
      buildChiefMemoryPatch({
        idleWindowMinutes: " 30 ",
        timezone: "Asia/Shanghai",
        timezoneMode: "auto",
        dreamCron: " 0 3 * * * ",
        dreamModelOverride: " anthropic/claude-opus-4-6 ",
      }),
    ).toEqual({
      sessionTtlMinutes: 30,
      timezone: "",
      timezoneMode: "auto",
      dream: { cron: "0 3 * * *", modelOverride: "anthropic/claude-opus-4-6" },
    });

    expect(
      buildChiefMemoryPatch({
        idleWindowMinutes: "0",
        timezone: " Asia/Shanghai ",
        timezoneMode: "manual",
        dreamCron: "",
        dreamModelOverride: "",
      }),
    ).toEqual({
      sessionTtlMinutes: 0,
      timezone: "Asia/Shanghai",
      timezoneMode: "manual",
      dream: { cron: "", modelOverride: "" },
    });
  });

  it("stops only text that is no number at all, leaving the daemon to judge the rest", () => {
    const draft = {
      idleWindowMinutes: "abc",
      timezone: "",
      timezoneMode: "auto",
      dreamCron: "",
      dreamModelOverride: "",
    };
    expect(buildChiefMemoryPatch(draft)).toBeNull();
    expect(validateChiefMemoryDraft(draft, tStub).idleWindowError).toBe(
      "settings.host.chiefMemory.errors.invalidIdleWindow",
    );
    expect(
      validateChiefMemoryDraft({ ...draft, idleWindowMinutes: "" }, tStub).idleWindowError,
    ).toBe("settings.host.chiefMemory.errors.requiredIdleWindow");
    // Negative and fractional windows reach the daemon, which rejects them with its own message.
    expect(validateChiefMemoryDraft({ ...draft, idleWindowMinutes: "-5" }, tStub).hasErrors).toBe(
      false,
    );
    expect(validateChiefMemoryDraft({ ...draft, idleWindowMinutes: "1.5" }, tStub).hasErrors).toBe(
      false,
    );
  });

  it("requires a zone in manual mode, where an empty pin would silently become the host zone", () => {
    const draft = {
      idleWindowMinutes: "15",
      timezone: "  ",
      timezoneMode: "manual",
      dreamCron: "",
      dreamModelOverride: "",
    };
    expect(validateChiefMemoryDraft(draft, tStub)).toEqual({
      idleWindowError: null,
      timezoneError: "settings.host.chiefMemory.errors.requiredTimezone",
      hasErrors: true,
    });
    expect(validateChiefMemoryDraft({ ...draft, timezoneMode: "auto" }, tStub).hasErrors).toBe(
      false,
    );
  });
});

describe("ChiefMemorySection component", () => {
  const byTestId = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);
  const input = (id: string) => byTestId(id) as HTMLInputElement;
  const change = (id: string, value: string) => fireEvent.change(input(id), { target: { value } });
  const selectMode = (mode: "auto" | "manual") => {
    const trigger = byTestId(`chief-memory-timezone-mode-${mode}`) as HTMLElement;
    fireEvent.mouseDown(trigger, { button: 0 });
    fireEvent.click(trigger);
  };
  // React Query notifies observers on a macrotask, so a microtask turn would read a stale DOM.
  const flush = async () => {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  };
  const save = async () => {
    await act(async () => {
      fireEvent.click(byTestId("chief-memory-save") as HTMLElement);
    });
    await flush();
  };
  const patchRequests = (daemon: FakeDaemon) =>
    daemon.requests.filter((request) => request.type === "set_daemon_config_request");
  const statusRequests = (daemon: FakeDaemon) =>
    daemon.requests.filter((request) => request.type === "chief.get_status.request");

  let harness: Harness | null = null;

  beforeEach(() => {
    FakeWebSocket.instances.length = 0;
    FakeWebSocket.onSend = null;
    useChiefStore.getState().clearAll();
  });

  afterEach(async () => {
    cleanup();
    vi.unstubAllGlobals();
    useChiefStore.getState().clearAll();
    seedHostRuntime(null);
    await harness?.client.close();
    harness = null;
  });

  const renderLoadedCard = async (options: Parameters<typeof setup>[0] = {}) => {
    const loaded = await setup({
      config: daemonConfig(PERSISTED_CHIEF),
      status: chiefStatus("Asia/Shanghai", "manual"),
      ...options,
    });
    harness = loaded;
    renderCard(loaded);
    await waitFor(() => {
      expect(byTestId("chief-memory-card")).not.toBeNull();
    });
    return loaded;
  };

  it("renders the persisted values and the zone Chief schedules in", async () => {
    await renderLoadedCard();

    expect(byTestId("chief-memory-section")).not.toBeNull();
    expect(input("chief-memory-idle-window-input").value).toBe("45");
    expect(input("chief-memory-timezone-input").value).toBe("Asia/Shanghai");
    expect(input("chief-memory-dream-cron-input").value).toBe("0 3 * * *");
    expect(input("chief-memory-dream-model-override-input").value).toBe(
      "anthropic/claude-opus-4-6",
    );
    expect(byTestId("chief-memory-timezone-mode-manual")?.getAttribute("aria-selected")).toBe(
      "true",
    );
    expect(byTestId("chief-memory-effective-timezone")?.textContent).toBe(
      "settings.host.chiefMemory.timezone.effective Asia/Shanghai",
    );
    expect(byTestId("chief-memory-save-error")).toBeNull();
  });

  it("labels the mode tabs and associates each error with its field", async () => {
    await renderLoadedCard();

    expect(
      byTestId("chief-memory-timezone-mode-tabs")?.querySelector("[role='tablist']"),
    ).not.toBeNull();
    expect(document.querySelector("[role='tablist']")?.getAttribute("aria-label")).toBe(
      "settings.host.chiefMemory.timezoneMode.title",
    );

    change("chief-memory-idle-window-input", "");
    const error = byTestId("chief-memory-idle-window-error");
    expect(error?.getAttribute("role")).toBe("alert");
    expect(input("chief-memory-idle-window-input").getAttribute("aria-invalid")).toBe("true");
    expect(input("chief-memory-idle-window-input").getAttribute("aria-describedby")).toBe(
      error?.id,
    );
  });

  it("edits the idle window and saves it under the canonical key", async () => {
    const { daemon } = await renderLoadedCard();

    change("chief-memory-idle-window-input", "30");
    await save();

    expect(patchRequests(daemon)).toHaveLength(1);
    expect(patchRequests(daemon)[0]?.config).toEqual({
      chief: {
        sessionTtlMinutes: 30,
        timezone: "Asia/Shanghai",
        timezoneMode: "manual",
        dream: { cron: "0 3 * * *", modelOverride: "anthropic/claude-opus-4-6" },
      },
    });
    expect(byTestId("chief-memory-save-error")).toBeNull();
    // Saving refreshes what Chief reports.
    expect(statusRequests(daemon).length).toBeGreaterThan(1);
  });

  it("edits the timezone in manual mode and saves it", async () => {
    const { daemon } = await renderLoadedCard();

    change("chief-memory-timezone-input", " Europe/Berlin ");
    await save();

    expect(patchRequests(daemon)[0]?.config?.chief).toMatchObject({
      timezone: "Europe/Berlin",
      timezoneMode: "manual",
    });
  });

  it("disables the timezone field in auto mode and states the zone Chief schedules in once", async () => {
    await renderLoadedCard({
      config: daemonConfig(chiefConfig({ sessionTtlMinutes: 45 })),
      status: chiefStatus("Asia/Singapore", "auto"),
    });

    expect(byTestId("chief-memory-timezone-mode-auto")?.getAttribute("aria-selected")).toBe("true");
    expect(input("chief-memory-timezone-input").disabled).toBe(true);
    // The detected zone is stated once, in the helper line, never as an input value too.
    expect(input("chief-memory-timezone-input").value).toBe("");
    expect(byTestId("chief-memory-effective-timezone")?.textContent).toBe(
      "settings.host.chiefMemory.timezone.effective Asia/Singapore",
    );
  });

  it("enables the timezone field and pins it when the mode switches to manual", async () => {
    const { daemon } = await renderLoadedCard({
      config: daemonConfig(chiefConfig({ sessionTtlMinutes: 45 })),
      status: chiefStatus("Asia/Singapore", "auto"),
    });

    selectMode("manual");
    change("chief-memory-timezone-input", "Europe/Berlin");
    await save();

    expect(input("chief-memory-timezone-input").disabled).toBe(false);
    expect(patchRequests(daemon)[0]?.config).toEqual({
      chief: {
        sessionTtlMinutes: 45,
        timezone: "Europe/Berlin",
        timezoneMode: "manual",
        dream: { cron: "", modelOverride: "" },
      },
    });
  });

  it("drops the pin when the mode switches back to auto", async () => {
    const { daemon } = await renderLoadedCard();

    selectMode("auto");
    await save();

    expect(patchRequests(daemon)[0]?.config).toEqual({
      chief: {
        sessionTtlMinutes: 45,
        timezone: "",
        timezoneMode: "auto",
        dream: { cron: "0 3 * * *", modelOverride: "anthropic/claude-opus-4-6" },
      },
    });
  });

  it("edits Dream's cron and saves it", async () => {
    const { daemon } = await renderLoadedCard();

    change("chief-memory-dream-cron-input", "30 2 * * 1");
    await save();

    expect(patchRequests(daemon)[0]?.config?.chief).toMatchObject({
      dream: { cron: "30 2 * * 1", modelOverride: "anthropic/claude-opus-4-6" },
    });
  });

  it("edits Dream's model override and saves it", async () => {
    const { daemon } = await renderLoadedCard();

    change("chief-memory-dream-model-override-input", "openai/gpt-5");
    await save();

    expect(patchRequests(daemon)[0]?.config?.chief).toMatchObject({
      dream: { cron: "0 3 * * *", modelOverride: "openai/gpt-5" },
    });
  });

  it("says the idle window is required and blocks the save when it is empty", async () => {
    const { daemon } = await renderLoadedCard();

    change("chief-memory-idle-window-input", "");
    await save();

    expect(byTestId("chief-memory-idle-window-error")?.textContent).toBe(
      "settings.host.chiefMemory.errors.requiredIdleWindow",
    );
    expect((byTestId("chief-memory-save") as HTMLButtonElement).disabled).toBe(true);
    expect(patchRequests(daemon)).toHaveLength(0);
  });

  it("refuses to save an empty zone in manual mode", async () => {
    const { daemon } = await renderLoadedCard({
      config: daemonConfig(chiefConfig({ sessionTtlMinutes: 45 })),
      status: chiefStatus("Asia/Singapore", "auto"),
    });

    selectMode("manual");
    await save();

    const error = byTestId("chief-memory-timezone-error");
    expect(error?.textContent).toBe("settings.host.chiefMemory.errors.requiredTimezone");
    expect(error?.getAttribute("role")).toBe("alert");
    expect(input("chief-memory-timezone-input").getAttribute("aria-invalid")).toBe("true");
    expect(input("chief-memory-timezone-input").getAttribute("aria-describedby")).toBe(error?.id);
    expect((byTestId("chief-memory-save") as HTMLButtonElement).disabled).toBe(true);
    expect(patchRequests(daemon)).toHaveLength(0);
  });

  it("surfaces the daemon's validation message when a rejected value is saved", async () => {
    const { daemon } = await renderLoadedCard({
      refusal: "chief.sessionTtlMinutes: must be a non-negative integer",
    });

    change("chief-memory-idle-window-input", "-5");
    await save();

    expect(patchRequests(daemon)[0]?.config?.chief).toMatchObject({ sessionTtlMinutes: -5 });
    const alert = byTestId("chief-memory-save-error");
    expect(alert?.getAttribute("role")).toBe("alert");
    expect(alert?.textContent).toContain("settings.host.chiefMemory.errors.saveTitle");
    expect(alert?.textContent).toContain("chief.sessionTtlMinutes: must be a non-negative integer");
    // The rejected draft stays on screen so the user can correct it, and the daemon still holds 45.
    expect(input("chief-memory-idle-window-input").value).toBe("-5");
    expect(daemon.config?.chief?.sessionTtlMinutes).toBe(45);
  });

  it("clears the save error on the next edit and resets the draft to the persisted values", async () => {
    await renderLoadedCard({ refusal: 'chief.timezone: unknown time zone "Mars/Olympus"' });

    change("chief-memory-timezone-input", "Mars/Olympus");
    await save();
    expect(byTestId("chief-memory-save-error")?.textContent).toContain(
      'chief.timezone: unknown time zone "Mars/Olympus"',
    );

    change("chief-memory-dream-cron-input", "0 4 * * *");
    expect(byTestId("chief-memory-save-error")).toBeNull();

    fireEvent.click(byTestId("chief-memory-reset") as HTMLElement);
    expect(input("chief-memory-timezone-input").value).toBe("Asia/Shanghai");
    expect(input("chief-memory-dream-cron-input").value).toBe("0 3 * * *");
    expect((byTestId("chief-memory-save") as HTMLButtonElement).disabled).toBe(true);
  });

  it("reports a save that cannot reach the daemon", async () => {
    const { daemon } = await renderLoadedCard();

    seedHostRuntime(null);
    await flush();
    change("chief-memory-idle-window-input", "30");
    await save();

    expect(patchRequests(daemon)).toHaveLength(0);
    expect(byTestId("chief-memory-save-error")?.textContent).toContain(
      "workspace.terminal.hostDisconnected",
    );
  });

  it("keeps an edit in progress when an unrelated config change arrives", async () => {
    const loaded = await renderLoadedCard();
    const unmountPushRouter = mountServerDataPushRouter({
      client: loaded.client,
      queryClient: loaded.queryClient,
      serverId: SERVER_ID,
    });

    change("chief-memory-idle-window-input", "30");
    act(() => {
      loaded.ws.message(
        sessionFrame({
          type: "status",
          payload: {
            status: "daemon_config_changed",
            config: { ...daemonConfig(PERSISTED_CHIEF), appendSystemPrompt: "unrelated change" },
          },
        }),
      );
    });
    await flush();

    expect(input("chief-memory-idle-window-input").value).toBe("30");
    expect((byTestId("chief-memory-save") as HTMLButtonElement).disabled).toBe(false);
    unmountPushRouter();
  });

  it("adopts the values this card owns when the daemon changes them", async () => {
    const loaded = await renderLoadedCard();
    const unmountPushRouter = mountServerDataPushRouter({
      client: loaded.client,
      queryClient: loaded.queryClient,
      serverId: SERVER_ID,
    });

    act(() => {
      loaded.ws.message(
        sessionFrame({
          type: "status",
          payload: {
            status: "daemon_config_changed",
            config: daemonConfig(chiefConfig({ sessionTtlMinutes: 60 })),
          },
        }),
      );
    });
    await flush();

    expect(input("chief-memory-idle-window-input").value).toBe("60");
    unmountPushRouter();
  });

  it("shows the mode Chief schedules in when the stored mode is one the daemon does not honour", async () => {
    await renderLoadedCard({
      config: daemonConfig(
        chiefConfig({ sessionTtlMinutes: 45, timezone: "Europe/Berlin", timezoneMode: "utc" }),
      ),
      status: chiefStatus("Europe/Berlin", "manual"),
    });

    expect(byTestId("chief-memory-timezone-mode-manual")?.getAttribute("aria-selected")).toBe(
      "true",
    );
    expect(byTestId("chief-memory-timezone-mode-auto")?.getAttribute("aria-selected")).toBe(
      "false",
    );
  });

  it("renders a loading state until the daemon config arrives", async () => {
    harness = await setup({ status: chiefStatus("Asia/Shanghai", "manual") });
    renderCard(harness);
    await flush();

    expect(byTestId("chief-memory-loading")).not.toBeNull();
    expect(byTestId("chief-memory-card")).toBeNull();
  });

  it("renders a loading state when the daemon config cannot be read", async () => {
    harness = await setup({
      configError: "daemon config is unavailable",
      status: chiefStatus("Asia/Shanghai", "manual"),
    });
    renderCard(harness);
    await flush();

    expect(byTestId("chief-memory-loading")).not.toBeNull();
    expect(byTestId("chief-memory-card")).toBeNull();
  });

  it("renders a loading state while no daemon connection is available", async () => {
    harness = await setup({ connected: false });
    renderCard(harness);
    await flush();

    expect(byTestId("chief-memory-loading")).not.toBeNull();
    expect(byTestId("chief-memory-card")).toBeNull();
    expect(harness.daemon.requests).toHaveLength(0);
  });

  it("shows the Chief status error instead of an empty card", async () => {
    harness = await setup({
      config: daemonConfig(PERSISTED_CHIEF),
      status: null,
      statusError: "Chief is not running",
    });
    renderCard(harness);
    await waitFor(() => {
      expect(byTestId("chief-memory-status-error")).not.toBeNull();
    });

    const alert = byTestId("chief-memory-status-error");
    expect(alert?.getAttribute("role")).toBe("alert");
    expect(alert?.textContent).toContain("settings.host.chiefMemory.errors.statusTitle");
    expect(alert?.textContent).toContain("Chief is not running");
    expect(byTestId("chief-memory-card")).toBeNull();
  });

  it("keeps the card and shows a status error that arrives with a status", async () => {
    const { daemon } = await renderLoadedCard();
    daemon.chiefStatusError = "Chief status is stale";

    change("chief-memory-idle-window-input", "30");
    await save();

    expect(byTestId("chief-memory-card")).not.toBeNull();
    expect(byTestId("chief-memory-status-error")?.textContent).toContain("Chief status is stale");
  });
});
