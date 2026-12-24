import type { CloseItemsResponse } from "@/protocol/messages";
import { describe, expect, it } from "vitest";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import {
  createBulkCloseAttempts,
  type BulkCloseAttempts,
  type BulkClosePorts,
  type BulkCloseFailureNotice,
} from "@/screens/workspace/workspace-bulk-close-attempts";
import type {
  BulkCloseAgentTabPolicy,
  BulkCloseArchivedAgent,
  BulkClosableTabGroups,
  CloseWorkspaceTabWithCleanupInput,
} from "@/screens/workspace/workspace-bulk-close";
import type { WorkspaceTabDescriptor } from "@/screens/workspace/workspace-tabs-types";

type CloseItemsTestResponse = CloseItemsResponse["payload"];

interface CloseItemsCall {
  agentIds: string[];
  terminalIds: string[];
}

function agentTab(agentId: string): Pick<WorkspaceTabDescriptor, "tabId" | "target"> {
  return { tabId: `agent_${agentId}`, target: { kind: "agent", agentId } };
}

function archiveGroups(agentIds: string[]): BulkClosableTabGroups {
  return {
    archiveAgentTabs: agentIds.map((agentId) => ({ tabId: `agent_${agentId}`, agentId })),
    layoutOnlyAgentTabs: [],
    terminalTabs: [],
    otherTabs: [],
  };
}

function fixture() {
  const tabs: Array<Pick<WorkspaceTabDescriptor, "tabId" | "target">> = [];
  const policies = new Map<string, BulkCloseAgentTabPolicy>();
  const closeItemsCalls: CloseItemsCall[] = [];
  let closeItemsHandler: (call: CloseItemsCall) => Promise<CloseItemsTestResponse> = async () => ({
    agents: [],
    terminals: [],
    requestId: "req-default",
  });
  let connectionAvailable = true;
  let layoutError: Error | null = null;
  const closeTabCalls: string[] = [];
  const cleanupCalls: CloseWorkspaceTabWithCleanupInput[] = [];
  const layoutOnlyCalls: string[] = [];
  const appliedAgents: BulkCloseArchivedAgent[] = [];
  const closedTabBatches: Array<ReadonlySet<string>> = [];
  const warnings: Array<{ message: string; payload: object }> = [];
  let notice: BulkCloseFailureNotice | null = null;

  const busy = new Set<string>();
  let epoch = 1;
  let connection: Pick<DaemonConnection, "closeItems"> = {
    async closeItems(input) {
      const call = {
        agentIds: [...(input.agentIds ?? [])],
        terminalIds: [...(input.terminalIds ?? [])],
      };
      closeItemsCalls.push(call);
      return await closeItemsHandler(call);
    },
  };

  const port: BulkClosePorts = {
    getConnection: () => (connectionAvailable ? connection : null),
    getConnectionEpoch: () => epoch,
    isTabClosing: (tabId: string) => busy.has(tabId),
    getWorkspaceTabs: () => tabs,
    resolveRetryPolicy: (agentId) => policies.get(agentId) ?? "archive",
    closeTab: async (tabId, action) => {
      closeTabCalls.push(tabId);
      await action();
    },
    closeWorkspaceTabWithCleanup: (input) => {
      cleanupCalls.push(input);
    },
    closeLayoutOnlyAgent: async (agentId) => {
      layoutOnlyCalls.push(agentId);
      if (layoutError) throw layoutError;
    },
    applyArchivedAgents: (results) => {
      appliedAgents.push(...results);
    },
    onClosedTabIds: (tabIds) => {
      closedTabBatches.push(new Set(tabIds));
    },
    showFailure(next) {
      notice = next;
    },
    dismissFailure() {
      notice = null;
    },
    warn: (message, payload) => {
      warnings.push({ message, payload });
    },
  };

  return {
    controller: createBulkCloseAttempts(port),
    tabs,
    policies,
    closeItemsCalls,
    closeTabCalls,
    cleanupCalls,
    layoutOnlyCalls,
    appliedAgents,
    closedTabBatches,
    warnings,
    openAgentTab(agentId: string) {
      tabs.push(agentTab(agentId));
    },
    closeAgentTab(agentId: string) {
      const index = tabs.findIndex((tab) => tab.tabId === `agent_${agentId}`);
      if (index >= 0) {
        tabs.splice(index, 1);
      }
    },
    setCloseItemsHandler(handler: (call: CloseItemsCall) => Promise<CloseItemsTestResponse>) {
      closeItemsHandler = handler;
    },
    setLayoutError(error: Error | null) {
      layoutError = error;
    },
    busy,
    reconnect() {
      epoch++;
    },
    replaceConnection() {
      connection = { ...connection };
    },
    setConnectionAvailable(available: boolean) {
      connectionAvailable = available;
    },
    toastVisible: () => notice !== null,
    lastToastContent(): BulkCloseFailureNotice {
      if (!notice) throw new Error("No bulk close failure toast was shown.");
      return notice;
    },
  };
}

function omittedResponse(
  request: CloseItemsCall,
  requestId = "req-omitted",
): CloseItemsTestResponse {
  return {
    agents: [],
    terminals: request.terminalIds.map((terminalId) => ({ terminalId, success: true })),
    requestId,
  };
}

function archivedResponse(
  request: CloseItemsCall,
  requestId = "req-archived",
): CloseItemsTestResponse {
  return {
    agents: request.agentIds.map((agentId) => ({
      agentId,
      archivedAt: "2026-04-01T04:00:00.000Z",
    })),
    terminals: request.terminalIds.map((terminalId) => ({ terminalId, success: true })),
    requestId,
  };
}

function failAgent(controller: BulkCloseAttempts, agentIds: string[]) {
  return controller.closeTabs({ groups: archiveGroups(agentIds), logLabel: "others" });
}

describe("workspace bulk close attempts", () => {
  it("ignores a confirmation that returns after navigation", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.controller.setActive(false);
    const closed = await f.controller.closeTabs({ groups: archiveGroups(["a"]), logLabel: "pane" });
    expect({ closed, requests: f.closeItemsCalls, cleanups: f.cleanupCalls }).toEqual({
      closed: false,
      requests: [],
      cleanups: [],
    });
  });

  it("does not close tabs or a pane in the next workspace on a late acknowledgement", async () => {
    const f = fixture();
    f.openAgentTab("a");
    const reply = Promise.withResolvers<CloseItemsTestResponse>();
    f.setCloseItemsHandler(() => reply.promise);
    const closing = f.controller.closeTabs({ groups: archiveGroups(["a"]), logLabel: "pane" });
    expect(f.closeItemsCalls).toHaveLength(1);
    f.controller.setActive(false);
    reply.resolve(archivedResponse(f.closeItemsCalls[0]));
    expect({
      closePane: await closing,
      cleanups: f.cleanupCalls,
      closedBatches: f.closedTabBatches,
      applied: f.appliedAgents,
    }).toEqual({ closePane: false, cleanups: [], closedBatches: [], applied: [] });
  });

  it("does not recreate a stale error after leaving and returning during a request", async () => {
    const f = fixture();
    f.openAgentTab("a");
    const reply = Promise.withResolvers<CloseItemsTestResponse>();
    f.setCloseItemsHandler(() => reply.promise);
    const closing = failAgent(f.controller, ["a"]);
    expect(f.closeItemsCalls).toHaveLength(1);
    f.controller.setActive(false);
    f.controller.setActive(true);
    reply.resolve(omittedResponse(f.closeItemsCalls[0]));
    expect(await closing).toBe(false);
    expect(f.toastVisible()).toBe(false);
    expect(f.controller.isPending()).toBe(false);
    expect(f.closeItemsCalls).toHaveLength(1);
  });

  it.each(["replaceConnection", "reconnect"] as const)(
    "ignores a late result after %s",
    async (change) => {
      const f = fixture();
      f.openAgentTab("a");
      const response = Promise.withResolvers<CloseItemsTestResponse>();
      f.setCloseItemsHandler(() => response.promise);
      const closing = failAgent(f.controller, ["a"]);
      expect(f.closeItemsCalls).toHaveLength(1);
      f[change]();
      response.resolve(archivedResponse(f.closeItemsCalls[0]));
      expect({ closed: await closing, cleanup: f.cleanupCalls, applied: f.appliedAgents }).toEqual({
        closed: false,
        cleanup: [],
        applied: [],
      });
      expect(f.toastVisible()).toBe(false);
      expect(f.controller.isPending()).toBe(false);
    },
  );

  it("does not submit a bulk archive while a single close owns that tab", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.busy.add("agent_a");
    const closed = await failAgent(f.controller, ["a"]);
    expect({ closed, calls: f.closeItemsCalls }).toEqual({ closed: false, calls: [] });
    expect(f.toastVisible()).toBe(false);
  });

  it("does not archive a tab that became pinned before confirmation", async () => {
    const f = fixture();
    f.openAgentTab("a");
    const answer = Promise.withResolvers<boolean>();
    const closing = f.controller.closeTabs({
      groups: archiveGroups(["a"]),
      logLabel: "pane",
      confirm: () => answer.promise,
    });
    f.policies.set("a", "non-closable");
    answer.resolve(true);
    expect({ closed: await closing, calls: f.closeItemsCalls }).toEqual({
      closed: false,
      calls: [],
    });
  });

  it("a stale confirmation cannot block or complete the next close on return", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.openAgentTab("b");
    const answer = Promise.withResolvers<boolean>();
    const closing = f.controller.closeTabs({
      groups: archiveGroups(["a"]),
      logLabel: "pane",
      confirm: () => answer.promise,
    });
    f.controller.setActive(false);
    f.controller.setActive(true);
    const next = Promise.withResolvers<CloseItemsTestResponse>();
    f.setCloseItemsHandler(() => next.promise);
    const second = failAgent(f.controller, ["b"]);
    expect(f.closeItemsCalls.map((call) => call.agentIds)).toEqual([["b"]]);
    answer.resolve(true);
    expect(await closing).toBe(false);
    expect(f.controller.isPending()).toBe(true);
    next.resolve(archivedResponse(f.closeItemsCalls[0]));
    expect(await second).toBe(true);
    expect(f.appliedAgents.map((agent) => agent.agentId)).toEqual(["b"]);
  });

  it("does not accept a missing archive stamp or apply unsolicited agents", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.setCloseItemsHandler(async (call) => ({
      ...omittedResponse(call),
      agents: [
        { agentId: "a", archivedAt: "" },
        { agentId: "b", archivedAt: "2026-04-01T04:00:00.000Z" },
      ],
    }));
    const closed = await failAgent(f.controller, ["a"]);
    expect({ closed, calls: f.cleanupCalls, applied: f.appliedAgents }).toEqual({
      closed: false,
      calls: [],
      applied: [],
    });
    expect(f.lastToastContent().failure).toEqual({ kind: "omitted" });
  });

  it("keeps a disconnected batch actionable and retries on the new host connection", async () => {
    const f = fixture();
    f.openAgentTab("a");
    const response = Promise.withResolvers<CloseItemsTestResponse>();
    f.setCloseItemsHandler(() => response.promise);
    const closing = failAgent(f.controller, ["a"]);
    expect(f.closeItemsCalls).toHaveLength(1);
    f.setConnectionAvailable(false);
    response.reject(new Error("connection disappeared"));
    expect(await closing).toBe(false);
    expect(f.cleanupCalls).toEqual([]);
    expect(f.lastToastContent().failure).toEqual({ kind: "connection" });
    f.replaceConnection();
    f.setConnectionAvailable(true);
    f.setCloseItemsHandler(async (call) => archivedResponse(call));
    await f.lastToastContent().onRetry();
    expect(f.appliedAgents.map((agent) => agent.agentId)).toEqual(["a"]);
    expect(f.toastVisible()).toBe(false);
  });

  it("does not let a dismissed notice retry its batch or join a newer failure", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.openAgentTab("b");
    expect(await failAgent(f.controller, ["a"])).toBe(false);
    const first = f.lastToastContent();
    first.onDismiss();
    expect(await failAgent(f.controller, ["b"])).toBe(false);
    await first.onRetry();
    first.onDismiss();
    expect(f.lastToastContent().failureCount).toBe(1);
    expect(f.closeItemsCalls.map((call) => call.agentIds)).toEqual([["a"], ["b"]]);
    f.setCloseItemsHandler(async (call) => archivedResponse(call));
    await f.lastToastContent().onRetry();
    expect(f.appliedAgents.map((agent) => agent.agentId)).toEqual(["b"]);
  });

  it("keeps an existing failure toast when an unrelated batch succeeds, then clears it on retry", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.openAgentTab("b");
    f.setCloseItemsHandler(async (call) =>
      call.agentIds.includes("a") ? omittedResponse(call) : archivedResponse(call),
    );

    expect(await failAgent(f.controller, ["a"])).toBe(false);
    expect(f.toastVisible()).toBe(true);
    expect(f.lastToastContent().failureCount).toBe(1);
    expect(f.lastToastContent().failure).toEqual({ kind: "omitted" });
    expect(f.lastToastContent().isRetrying).toBe(false);

    expect(
      await f.controller.closeTabs({ groups: archiveGroups(["b"]), logLabel: "unrelated" }),
    ).toBe(true);
    expect(f.toastVisible()).toBe(true);
    expect(f.lastToastContent().failureCount).toBe(1);

    f.setCloseItemsHandler(async (call) => archivedResponse(call));
    await f.lastToastContent().onRetry();
    expect(f.toastVisible()).toBe(false);
    expect(f.closeItemsCalls.map((call) => call.agentIds)).toEqual([["a"], ["b"], ["a"]]);
    expect(f.cleanupCalls.map((call) => call.tabId)).toContain("agent_a");
    expect(f.appliedAgents.map((agent) => agent.agentId)).toEqual(["b", "a"]);
  });

  it("prunes resolved failures from another batch without dropping unresolved tabs", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.openAgentTab("b");
    f.setCloseItemsHandler(async (call) => omittedResponse(call));

    expect(await failAgent(f.controller, ["a", "b"])).toBe(false);
    expect(f.lastToastContent().failureCount).toBe(2);

    f.setCloseItemsHandler(async (call) => archivedResponse(call));
    expect(
      await f.controller.closeTabs({ groups: archiveGroups(["b"]), logLabel: "related" }),
    ).toBe(true);
    expect(f.toastVisible()).toBe(true);
    expect(f.lastToastContent().failureCount).toBe(1);

    expect(
      await f.controller.closeTabs({ groups: archiveGroups(["a"]), logLabel: "related" }),
    ).toBe(true);
    expect(f.toastVisible()).toBe(false);
  });

  it("rejects duplicate submissions while pending and shows pending state while retrying", async () => {
    const f = fixture();
    f.openAgentTab("a");
    const firstReply = Promise.withResolvers<CloseItemsTestResponse>();
    let firstCall = true;
    f.setCloseItemsHandler(async (call) => {
      if (firstCall) {
        firstCall = false;
        return await firstReply.promise;
      }
      return archivedResponse(call);
    });

    const firstAttempt = failAgent(f.controller, ["a"]);
    expect(f.controller.isPending()).toBe(true);
    expect(f.controller.isPending("agent_a")).toBe(true);
    expect(f.controller.isPending("agent_b")).toBe(false);
    expect(await failAgent(f.controller, ["a"])).toBe(false);
    expect(f.closeItemsCalls).toHaveLength(1);

    firstReply.resolve(omittedResponse(f.closeItemsCalls[0]));
    expect(await firstAttempt).toBe(false);
    expect(f.controller.isPending()).toBe(false);
    expect(f.toastVisible()).toBe(true);

    const retryReply = Promise.withResolvers<CloseItemsTestResponse>();
    f.setCloseItemsHandler(async () => await retryReply.promise);
    const retryAttempt = f.lastToastContent().onRetry();
    expect(f.controller.isPending()).toBe(true);
    expect(f.toastVisible()).toBe(true);
    expect(f.lastToastContent().isRetrying).toBe(true);
    expect(f.lastToastContent().failureCount).toBe(1);
    await f.lastToastContent().onRetry();
    expect(f.closeItemsCalls).toHaveLength(2);

    retryReply.resolve({
      agents: [{ agentId: "a", archivedAt: "2026-04-01T04:00:00.000Z" }],
      terminals: [],
      requestId: "retry",
    });
    await retryAttempt;
    expect(f.controller.isPending()).toBe(false);
    expect(f.toastVisible()).toBe(false);
  });

  it("does not archive again when the failed tab is already closed", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.setCloseItemsHandler(async (call) => omittedResponse(call));

    expect(await failAgent(f.controller, ["a"])).toBe(false);
    expect(f.toastVisible()).toBe(true);
    f.closeAgentTab("a");

    await f.lastToastContent().onRetry();
    expect(f.closeItemsCalls).toHaveLength(1);
    expect(f.layoutOnlyCalls).toEqual([]);
    expect(f.cleanupCalls).toEqual([]);
    expect(f.toastVisible()).toBe(false);
  });

  it("keeps a failed layout-only tab in the pane and retries just its label update", async () => {
    const f = fixture();
    f.openAgentTab("child");
    f.policies.set("child", "layout-only");
    f.setLayoutError(new Error("label write refused"));
    const groups = archiveGroups([]);
    groups.layoutOnlyAgentTabs.push({ tabId: "agent_child", agentId: "child" });
    const closed = await f.controller.closeTabs({ groups, logLabel: "pane" });
    expect({ closed, visible: f.toastVisible(), cleanups: f.cleanupCalls }).toEqual({
      closed: false,
      visible: true,
      cleanups: [],
    });
    expect(f.closedTabBatches).toEqual([new Set()]);
    f.setLayoutError(null);
    await f.lastToastContent().onRetry();
    expect(f.layoutOnlyCalls).toEqual(["child", "child"]);
    expect(f.closeItemsCalls).toEqual([]);
    expect(f.cleanupCalls).toEqual([
      { tabId: "agent_child", target: { kind: "agent", agentId: "child" } },
    ]);
    expect(f.toastVisible()).toBe(false);
  });

  it("closes a failed tab as layout-only when its agent became a subagent", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.setCloseItemsHandler(async (call) => omittedResponse(call));

    expect(await failAgent(f.controller, ["a"])).toBe(false);
    f.policies.set("a", "layout-only");

    await f.lastToastContent().onRetry();
    expect(f.closeItemsCalls).toHaveLength(1);
    expect(f.layoutOnlyCalls).toEqual(["a"]);
    expect(f.cleanupCalls).toEqual([{ tabId: "agent_a", target: { kind: "agent", agentId: "a" } }]);
    expect(f.toastVisible()).toBe(false);
  });

  it.each(["non-closable", "unavailable"] as const)(
    "does not retry a destructive archive when the agent is now %s",
    async (policy) => {
      const f = fixture();
      f.openAgentTab("a");
      f.setCloseItemsHandler(async (call) => omittedResponse(call));

      expect(await failAgent(f.controller, ["a"])).toBe(false);
      f.policies.set("a", policy);

      await f.lastToastContent().onRetry();
      expect(f.closeItemsCalls).toHaveLength(1);
      expect(f.layoutOnlyCalls).toEqual([]);
      expect(f.cleanupCalls).toEqual([]);
      expect(f.toastVisible()).toBe(false);
    },
  );

  it("retries only still-eligible tabs from a mixed failed batch", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.openAgentTab("b");
    f.openAgentTab("c");
    f.openAgentTab("d");
    f.setCloseItemsHandler(async (call) => omittedResponse(call));

    expect(await failAgent(f.controller, ["a", "b", "c", "d"])).toBe(false);
    expect(f.lastToastContent().failureCount).toBe(4);

    f.closeAgentTab("b");
    f.policies.set("c", "layout-only");
    f.policies.set("d", "non-closable");
    f.setCloseItemsHandler(async (call) => omittedResponse(call, "req-retry-failed"));

    await f.lastToastContent().onRetry();
    expect(f.closeItemsCalls.map((call) => call.agentIds)).toEqual([["a", "b", "c", "d"], ["a"]]);
    expect(f.layoutOnlyCalls).toEqual(["c"]);
    expect(f.toastVisible()).toBe(true);
    expect(f.lastToastContent().failureCount).toBe(1);

    f.setCloseItemsHandler(async (call) => archivedResponse(call, "req-retry-success"));
    await f.lastToastContent().onRetry();
    expect(f.toastVisible()).toBe(false);
    expect(f.closeItemsCalls.map((call) => call.agentIds)).toEqual([
      ["a", "b", "c", "d"],
      ["a"],
      ["a"],
    ]);
  });

  it("clears the failure toast and ignores retry when the workspace loses focus or unmounts", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.setCloseItemsHandler(async (call) => omittedResponse(call));

    expect(await failAgent(f.controller, ["a"])).toBe(false);
    expect(f.toastVisible()).toBe(true);
    const beforeLeaving = f.lastToastContent();
    f.controller.setActive(false);
    expect(f.toastVisible()).toBe(false);

    f.setCloseItemsHandler(async (call) => archivedResponse(call));
    await beforeLeaving.onRetry();
    expect(f.closeItemsCalls).toHaveLength(1);

    f.controller.setActive(true);
    f.setCloseItemsHandler(async (call) => omittedResponse(call));
    expect(await failAgent(f.controller, ["a"])).toBe(false);
    expect(f.toastVisible()).toBe(true);
    const beforeUnmount = f.lastToastContent();
    f.controller.setActive(false);
    expect(f.toastVisible()).toBe(false);
    await beforeUnmount.onRetry();
    expect(f.closeItemsCalls).toHaveLength(2);
    expect(
      await f.controller.closeTabs({ groups: archiveGroups(["a"]), logLabel: "after unmount" }),
    ).toBe(false);
    expect(f.closeItemsCalls).toHaveLength(2);
  });
});
