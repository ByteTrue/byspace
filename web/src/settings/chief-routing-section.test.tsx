/**
 * @vitest-environment jsdom
 */
import React, { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { MutableDaemonConfig, MutableDaemonConfigPatch } from "@/protocol/messages";
import type { TFunction } from "i18next";
import {
  buildChiefConfigPatch,
  buildChiefSettingsDraft,
  ChiefRoutingSection,
  resolveChiefProviderOptions,
  validateChiefSettingsDraft,
} from "./chief-routing-section";

const { configState, patchConfigMock, chiefStatusState } = vi.hoisted(() => ({
  configState: {
    config: null as MutableDaemonConfig | null,
    isLoading: false,
  },
  patchConfigMock: vi.fn(
    async (_patch: MutableDaemonConfigPatch): Promise<MutableDaemonConfig | undefined> => undefined,
  ),
  chiefStatusState: {
    status: {
      workspaceDir: "/tmp/chief",
      mainAgentId: "agt-main",
      provider: "pi" as const,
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
        allowFrom: ["111"],
        defaultChatId: null,
        lastError: null,
      },
      heartbeatEnabled: true,
      heartbeatIntervalMins: 30,
      dreamEnabled: true,
      dreamIntervalHours: 6,
      pendingJournalEntries: 0,
      cronJobs: [],
    },
    isLoading: false,
    error: null,
    refresh: vi.fn(async () => null),
    trigger: vi.fn(async () => ({ requestId: "r1", accepted: true, status: null, error: null })),
  },
}));

const tStub = ((key: string) => key) as unknown as TFunction;

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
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

vi.mock("@/hooks/use-daemon-config", () => ({
  useDaemonConfig: () => ({
    config: configState.config,
    isLoading: configState.isLoading,
    patchConfig: patchConfigMock,
  }),
}));

vi.mock("@/hooks/use-providers-snapshot", () => ({
  useProvidersSnapshot: () => ({
    entries: [
      {
        provider: "pi",
        status: "ready",
        supportsChief: true,
        models: [
          {
            id: "claude-sonnet-4-5",
            label: "Claude Sonnet 4.5",
            isDefault: true,
            thinkingOptions: [{ id: "high", label: "High" }],
          },
        ],
        modes: [{ id: "yolo", label: "YOLO" }],
      },
      {
        provider: "opencode",
        status: "ready",
        supportsChief: true,
        models: [
          {
            id: "gpt-5",
            label: "GPT-5",
            isDefault: true,
          },
        ],
        modes: [{ id: "yolo", label: "YOLO" }],
      },
      {
        provider: "chief-alias",
        status: "ready",
        supportsChief: true,
        models: [],
      },
      {
        provider: "claude",
        status: "ready",
        supportsChief: false,
        models: [],
      },
    ],
  }),
}));

vi.mock("@/chief/use-chief-missions", () => ({
  useChiefStatus: () => chiefStatusState,
}));

describe("chief-routing-section helpers", () => {
  it("builds default draft and config patch", () => {
    const draft = buildChiefSettingsDraft(undefined);
    expect(draft.provider).toBe("pi");
    expect(draft.mode).toBe("yolo");
    expect(draft.heartbeatEnabled).toBe(true);
    expect(draft.heartbeatIntervalMins).toBe("30");
    expect(draft.dreamEnabled).toBe(true);
    expect(draft.dreamIntervalHours).toBe("6");

    const validation = validateChiefSettingsDraft(draft, tStub);
    expect(validation.hasErrors).toBe(false);

    const patch = buildChiefConfigPatch({
      ...draft,
      provider: "opencode",
      model: "gpt-5",
      thinking: "high",
      telegramEnabled: true,
      telegramToken: "123:abc",
      telegramAllowFrom: "111, 222",
    });
    expect(patch).toEqual({
      workspace: null,
      provider: "opencode",
      providerOptions: null,
      model: "gpt-5",
      thinkingOptionId: "high",
      modeId: "yolo",
      telegram: {
        enabled: true,
        token: "123:abc",
        allowFrom: "111, 222",
        groupReplyAll: false,
        showThinking: true,
        showTools: true,
      },
      heartbeat: {
        enabled: true,
        intervalMins: 30,
      },
      dream: {
        enabled: true,
        intervalHours: 6,
      },
    });
  });

  it("preserves custom workspace, derived providers, and provider options", () => {
    const draft = buildChiefSettingsDraft({
      workspace: "~/chief-custom",
      provider: "chief-opencode",
      providerOptions: { agent: "reviewer" },
    });
    expect(draft.workspace).toBe("~/chief-custom");
    expect(draft.provider).toBe("chief-opencode");
    expect(draft.providerOptions).toBe('{"agent":"reviewer"}');

    const patch = buildChiefConfigPatch(draft);
    expect(patch).toMatchObject({
      workspace: "~/chief-custom",
      provider: "chief-opencode",
      providerOptions: { agent: "reviewer" },
    });

    expect(validateChiefSettingsDraft({ ...draft, providerOptions: "[]" }, tStub).hasErrors).toBe(
      true,
    );
    expect(buildChiefConfigPatch({ ...draft, providerOptions: "not-json" })).toBeNull();
  });

  it("flags invalid positive integer fields", () => {
    const draft = {
      ...buildChiefSettingsDraft(undefined),
      heartbeatIntervalMins: "0",
      dreamIntervalHours: "-1",
    };
    const validation = validateChiefSettingsDraft(draft, tStub);
    expect(validation.hasErrors).toBe(true);
    expect(validation.heartbeatError).not.toBeNull();
    expect(validation.dreamError).not.toBeNull();
  });
});

describe("ChiefRoutingSection component", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    configState.config = {
      chief: {
        provider: "pi",
        model: "claude-sonnet-4-5",
        thinkingOptionId: "high",
        modeId: "yolo",
        telegram: {
          enabled: true,
          token: "123:abc",
          allowFrom: "111",
          groupReplyAll: false,
          showThinking: true,
          showTools: true,
        },
        heartbeat: {
          enabled: true,
          intervalMins: 30,
        },
        dream: {
          enabled: true,
          intervalHours: 6,
        },
      },
    } as unknown as MutableDaemonConfig;
    patchConfigMock.mockClear();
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

  it("renders Chief settings cards and Telegram pairing link", async () => {
    await act(async () => {
      root.render(<ChiefRoutingSection serverId="srv-1" />);
    });

    expect(container.querySelector('[data-testid="chief-agent-config-card"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="chief-telegram-card"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="chief-schedulers-card"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="chief-provider-chief-alias"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="chief-provider-claude"]')).toBeNull();
    const pairingInput = container.querySelector(
      '[data-testid="chief-telegram-pairing-link-input"]',
    ) as HTMLInputElement | null;
    expect(pairingInput?.value).toBe("https://t.me/bychief_bot?start=pair_123");
  });
});

describe("resolveChiefProviderOptions", () => {
  it("never infers eligibility before the daemon declares it", () => {
    const none = { builtin: [], custom: [] };
    expect(resolveChiefProviderOptions(undefined)).toEqual(none);
    expect(resolveChiefProviderOptions([])).toEqual(none);
    expect(
      resolveChiefProviderOptions([
        { provider: "pi", status: "ready", enabled: true },
        { provider: "paused", status: "unavailable", enabled: false, supportsChief: true },
        { provider: "opencode", status: "ready", enabled: true },
      ]),
    ).toEqual(none);
  });

  it("offers built-in and configured aliases that declare Chief capability", () => {
    expect(
      resolveChiefProviderOptions([
        { provider: "pi", status: "ready", enabled: true, supportsChief: true },
        { provider: "opencode", status: "ready", enabled: true, supportsChief: true },
        { provider: "chief-opencode", status: "ready", enabled: true, supportsChief: true },
        { provider: "claude", status: "ready", enabled: true, supportsChief: false },
      ]),
    ).toEqual({ builtin: ["pi", "opencode"], custom: ["chief-opencode"] });
  });

  it("hides a built-in provider overridden to a non-Chief protocol", () => {
    expect(
      resolveChiefProviderOptions([
        { provider: "pi", status: "ready", enabled: true, supportsChief: true },
        { provider: "opencode", status: "ready", enabled: true, supportsChief: false },
      ]),
    ).toEqual({ builtin: ["pi"], custom: [] });
  });
});
