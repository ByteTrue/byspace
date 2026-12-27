/** @vitest-environment jsdom */
import React, { type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import { DaemonConnection } from "@/daemon/daemon-connection";
import {
  AgentSkillsSaveSelectionRequestSchema,
  type AgentSkillsStatus,
  WSOutboundMessageSchema,
} from "@/protocol/messages";
import { validateWSOutboundMessage } from "@/protocol/validation/ws-outbound";
import { AgentSkillsSection } from "./index";
import { useAgentSkills } from "./use-agent-skills";

const runtime = vi.hoisted(() => ({
  connected: true,
  connections: new Map<string, { agent: object } | DaemonConnection>(),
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
  afterEach(cleanup);

  beforeEach(() => {
    runtime.connected = true;
    runtime.connections.clear();
  });

  it("preserves optional repair details and rejects malformed errors in both validators", () => {
    const response = (fields: object) => ({
      type: "session",
      message: {
        type: "agent.skills.reconcile.response",
        payload: { ...drift, requestId: "repair", ...fields },
      },
    });
    for (const fields of [{}, { error: null }, { error: "move the conflicting path and retry" }]) {
      const frame = response(fields);
      expect(WSOutboundMessageSchema.parse(frame)).toEqual(frame);
      expect(validateWSOutboundMessage(frame)).toMatchObject({ success: true, data: frame });
    }
    const malformed = response({ error: false });
    expect(WSOutboundMessageSchema.safeParse(malformed).success).toBe(false);
    expect(validateWSOutboundMessage(malformed).success).toBe(false);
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
    runtime.connections.set("remote", { agent: connection });
    const { result } = renderHook(() => useAgentSkills("remote"), { wrapper });
    await act(() => result.current.reconcile());
    const message = `${i18n.t("settings.host.skills.updateFailed")} ${detail}`;
    expect((await screen.findByText(message)).textContent).toBe(message);

    await act(() => result.current.reconcile());
    await waitFor(() => expect(result.current.status?.state).toBe("up-to-date"));
    await waitFor(() => expect(screen.queryByText(message)).toBeNull());
  });

  it("keeps an uninstall failure visible until retry", async () => {
    const detail = "Could not remove the selected skill directory";
    const connection = {
      getAgentSkillsStatus: vi.fn().mockResolvedValue(drift),
      uninstallAgentSkills: vi
        .fn()
        .mockResolvedValueOnce({ ...drift, error: detail })
        .mockResolvedValueOnce({ ...drift, state: "not-installed", installed: [], error: null }),
    };
    runtime.connections.set("remote", { agent: connection });
    const { result } = renderHook(() => useAgentSkills("remote"), { wrapper });
    await act(() => result.current.uninstall());
    const message = `${i18n.t("settings.host.skills.uninstallFailed")} ${detail}`;
    expect((await screen.findByText(message)).textContent).toBe(message);
    await act(() => result.current.uninstall());
    await waitFor(() => expect(screen.queryByText(message)).toBeNull());
    expect(result.current.status?.installed).toEqual([]);
  });

  it("keeps unexpected transport errors out of the update notification", async () => {
    const connection = {
      getAgentSkillsStatus: vi.fn().mockResolvedValue(drift),
      reconcileAgentSkills: vi
        .fn()
        .mockRejectedValue(new Error("socket closed\n    at sendRequest")),
    };
    runtime.connections.set("remote", { agent: connection });
    const { result } = renderHook(() => useAgentSkills("remote"), { wrapper });
    await act(() => result.current.reconcile());
    const feedback = `${i18n.t("settings.host.skills.updateFailed")} ${i18n.t("settings.host.skills.retryConnection")}`;
    expect((await screen.findByText(feedback)).textContent).toBe(feedback);
    expect(screen.queryByText(/sendRequest/)).toBeNull();
  });

  it("shows one repair instruction on first install and retries with the same selection", async ({
    onTestFinished,
  }) => {
    const socket = Object.assign(new EventTarget(), {
      readyState: 1,
      send: vi.fn(),
      close: vi.fn(),
    });
    const connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "skills",
      webSocketFactory: () => socket,
      reconnect: { enabled: false },
    });
    onTestFinished(() => connection.close());
    const reply = (type: string, payload: object) => {
      const data = JSON.stringify({ type: "session", message: { type, payload } });
      socket.dispatchEvent(new MessageEvent("message", { data }));
    };
    const connected = connection.connect();
    socket.dispatchEvent(new Event("open"));
    reply("status", { status: "server_info", serverId: "remote", hostname: null, version: null });
    await connected;
    const initial: AgentSkillsStatus = {
      ...drift,
      selection: { mode: "all" },
      state: "not-installed",
      ops: [],
      installed: [],
      selectionSaved: false,
      targets: { available: ["agents", "claude"], selected: ["agents", "claude"] },
    };
    vi.spyOn(connection.agent, "getAgentSkillsStatus").mockResolvedValue(initial);
    runtime.connections.set("remote", connection);
    render(<AgentSkillsSection serverId="remote" />, { wrapper });
    fireEvent.click(
      await screen.findByRole("button", { name: i18n.t("settings.host.skills.actions.install") }),
    );
    fireEvent.click(screen.getByRole("switch"));
    fireEvent.click(screen.getByRole("checkbox", { name: "~/.claude/skills" }));
    const submit = async () => {
      socket.send.mockClear();
      fireEvent.click(screen.getByTestId("skill-selection-save"));
      await waitFor(() => expect(socket.send).toHaveBeenCalledOnce());
      return AgentSkillsSaveSelectionRequestSchema.parse(
        JSON.parse(socket.send.mock.calls[0][0]).message,
      );
    };
    const first = await submit();
    const detail =
      "expected a regular file at /home/user/.agents/skills/byspace/SKILL.md; move the conflicting path and retry";
    reply("rpc_error", {
      requestId: first.requestId,
      requestType: first.type,
      code: "skills_save_failed",
      error: detail,
    });
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain(detail);
    const heading = i18n.t("settings.host.skills.saveFailed");
    expect(screen.getByText(heading, { exact: true }).textContent).toBe(heading);
    expect(screen.getByText(detail, { exact: true }).textContent).toBe(detail);
    expect(alert.textContent).not.toMatch(/requestType=|code=/);
    expect(screen.queryByText(i18n.t("settings.host.skills.saveSelectionFailed"))).toBeNull();
    const retry = await submit();
    expect(retry.selection).toEqual({ mode: "custom", skills: ["byspace"] });
    expect(retry.targets).toEqual(["agents"]);
    expect(screen.queryByRole("alert")).toBeNull();
    reply("agent.skills.save_selection.response", {
      ...drift,
      requestId: retry.requestId,
      state: "up-to-date",
      ops: [],
      selection: retry.selection,
      confirmationRequired: null,
    });
    expect(
      (await screen.findByText(i18n.t("settings.host.skills.actions.installed"))).textContent,
    ).toBe(i18n.t("settings.host.skills.actions.installed"));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("keeps transport failures generic and inline when saving", async () => {
    const connection = {
      getAgentSkillsStatus: vi.fn().mockResolvedValue(drift),
      saveAgentSkillsSelection: vi
        .fn()
        .mockRejectedValue(new Error("socket closed at sendRequest")),
    };
    runtime.connections.set("remote", { agent: connection });
    render(<AgentSkillsSection serverId="remote" />, { wrapper });
    const choose = screen.getByRole("button", { name: i18n.t("settings.host.skills.choose") });
    await waitFor(() => expect(choose.hasAttribute("disabled")).toBe(false));
    fireEvent.click(choose);
    fireEvent.click(screen.getByTestId("skill-selection-save"));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain(i18n.t("settings.host.skills.saveFailed"));
    expect(alert.textContent).toContain(i18n.t("settings.host.skills.retryConnection"));
    expect(screen.queryByText(/sendRequest/)).toBeNull();
    expect(screen.queryByText(i18n.t("settings.host.skills.saveSelectionFailed"))).toBeNull();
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
    runtime.connections.set("local", { agent: local });
    runtime.connections.set("remote", { agent: remote });

    const { result } = renderHook(() => useAgentSkills("remote"), { wrapper });
    await waitFor(() => expect(result.current.status?.available).toEqual(["byspace"]));
    expect(remote.getAgentSkillsStatus).toHaveBeenCalledOnce();
    expect(local.getAgentSkillsStatus).not.toHaveBeenCalled();
  });
});
