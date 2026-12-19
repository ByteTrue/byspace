import { describe, expect, it } from "vitest";
import type {
  AgentModelDefinition,
  AgentSelectOption,
  ProviderSnapshotEntry,
} from "@/protocol/agent-types";
import type { ChiefRuntimeStatus } from "@/protocol/messages";
import { resolveProviderBadgeText } from "./chief-badge";

function status(overrides: Partial<ChiefRuntimeStatus> = {}): ChiefRuntimeStatus {
  return {
    workspaceDir: "/tmp/chief",
    mainAgentId: "agt-main",
    provider: "pi",
    model: null,
    thinkingOptionId: "medium",
    modeId: "yolo",
    timezone: "UTC",
    timezoneMode: "auto",
    telegram: {
      configured: false,
      connected: false,
      botUsername: null,
      pairingUrl: null,
      allowFrom: null,
      defaultChatId: null,
      lastError: null,
    },
    heartbeatEnabled: true,
    heartbeatIntervalMins: 30,
    dreamEnabled: true,
    dreamIntervalHours: 2,
    pendingJournalEntries: 0,
    cronJobs: [],
    ...overrides,
  };
}

function defaultPiModel(
  thinkingOptions: AgentSelectOption[] = [
    { id: "low", label: "Low" },
    { id: "medium", label: "Medium" },
  ],
): AgentModelDefinition {
  return {
    provider: "pi",
    id: "bytetrueapi/deepseek/deepseek-flash",
    label: "DeepSeek V4.1 Flash",
    isDefault: true,
    isSelectable: true,
    thinkingOptions,
  };
}

function strongPiModel(): AgentModelDefinition {
  return {
    provider: "pi",
    id: "strong",
    aliases: ["strong-alias"],
    label: "Strong Model",
    isSelectable: true,
    thinkingOptions: [{ id: "high", label: "High" }],
  };
}

function piEntry(
  models: AgentModelDefinition[] = [defaultPiModel(), strongPiModel()],
  overrides: Partial<ProviderSnapshotEntry> = {},
): ProviderSnapshotEntry {
  return {
    provider: "pi",
    label: "Pi",
    status: "ready",
    enabled: true,
    models,
    ...overrides,
  };
}
describe("resolveProviderBadgeText", () => {
  it("resolves the default model label and thinking label from the provider snapshot", () => {
    expect(
      resolveProviderBadgeText({
        status: status({ model: null, thinkingOptionId: "medium" }),
        entries: [piEntry()],
        isLoading: false,
        defaultModelText: "Default model",
      }),
    ).toBe("PI · DeepSeek V4.1 Flash (Medium)");
  });

  it("resolves an explicit configured model and thinking option by id or alias", () => {
    for (const model of ["strong", "strong-alias"]) {
      expect(
        resolveProviderBadgeText({
          status: status({ model, thinkingOptionId: "high" }),
          entries: [piEntry()],
          isLoading: false,
          defaultModelText: "Default model",
        }),
      ).toBe("PI · Strong Model (High)");
    }
  });

  it("keeps an unknown configured model instead of substituting the default model", () => {
    expect(
      resolveProviderBadgeText({
        status: status({ model: "missing-model", thinkingOptionId: "medium" }),
        entries: [piEntry()],
        isLoading: false,
        defaultModelText: "Default model",
      }),
    ).toBe("PI · missing-model (Medium)");
  });

  it("formats an unknown thinking id without borrowing a default model option label", () => {
    const entry = piEntry([
      defaultPiModel([{ id: "custom-level", label: "Default Model Label" }]),
      strongPiModel(),
    ]);
    expect(
      resolveProviderBadgeText({
        status: status({ model: "missing-model", thinkingOptionId: "custom-level" }),
        entries: [entry],
        isLoading: false,
        defaultModelText: "Default model",
      }),
    ).toBe("PI · missing-model (Custom level)");
  });

  it("falls back to default model text while the snapshot is loading or absent", () => {
    expect(
      resolveProviderBadgeText({
        status: status({ model: null, thinkingOptionId: "medium" }),
        entries: [piEntry()],
        isLoading: true,
        defaultModelText: "Default model",
      }),
    ).toBe("PI · Default model (Medium)");
    expect(
      resolveProviderBadgeText({
        status: status({ model: null, thinkingOptionId: "medium" }),
        entries: undefined,
        isLoading: false,
        defaultModelText: "Default model",
      }),
    ).toBe("PI · Default model (Medium)");
  });

  it("uses cached models for non-ready entries, matching the composer", () => {
    for (const snapshotStatus of ["error", "unavailable", "loading"] as const) {
      const entry = piEntry(undefined, { status: snapshotStatus });
      expect(
        resolveProviderBadgeText({
          status: status({ model: null, thinkingOptionId: "medium" }),
          entries: [entry],
          isLoading: false,
          defaultModelText: "Default model",
        }),
      ).toBe("PI · DeepSeek V4.1 Flash (Medium)");
    }
  });

  it("falls back for non-ready snapshot entries with no model catalog", () => {
    for (const snapshotStatus of ["error", "unavailable", "loading"] as const) {
      const entry = piEntry([], { status: snapshotStatus });
      expect(
        resolveProviderBadgeText({
          status: status({ model: null, thinkingOptionId: "medium" }),
          entries: [entry],
          isLoading: false,
          defaultModelText: "Default model",
        }),
      ).toBe("PI · Default model (Medium)");
      expect(
        resolveProviderBadgeText({
          status: status({ model: "configured-model", thinkingOptionId: "high" }),
          entries: [entry],
          isLoading: false,
          defaultModelText: "Default model",
        }),
      ).toBe("PI · configured-model (High)");
    }
  });

  it("keeps a configured model raw when no snapshot entry is available", () => {
    expect(
      resolveProviderBadgeText({
        status: status({ model: "configured-model", thinkingOptionId: "high" }),
        entries: undefined,
        isLoading: false,
        defaultModelText: "Default model",
      }),
    ).toBe("PI · configured-model (High)");
  });

  it("uses the snapshot provider label and omits thinking when unset", () => {
    const opencode: ProviderSnapshotEntry = {
      provider: "opencode",
      label: "OpenCode",
      status: "ready",
      enabled: true,
      models: [
        {
          provider: "opencode",
          id: "opencode-default",
          label: "OpenCode Default",
          isDefault: true,
          isSelectable: true,
        },
      ],
    };
    expect(
      resolveProviderBadgeText({
        status: status({ provider: "opencode", model: null, thinkingOptionId: null }),
        entries: [opencode],
        isLoading: false,
        defaultModelText: "Default model",
      }),
    ).toBe("OPENCODE · OpenCode Default");
  });

  it("falls back to the provider default when status is absent", () => {
    expect(
      resolveProviderBadgeText({
        status: null,
        entries: [piEntry()],
        isLoading: false,
        defaultModelText: "Default model",
      }),
    ).toBe("PI · Default model");
  });
});
