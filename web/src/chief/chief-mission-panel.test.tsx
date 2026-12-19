/**
 * @vitest-environment jsdom
 */
import React, { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  useChiefStore,
  type ChiefDaemonConnection,
  type ChiefStatusPayload,
} from "@/chief/chief-store";
import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import { ChiefMissionPanel } from "./chief-mission-panel";

const { runtimeState, navigateMock, providerSnapshotState } = vi.hoisted(() => ({
  runtimeState: {
    connection: null as ChiefDaemonConnection | null,
    isConnected: true,
  },
  navigateMock: vi.fn(),
  providerSnapshotState: {
    entries: undefined as ProviderSnapshotEntry[] | undefined,
    isLoading: false,
  },
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, values?: Record<string, string | number>) => {
      const table: Record<string, string> = {
        "chief.statusBar.defaultModel": "Default model",
        "chief.statusBar.telegramConnected": "Telegram connected",
        "chief.statusBar.telegramDisconnected": "Telegram disconnected",
        "chief.statusBar.cronCount": "{{count}} cron",
        "chief.actions.triggerHeartbeat": "Heartbeat",
        "chief.actions.triggerDream": "Dream",
        "chief.actions.syncContext": "Sync context",
        "chief.actions.refresh": "Refresh",
        "chief.actions.openSettings": "Settings",
        "chief.errors.triggerFailed": "Chief action failed",
        "chief.errors.unknownError": "Unknown error",
      };
      let text = table[key] ?? key;
      for (const [k, v] of Object.entries(values ?? {})) {
        text = text.replaceAll(`{{${k}}}`, String(v));
      }
      return text;
    },
  }),
}));

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigateMock,
}));

vi.mock("@/i18n/i18next", () => ({
  i18n: { t: (key: string) => key },
}));

vi.mock("@/hooks/use-providers-snapshot", () => ({
  useProvidersSnapshot: () => providerSnapshotState,
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: () => runtimeState.connection,
  useHostRuntimeIsConnected: () => runtimeState.isConnected,
}));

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
        cronExpr: "0 12 * * *",
        runAt: null,
        prompt: "noon",
        description: "noon",
        enabled: true,
        mute: false,
        createdAt: "2026-01-01T00:00:00Z",
        lastRun: null,
        lastError: null,
      },
      {
        id: "c3",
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

describe("ChiefMissionPanel", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    useChiefStore.getState().clearAll();
    navigateMock.mockReset();
    providerSnapshotState.entries = undefined;
    providerSnapshotState.isLoading = false;
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => {
      root.unmount();
    });
    container.remove();
  });

  it("resolves the model badge label from the provider snapshot like the composer", async () => {
    providerSnapshotState.entries = [
      {
        provider: "pi",
        label: "Pi",
        status: "ready",
        enabled: true,
        models: [
          {
            provider: "pi",
            id: "bytetrueapi/deepseek/deepseek-flash",
            label: "DeepSeek V4.1 Flash",
            isDefault: true,
            isSelectable: true,
            thinkingOptions: [
              { id: "low", label: "Low" },
              { id: "medium", label: "Medium" },
            ],
          },
        ],
      },
    ];
    const status = makeStatus({ provider: "pi", model: null, thinkingOptionId: "medium" });
    runtimeState.connection = {
      getChiefStatus: vi.fn(async () => ({ requestId: "r1", status, error: null })),
      triggerChief: vi.fn(),
      on: vi.fn(() => () => {}),
    };

    await act(async () => {
      root.render(<ChiefMissionPanel serverId="srv-1" agentId="agt-main" />);
    });

    const panel = container.querySelector('[data-testid="chief-status-panel"]');
    expect(panel?.textContent).toContain("PI · DeepSeek V4.1 Flash (Medium)");
    expect(panel?.textContent).not.toContain("Default model");
  });

  it("renders Chief status bar and triggers actions", async () => {
    const status = makeStatus();
    const triggerChief = vi.fn(async () => ({
      requestId: "r2",
      accepted: true,
      status,
      error: null,
    }));
    runtimeState.connection = {
      getChiefStatus: vi.fn(async () => ({
        requestId: "r1",
        status,
        error: null,
      })),
      triggerChief,
      on: vi.fn(() => () => {}),
    };

    await act(async () => {
      root.render(<ChiefMissionPanel serverId="srv-1" agentId="agt-main" />);
    });

    const panel = container.querySelector('[data-testid="chief-status-panel"]');
    expect(panel).not.toBeNull();
    expect(panel?.textContent).toContain("PI");
    expect(panel?.textContent).toContain("claude-sonnet-4-5");
    expect(panel?.textContent).toContain("@bychief_bot");
    expect(panel?.textContent).toContain("3 cron");

    const hbBtn = container.querySelector(
      '[data-testid="chief-trigger-heartbeat"]',
    ) as HTMLButtonElement | null;
    expect(hbBtn).not.toBeNull();
    await act(async () => {
      hbBtn?.click();
    });
    expect(triggerChief).toHaveBeenCalledWith({ action: "heartbeat" });
  });
});
