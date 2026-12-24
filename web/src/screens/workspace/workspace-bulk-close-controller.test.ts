import { isValidElement, type ReactNode } from "react";
import { describe, expect, it } from "vitest";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import {
  createWorkspaceBulkCloseController,
  type WorkspaceBulkCloseController,
  type WorkspaceBulkCloseControllerPort,
} from "@/screens/workspace/workspace-bulk-close-controller";
import type {
  BulkCloseAgentTabPolicy,
  BulkCloseArchivedAgent,
  BulkClosableTabGroups,
  CloseWorkspaceTabWithCleanupInput,
} from "@/screens/workspace/workspace-bulk-close";
import type { BulkCloseFailureToastContentProps } from "@/screens/workspace/workspace-bulk-close-failure-toast";
import type { WorkspaceTabDescriptor } from "@/screens/workspace/workspace-tabs-types";
import type { ToastShowOptions } from "@/widgets/toast-host";

interface CloseItemsTestResponse {
  agents: Array<{ agentId: string; archivedAt: string }>;
  terminals: Array<{ terminalId: string; success: boolean }>;
  requestId: string;
}

interface CloseItemsCall {
  agentIds: string[];
  terminalIds: string[];
}

interface ShownToast {
  content: ReactNode;
  options: ToastShowOptions;
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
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
  const closeTabCalls: string[] = [];
  const cleanupCalls: CloseWorkspaceTabWithCleanupInput[] = [];
  const layoutOnlyCalls: string[] = [];
  const appliedAgents: BulkCloseArchivedAgent[] = [];
  const closedTabBatches: Array<ReadonlySet<string>> = [];
  const warnings: Array<{ message: string; payload: object }> = [];
  const shownToasts: ShownToast[] = [];
  const dismissedToastIds: string[] = [];
  let currentToastId: string | null = null;

  const connection: Pick<DaemonConnection, "closeItems"> = {
    async closeItems(input) {
      const call = {
        agentIds: [...(input.agentIds ?? [])],
        terminalIds: [...(input.terminalIds ?? [])],
      };
      closeItemsCalls.push(call);
      return await closeItemsHandler(call);
    },
  };

  const port: WorkspaceBulkCloseControllerPort = {
    target: { serverId: "server-a", workspaceId: "workspace-1" },
    getConnection: () => (connectionAvailable ? connection : null),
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
    },
    applyArchivedAgents: (results) => {
      appliedAgents.push(...results);
    },
    onClosedTabIds: (tabIds) => {
      closedTabBatches.push(new Set(tabIds));
    },
    toast: {
      show(content, options = {}) {
        shownToasts.push({ content, options });
        currentToastId = options.id ?? null;
      },
      dismiss(id) {
        dismissedToastIds.push(id);
        if (currentToastId === id) {
          currentToastId = null;
        }
      },
    },
    warn: (message, payload) => {
      warnings.push({ message, payload });
    },
  };

  return {
    controller: createWorkspaceBulkCloseController(port),
    tabs,
    policies,
    closeItemsCalls,
    closeTabCalls,
    cleanupCalls,
    layoutOnlyCalls,
    appliedAgents,
    closedTabBatches,
    warnings,
    shownToasts,
    dismissedToastIds,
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
    setConnectionAvailable(available: boolean) {
      connectionAvailable = available;
    },
    toastVisible: () => currentToastId !== null,
    lastToastContent(): BulkCloseFailureToastContentProps {
      const last = shownToasts.at(-1);
      if (!last || !isValidElement<BulkCloseFailureToastContentProps>(last.content)) {
        throw new Error("No bulk close failure toast was shown.");
      }
      return last.content.props;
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

function failAgent(controller: WorkspaceBulkCloseController, agentIds: string[]) {
  return controller.closeTabs({ groups: archiveGroups(agentIds), logLabel: "others" });
}

describe("workspace bulk close controller", () => {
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
    await f.controller.retry();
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
    const firstReply = deferred<CloseItemsTestResponse>();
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
    expect(await failAgent(f.controller, ["a"])).toBe(false);
    expect(f.closeItemsCalls).toHaveLength(1);

    firstReply.resolve(omittedResponse(f.closeItemsCalls[0]));
    expect(await firstAttempt).toBe(false);
    expect(f.controller.isPending()).toBe(false);
    expect(f.toastVisible()).toBe(true);

    const retryReply = deferred<CloseItemsTestResponse>();
    f.setCloseItemsHandler(async () => await retryReply.promise);
    const retryAttempt = f.controller.retry();
    expect(f.controller.isPending()).toBe(true);
    expect(f.toastVisible()).toBe(true);
    expect(f.lastToastContent().isRetrying).toBe(true);
    expect(f.lastToastContent().failureCount).toBe(1);
    await f.controller.retry();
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

    await f.controller.retry();
    expect(f.closeItemsCalls).toHaveLength(1);
    expect(f.layoutOnlyCalls).toEqual([]);
    expect(f.cleanupCalls).toEqual([]);
    expect(f.toastVisible()).toBe(false);
  });

  it("closes a failed tab as layout-only when its agent became a subagent", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.setCloseItemsHandler(async (call) => omittedResponse(call));

    expect(await failAgent(f.controller, ["a"])).toBe(false);
    f.policies.set("a", "layout-only");

    await f.controller.retry();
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

      await f.controller.retry();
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

    await f.controller.retry();
    expect(f.closeItemsCalls.map((call) => call.agentIds)).toEqual([["a", "b", "c", "d"], ["a"]]);
    expect(f.layoutOnlyCalls).toEqual(["c"]);
    expect(f.toastVisible()).toBe(true);
    expect(f.lastToastContent().failureCount).toBe(1);

    f.setCloseItemsHandler(async (call) => archivedResponse(call, "req-retry-success"));
    await f.controller.retry();
    expect(f.toastVisible()).toBe(false);
    expect(f.closeItemsCalls.map((call) => call.agentIds)).toEqual([
      ["a", "b", "c", "d"],
      ["a"],
      ["a"],
    ]);
  });

  it("clears the failure toast and ignores retry when the workspace becomes inactive or disposed", async () => {
    const f = fixture();
    f.openAgentTab("a");
    f.setCloseItemsHandler(async (call) => omittedResponse(call));

    expect(await failAgent(f.controller, ["a"])).toBe(false);
    expect(f.toastVisible()).toBe(true);
    f.controller.setActive(false);
    expect(f.toastVisible()).toBe(false);

    f.setCloseItemsHandler(async (call) => archivedResponse(call));
    await f.controller.retry();
    expect(f.closeItemsCalls).toHaveLength(1);

    f.controller.setActive(true);
    f.setCloseItemsHandler(async (call) => omittedResponse(call));
    expect(await failAgent(f.controller, ["a"])).toBe(false);
    expect(f.toastVisible()).toBe(true);
    f.controller.dispose();
    expect(f.toastVisible()).toBe(false);
    await f.controller.retry();
    expect(f.closeItemsCalls).toHaveLength(2);
    expect(
      await f.controller.closeTabs({ groups: archiveGroups(["a"]), logLabel: "after dispose" }),
    ).toBe(false);
    expect(f.closeItemsCalls).toHaveLength(2);
  });
});
