import React from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import type { Agent } from "@/stores/session-store";
import { useSessionStore } from "@/stores/session-store";
import { useLiveAgentModeControl } from "./mode-control";

const updatePreferences = vi.fn(async () => ({}));
const setAgentMode = vi.fn(async () => ({ notice: null }));

vi.mock("@/hooks/use-providers-snapshot", () => ({
  useProvidersSnapshot: () => ({ entries: undefined }),
}));
vi.mock("@/hooks/use-form-preferences", () => ({
  useFormPreferences: () => ({ updatePreferences }),
  mergeProviderPreferences: (input: { provider: string; updates: { mode?: string } }) => ({
    provider: input.provider,
    providerPreferences: { [input.provider]: input.updates },
  }),
}));
vi.mock("@/contexts/toast-context", () => ({
  useToast: () => ({ error: vi.fn(), success: vi.fn(), info: vi.fn(), warning: vi.fn() }),
}));
vi.mock("@/utils/provider-notice-toast", () => ({
  showProviderNoticeToast: vi.fn(),
}));

const SERVER_ID = "server-a";
const AGENT_ID = "agent-a";

function staticModeAgent(supportsDynamicModes: boolean): Agent {
  return {
    serverId: SERVER_ID,
    id: AGENT_ID,
    provider: "mock",
    status: "idle",
    turn: { phase: "idle", cancellationRequestId: null },
    createdAt: new Date("2026-01-01T00:00:00Z"),
    updatedAt: new Date("2026-01-01T00:00:00Z"),
    lastUserMessageAt: null,
    lastActivityAt: new Date("2026-01-01T00:00:00Z"),
    capabilities: {
      supportsStreaming: true,
      supportsSessionPersistence: true,
      supportsDynamicModes,
      supportsMcpServers: true,
      supportsReasoningStream: true,
      supportsToolInvocations: true,
      supportsRewindConversation: false,
      supportsRewindFiles: false,
      supportsRewindBoth: false,
    },
    currentModeId: "load-test",
    availableModes: [{ id: "load-test", label: "Load test" }],
    pendingPermissions: [],
    persistence: null,
    title: "Mock agent",
    cwd: "/workspace",
    model: null,
    parentAgentId: null,
    labels: {},
  };
}

function ModeControlProbe() {
  const connection = { setAgentMode } as unknown as DaemonConnection;
  const control = useLiveAgentModeControl({ serverId: SERVER_ID, agentId: AGENT_ID, connection });
  return (
    <div>
      <output data-testid="mode-control-state">
        {control
          ? `${control.provider}:${control.selectedModeId}:${control.modeOptions.map((mode) => `${mode.id}=${mode.label}`).join(",")}`
          : "absent"}
      </output>
      <button
        type="button"
        data-testid="select-mode"
        onClick={() => control?.onSelectMode("load-test")}
      >
        Select
      </button>
    </div>
  );
}

let container: HTMLDivElement;
let root: Root;

async function renderProbe(supportsDynamicModes: boolean) {
  useSessionStore
    .getState()
    .setAgents(SERVER_ID, new Map([[AGENT_ID, staticModeAgent(supportsDynamicModes)]]));
  flushSync(() => root.render(<ModeControlProbe />));
}

beforeEach(() => {
  updatePreferences.mockClear();
  setAgentMode.mockClear();
  vi.stubGlobal("React", React);
  useSessionStore.setState((state) => ({ ...state, sessions: {} }));
  const connection = { setAgentMode } as unknown as DaemonConnection;
  useSessionStore.getState().initializeSession(SERVER_ID, connection);
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
});

afterEach(() => {
  flushSync(() => root.unmount());
  container.remove();
  useSessionStore.setState((state) => ({ ...state, sessions: {} }));
});

describe("useLiveAgentModeControl", () => {
  it.each([false, true])(
    "keeps static modes selectable when supportsDynamicModes is %s",
    async (supportsDynamicModes) => {
      await renderProbe(supportsDynamicModes);
      const state = document.querySelector('[data-testid="mode-control-state"]')?.textContent;
      expect(state).toBe("mock:load-test:load-test=Load test");

      const button = document.querySelector<HTMLButtonElement>('[data-testid="select-mode"]');
      button?.click();
      await Promise.resolve();
      expect(setAgentMode).toHaveBeenCalledWith(AGENT_ID, "load-test", {
        expectedProvider: "mock",
      });
      expect(updatePreferences).toHaveBeenCalledTimes(1);
    },
  );
});
