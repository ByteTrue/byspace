import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  refreshChiefStatus,
  retainChiefSubscription,
  useChiefStore,
  type ChiefDaemonConnection,
  type ChiefStatusPayload,
} from "./chief-store";

function makeStatus(overrides: Partial<ChiefStatusPayload> = {}): ChiefStatusPayload {
  return {
    workspaceDir: "/tmp/chief",
    mainAgentId: "agt-main",
    provider: "pi",
    model: "claude-sonnet-4-5",
    thinkingOptionId: "high",
    modeId: "yolo",
    timezone: "Asia/Singapore",
    timezoneMode: "auto",
    telegram: {
      configured: true,
      connected: true,
      botUsername: "bychief_bot",
      pairingUrl: "https://t.me/bychief_bot?start=pair_123",
      allowFrom: "111",
      defaultChatId: null,
      lastError: null,
    },
    heartbeatEnabled: true,
    heartbeatIntervalMins: 30,
    dreamEnabled: true,
    dreamIntervalHours: 6,
    pendingJournalEntries: 0,
    cronJobs: [
      {
        id: "c1",
        sessionKey: "main",
        cronExpr: "0 9 * * *",
        runAt: null,
        prompt: "ping",
        description: "daily",
        enabled: true,
        mute: false,
        createdAt: "2026-01-01T00:00:00Z",
        lastRun: null,
        lastError: null,
      },
      {
        id: "c2",
        sessionKey: "main",
        cronExpr: "0 18 * * *",
        runAt: null,
        prompt: "pong",
        description: "evening",
        enabled: true,
        mute: false,
        createdAt: "2026-01-01T00:00:00Z",
        lastRun: null,
        lastError: null,
      },
    ],
    ...overrides,
  };
}

describe("chief-store", () => {
  beforeEach(() => {
    useChiefStore.getState().clearAll();
  });

  it("refreshes status and stores it by serverId", async () => {
    const status = makeStatus();
    const connection: ChiefDaemonConnection = {
      getChiefStatus: vi.fn(async () => ({
        requestId: "r1",
        status,
        error: null,
      })),
      triggerChief: vi.fn(async () => ({
        requestId: "r2",
        accepted: true,
        status,
        error: null,
      })),
      on: vi.fn(() => () => {}),
    };

    const result = await refreshChiefStatus("srv-1", connection);
    expect(result).toEqual(status);
    const serverState = useChiefStore.getState().byServerId["srv-1"];
    expect(serverState?.status).toEqual(status);
    expect(serverState?.isLoading).toBe(false);
    expect(serverState?.error).toBeNull();
  });

  it("updates status when chief.status.update event arrives", () => {
    let listener:
      | ((event: { type: "chief.status.update"; payload: { status: ChiefStatusPayload } }) => void)
      | null = null;
    const unsubscribe = vi.fn();
    const connection: ChiefDaemonConnection = {
      getChiefStatus: vi.fn(async () => ({
        requestId: "r1",
        status: makeStatus(),
        error: null,
      })),
      triggerChief: vi.fn(),
      on: vi.fn((_type: unknown, handler?: unknown) => {
        listener = handler as typeof listener;
        return unsubscribe;
      }) as ChiefDaemonConnection["on"],
    };

    const release1 = retainChiefSubscription("srv-1", connection);
    const release2 = retainChiefSubscription("srv-1", connection);
    expect(connection.on).toHaveBeenCalledTimes(1);

    const updated = makeStatus({ pendingJournalEntries: 5 });
    const notify = listener as
      | ((event: { type: "chief.status.update"; payload: { status: ChiefStatusPayload } }) => void)
      | null;
    notify?.({ type: "chief.status.update", payload: { status: updated } });
    expect(useChiefStore.getState().byServerId["srv-1"]?.status?.pendingJournalEntries).toBe(5);

    release1();
    expect(unsubscribe).not.toHaveBeenCalled();
    release2();
    expect(unsubscribe).toHaveBeenCalledTimes(1);
  });
});
