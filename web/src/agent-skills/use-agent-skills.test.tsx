/** @vitest-environment jsdom */
import React, { type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import { validateWSOutboundMessage } from "@/protocol/validation/ws-outbound";
import { useAgentSkills } from "./use-agent-skills";

const runtime = vi.hoisted(() => ({
  connected: true,
  connections: new Map<string, { getAgentSkillsStatus: ReturnType<typeof vi.fn> }>(),
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: (serverId: string) => runtime.connections.get(serverId) ?? null,
  useHostRuntimeIsConnected: () => runtime.connected,
}));

const drift = {
  state: "drift",
  ops: [{ kind: "update", name: "byspace" }],
  available: ["byspace"],
  installed: ["byspace"],
  selection: { mode: "all" },
  selectionSaved: true,
  targets: { available: ["agents"], selected: ["agents"] },
};

function wrapper({ children }: { children: ReactNode }) {
  return (
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ToastProvider>{children}</ToastProvider>
    </QueryClientProvider>
  );
}

describe("host agent skills", () => {
  beforeEach(() => {
    runtime.connected = true;
    runtime.connections.clear();
  });

  it("shows the conflicting path and repair action returned with a reconcile status", async () => {
    const detail =
      "expected a regular file at /home/user/.agents/skills/byspace/SKILL.md; move the conflicting path and retry";
    const response = validateWSOutboundMessage({
      type: "session",
      message: {
        type: "agent.skills.reconcile.response",
        payload: { ...drift, requestId: "repair", error: detail },
      },
    });
    if (
      !response.success ||
      response.data.type !== "session" ||
      response.data.message.type !== "agent.skills.reconcile.response"
    ) {
      throw new Error("Invalid reconcile response");
    }
    const connection = {
      getAgentSkillsStatus: vi.fn().mockResolvedValue(drift),
      reconcileAgentSkills: vi
        .fn()
        .mockResolvedValueOnce(response.data.message.payload)
        .mockResolvedValueOnce({ ...drift, state: "up-to-date", ops: [], error: null }),
    };
    runtime.connections.set("remote", connection);
    const { result } = renderHook(() => useAgentSkills("remote"), { wrapper });
    await act(() => result.current.reconcile());
    const message = `${i18n.t("settings.host.skills.updateFailed")} ${detail}`;
    expect(await screen.findByText(message)).toBeTruthy();

    await act(() => result.current.reconcile());
    await waitFor(() => expect(result.current.status?.state).toBe("up-to-date"));
    await waitFor(() => expect(screen.queryByText(message)).toBeNull());
  });

  it("keeps unexpected transport errors out of the update notification", async () => {
    const connection = {
      getAgentSkillsStatus: vi.fn().mockResolvedValue(drift),
      reconcileAgentSkills: vi
        .fn()
        .mockRejectedValue(new Error("socket closed\n    at sendRequest")),
    };
    runtime.connections.set("remote", connection);
    const { result } = renderHook(() => useAgentSkills("remote"), { wrapper });
    await act(() => result.current.reconcile());
    expect(await screen.findByText(i18n.t("settings.host.skills.updateFailed"))).toBeTruthy();
    expect(screen.queryByText(/sendRequest/)).toBeNull();
  });

  it("reads status from the selected host connection", async () => {
    const local = { getAgentSkillsStatus: vi.fn() };
    const remote = {
      getAgentSkillsStatus: vi.fn(async () => ({
        state: "not-installed",
        ops: [],
        available: ["byspace"],
        installed: [],
        selection: { mode: "all" },
      })),
    };
    runtime.connections.set("local", local);
    runtime.connections.set("remote", remote);

    const { result } = renderHook(() => useAgentSkills("remote"), { wrapper });
    await waitFor(() => expect(result.current.status?.available).toEqual(["byspace"]));
    expect(remote.getAgentSkillsStatus).toHaveBeenCalledOnce();
    expect(local.getAgentSkillsStatus).not.toHaveBeenCalled();
  });
});
