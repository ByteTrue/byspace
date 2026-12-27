import { describe, expect, it, vi } from "vitest";
import type { CloseItemsResponse } from "@/protocol/messages";
import {
  buildBulkCloseConfirmationMessage,
  classifyBulkClosableTabs,
  closeBulkWorkspaceTabs,
  planBulkCloseRetry,
} from "@/screens/workspace/workspace-bulk-close";
import type { WorkspaceTabDescriptor } from "@/screens/workspace/workspace-tabs-types";

type CloseItemsTestResponse = CloseItemsResponse["payload"];

function makeAgentTab(id: string): WorkspaceTabDescriptor {
  return {
    key: `agent_${id}`,
    tabId: `agent_${id}`,
    kind: "agent",
    target: { kind: "agent", agentId: id },
  };
}

function makeTerminalTab(id: string): WorkspaceTabDescriptor {
  return {
    key: `terminal_${id}`,
    tabId: `terminal_${id}`,
    kind: "terminal",
    target: { kind: "terminal", terminalId: id },
  };
}

function makeFileTab(path: string): WorkspaceTabDescriptor {
  return {
    key: `file_${path}`,
    tabId: `file_${path}`,
    kind: "file",
    target: { kind: "file", path },
  };
}

describe("workspace bulk close helpers", () => {
  it("classifies agent, terminal, and passive tabs for shared bulk close handling", () => {
    const groups = classifyBulkClosableTabs([
      makeAgentTab("a1"),
      makeTerminalTab("t1"),
      makeFileTab("/repo/README.md"),
    ]);

    expect(groups).toEqual({
      archiveAgentTabs: [{ tabId: "agent_a1", agentId: "a1" }],
      layoutOnlyAgentTabs: [],
      terminalTabs: [{ tabId: "terminal_t1", terminalId: "t1" }],
      otherTabs: [
        {
          tabId: "file_/repo/README.md",
          target: { kind: "file", path: "/repo/README.md" },
        },
      ],
    });
  });

  it("separates subagent tabs from agents that archive on close", () => {
    const groups = classifyBulkClosableTabs(
      [makeAgentTab("root"), makeAgentTab("child")],
      (agentId) => (agentId === "child" ? "layout-only" : "archive"),
    );

    expect(groups).toMatchObject({
      archiveAgentTabs: [{ tabId: "agent_root", agentId: "root" }],
      layoutOnlyAgentTabs: [{ tabId: "agent_child", agentId: "child" }],
    });
    expect(buildBulkCloseConfirmationMessage(groups)).toBe(
      "This will archive 1 agent(s) and close 1 tab(s).",
    );
  });

  it("describes mixed destructive bulk close operations in the confirmation copy", () => {
    const message = buildBulkCloseConfirmationMessage(
      classifyBulkClosableTabs([
        makeAgentTab("a1"),
        makeAgentTab("a2"),
        makeTerminalTab("t1"),
        makeFileTab("/repo/README.md"),
      ]),
    );

    expect(message).toBe(
      "This will archive 2 agent(s), close 1 terminal(s), and close 1 tab(s). Any running process in a closed terminal will be stopped immediately.",
    );
  });

  it("keeps terminal-only confirmations explicit about stopping running processes", () => {
    const message = buildBulkCloseConfirmationMessage(
      classifyBulkClosableTabs([makeTerminalTab("t1")]),
    );

    expect(message).toBe(
      "This will close 1 terminal(s). Any running process in a closed terminal will be stopped immediately.",
    );
  });

  it("closes plain tabs immediately, marks archive tabs pending, and closes them once closeItems reports success", async () => {
    const groups = classifyBulkClosableTabs([
      makeAgentTab("a1"),
      makeTerminalTab("t1"),
      makeTerminalTab("t2"),
      makeFileTab("/repo/README.md"),
    ]);
    const closedTabIds: string[] = [];
    const cleanupCalls: Array<{ tabId: string; target?: WorkspaceTabDescriptor["target"] }> = [];
    const response = Promise.withResolvers<CloseItemsTestResponse>();
    const closeItems = vi.fn(() => response.promise);

    const pending = closeBulkWorkspaceTabs({
      groups,
      isCurrent: () => true,
      connection: { closeItems },
      closeTab: async (tabId, action) => {
        closedTabIds.push(tabId);
        await action();
      },
      closeWorkspaceTabWithCleanup: (input) => {
        cleanupCalls.push(input);
      },
      closeLayoutOnlyAgent: async () => {},
      logLabel: "all tabs",
    });

    expect(closeItems).toHaveBeenCalledTimes(1);
    expect(closeItems).toHaveBeenCalledWith({
      agentIds: ["a1"],
      terminalIds: ["t1", "t2"],
    });
    expect(closedTabIds).toEqual([
      "terminal_t1",
      "terminal_t2",
      "file_/repo/README.md",
      "agent_a1",
    ]);
    expect(cleanupCalls).toEqual([
      { tabId: "terminal_t1", target: { kind: "terminal", terminalId: "t1" } },
      { tabId: "terminal_t2", target: { kind: "terminal", terminalId: "t2" } },
      { tabId: "file_/repo/README.md", target: { kind: "file", path: "/repo/README.md" } },
    ]);

    response.resolve({
      agents: [{ agentId: "a1", archivedAt: "2026-04-01T04:00:00.000Z" }],
      terminals: [
        { terminalId: "t1", success: true },
        { terminalId: "t2", success: false },
      ],
      requestId: "req-1",
    });
    const result = await pending;

    expect(closedTabIds).toEqual([
      "terminal_t1",
      "terminal_t2",
      "file_/repo/README.md",
      "agent_a1",
    ]);
    expect(cleanupCalls).toEqual([
      { tabId: "terminal_t1", target: { kind: "terminal", terminalId: "t1" } },
      { tabId: "terminal_t2", target: { kind: "terminal", terminalId: "t2" } },
      { tabId: "file_/repo/README.md", target: { kind: "file", path: "/repo/README.md" } },
      { tabId: "agent_a1", target: { kind: "agent", agentId: "a1" } },
    ]);
    expect(result).toEqual({
      archivedAgents: [{ agentId: "a1", archivedAt: "2026-04-01T04:00:00.000Z" }],
      failedAgentTabs: [],
      failure: null,
    });
  });

  it.each(["archive", "layout-only"] as const)(
    "does not remove the tab after losing ownership during %s",
    async (policy) => {
      const groups = classifyBulkClosableTabs([makeAgentTab("a1")], () => policy);
      const operation = Promise.withResolvers<void>();
      const started = Promise.withResolvers<void>();
      const closed: string[] = [];
      let active = true;
      const waitForRelease = async () => {
        started.resolve();
        await operation.promise;
      };
      const pending = closeBulkWorkspaceTabs({
        groups,
        isCurrent: () => active,
        connection: {
          async closeItems() {
            await waitForRelease();
            return {
              agents: [{ agentId: "a1", archivedAt: "2026-04-01T04:00:00.000Z" }],
              terminals: [],
              requestId: "req-1",
            };
          },
        },
        closeTab: async (_tabId, action) => action(),
        closeLayoutOnlyAgent: waitForRelease,
        closeWorkspaceTabWithCleanup: ({ tabId }) => {
          closed.push(tabId);
        },
        logLabel: "others",
      });
      await started.promise;
      active = false;
      operation.resolve();
      await pending;
      expect(closed).toEqual([]);
    },
  );

  it("keeps archive tabs omitted from agent.close_items.response open and reports them", async () => {
    const groups = classifyBulkClosableTabs([
      makeAgentTab("a1"),
      makeAgentTab("a2"),
      makeTerminalTab("t1"),
      makeFileTab("/repo/README.md"),
    ]);
    const closedTabIds: string[] = [];
    const cleanupCalls: Array<{ tabId: string; target?: WorkspaceTabDescriptor["target"] }> = [];
    const warn = vi.fn();
    const closeItems = vi.fn(
      async (): Promise<CloseItemsTestResponse> => ({
        agents: [{ agentId: "a1", archivedAt: "2026-04-01T04:00:00.000Z" }],
        terminals: [{ terminalId: "t1", success: true }],
        requestId: "req-1",
      }),
    );

    const result = await closeBulkWorkspaceTabs({
      groups,
      isCurrent: () => true,
      connection: { closeItems },
      closeTab: async (tabId, action) => {
        closedTabIds.push(tabId);
        await action();
      },
      closeWorkspaceTabWithCleanup: (input) => {
        cleanupCalls.push(input);
      },
      closeLayoutOnlyAgent: async () => {},
      warn,
      logLabel: "others",
    });

    expect(closeItems).toHaveBeenCalledWith({
      agentIds: ["a1", "a2"],
      terminalIds: ["t1"],
    });
    expect(closedTabIds).toEqual(["terminal_t1", "file_/repo/README.md", "agent_a1", "agent_a2"]);
    expect(cleanupCalls).toEqual([
      { tabId: "terminal_t1", target: { kind: "terminal", terminalId: "t1" } },
      { tabId: "file_/repo/README.md", target: { kind: "file", path: "/repo/README.md" } },
      { tabId: "agent_a1", target: { kind: "agent", agentId: "a1" } },
    ]);
    expect(result).toEqual({
      archivedAgents: [{ agentId: "a1", archivedAt: "2026-04-01T04:00:00.000Z" }],
      failedAgentTabs: [{ tabId: "agent_a2", agentId: "a2" }],
      failure: { kind: "omitted" },
    });
    expect(warn).toHaveBeenCalledTimes(1);
    expect(warn).toHaveBeenCalledWith(
      "[WorkspaceScreen] Bulk close did not archive all agents others",
      {
        agentIds: ["a2"],
      },
    );
  });

  it("keeps archive tabs open when the mixed closeItems RPC fails", async () => {
    const groups = classifyBulkClosableTabs([
      makeAgentTab("a1"),
      makeTerminalTab("t1"),
      makeFileTab("/repo/README.md"),
    ]);
    const closedTabIds: string[] = [];
    const cleanupCalls: Array<{ tabId: string; target?: WorkspaceTabDescriptor["target"] }> = [];
    const warn = vi.fn();
    const rpcError = new Error("rpc failed");

    const result = await closeBulkWorkspaceTabs({
      groups,
      isCurrent: () => true,
      connection: {
        closeItems: async () => {
          throw rpcError;
        },
      },
      closeTab: async (tabId, action) => {
        closedTabIds.push(tabId);
        await action();
      },
      closeWorkspaceTabWithCleanup: (input) => {
        cleanupCalls.push(input);
      },
      closeLayoutOnlyAgent: async () => {},
      warn,
      logLabel: "others",
    });

    expect(warn).toHaveBeenCalledTimes(1);
    expect(warn).toHaveBeenCalledWith("[WorkspaceScreen] Failed to bulk close tabs others", {
      error: rpcError,
    });
    expect(closedTabIds).toEqual(["terminal_t1", "file_/repo/README.md", "agent_a1"]);
    expect(cleanupCalls).toEqual([
      { tabId: "terminal_t1", target: { kind: "terminal", terminalId: "t1" } },
      { tabId: "file_/repo/README.md", target: { kind: "file", path: "/repo/README.md" } },
    ]);
    expect(result).toEqual({
      archivedAgents: [],
      failedAgentTabs: [{ tabId: "agent_a1", agentId: "a1" }],
      failure: { kind: "rejected", error: rpcError },
    });
  });

  it("keeps archive tabs open and reports a connection failure when closeItems is unavailable", async () => {
    const groups = classifyBulkClosableTabs([
      makeAgentTab("a1"),
      makeTerminalTab("t1"),
      makeFileTab("/repo/README.md"),
    ]);
    const closedTabIds: string[] = [];
    const warn = vi.fn();

    const result = await closeBulkWorkspaceTabs({
      groups,
      isCurrent: () => true,
      connection: null,
      closeTab: async (tabId, action) => {
        closedTabIds.push(tabId);
        await action();
      },
      closeWorkspaceTabWithCleanup: () => {},
      closeLayoutOnlyAgent: async () => {},
      warn,
      logLabel: "others",
    });

    expect(closedTabIds).toEqual(["terminal_t1", "file_/repo/README.md"]);
    expect(result).toEqual({
      archivedAgents: [],
      failedAgentTabs: [{ tabId: "agent_a1", agentId: "a1" }],
      failure: { kind: "connection" },
    });
    expect(warn).toHaveBeenCalledTimes(1);
    expect(warn).toHaveBeenCalledWith("[WorkspaceScreen] Failed to bulk close tabs others", {
      error: new Error("Daemon connection unavailable"),
    });
  });

  it("keeps plain terminal and passive closes unchanged without archive failures", async () => {
    const groups = classifyBulkClosableTabs([
      makeTerminalTab("t1"),
      makeFileTab("/repo/README.md"),
    ]);
    const closedTabIds: string[] = [];
    const reported = Promise.withResolvers<void>();
    const warn = vi.fn(() => reported.resolve());
    const closeItems = vi.fn(async () => {
      throw new Error("terminal rpc failed");
    });

    const result = await closeBulkWorkspaceTabs({
      groups,
      isCurrent: () => true,
      connection: { closeItems },
      closeTab: async (tabId, action) => {
        closedTabIds.push(tabId);
        await action();
      },
      closeWorkspaceTabWithCleanup: () => {},
      closeLayoutOnlyAgent: async () => {},
      warn,
      logLabel: "others",
    });
    await reported.promise;

    expect(closeItems).toHaveBeenCalledWith({ agentIds: [], terminalIds: ["t1"] });
    expect(closedTabIds).toEqual(["terminal_t1", "file_/repo/README.md"]);
    expect(result).toEqual({
      archivedAgents: [],
      failedAgentTabs: [],
      failure: null,
    });
    expect(warn).toHaveBeenCalledTimes(1);
  });

  it("closes subagent tabs without sending them to closeItems", async () => {
    const groups = classifyBulkClosableTabs(
      [makeAgentTab("root"), makeAgentTab("child")],
      (agentId) => (agentId === "child" ? "layout-only" : "archive"),
    );
    const closeItems = vi.fn(
      async (): Promise<CloseItemsTestResponse> => ({
        agents: [{ agentId: "root", archivedAt: "2026-04-01T04:00:00.000Z" }],
        terminals: [],
        requestId: "req-1",
      }),
    );
    const preparedSubagents: string[] = [];
    const cleanedTabs: string[] = [];

    const result = await closeBulkWorkspaceTabs({
      groups,
      isCurrent: () => true,
      connection: { closeItems },
      closeTab: async (_tabId, action) => action(),
      closeLayoutOnlyAgent: async (agentId) => {
        preparedSubagents.push(agentId);
      },
      closeWorkspaceTabWithCleanup: ({ tabId }) => {
        cleanedTabs.push(tabId);
      },
      logLabel: "others",
    });

    expect(closeItems).toHaveBeenCalledWith({ agentIds: ["root"], terminalIds: [] });
    expect(preparedSubagents).toEqual(["child"]);
    expect(cleanedTabs).toEqual(["agent_child", "agent_root"]);
    expect(result).toEqual({
      archivedAgents: [{ agentId: "root", archivedAt: "2026-04-01T04:00:00.000Z" }],
      failedAgentTabs: [],
      failure: null,
    });
  });
});

describe("workspace bulk close retry planning", () => {
  it("retries only failed agent tabs that are still open with an archive policy", () => {
    const failedTabs = [
      { tabId: "agent_still_open", agentId: "still_open" },
      { tabId: "agent_closed", agentId: "closed" },
      { tabId: "agent_layout_only", agentId: "layout_only" },
      { tabId: "agent_pinned", agentId: "pinned" },
      { tabId: "agent_missing", agentId: "missing" },
    ];
    const groups = planBulkCloseRetry({
      failedTabs,
      openTabs: [
        { tabId: "agent_still_open", target: { kind: "agent", agentId: "still_open" } },
        { tabId: "agent_retargeted", target: { kind: "agent", agentId: "closed" } },
        { tabId: "agent_layout_only", target: { kind: "agent", agentId: "layout_only" } },
        { tabId: "agent_pinned", target: { kind: "agent", agentId: "pinned" } },
        { tabId: "agent_missing", target: { kind: "agent", agentId: "missing" } },
      ],
      resolvePolicy: (agentId) => {
        if (agentId === "layout_only") return "layout-only";
        if (agentId === "pinned") return "non-closable";
        if (agentId === "missing") return "unavailable";
        return "archive";
      },
    });

    expect(groups).toEqual({
      archiveAgentTabs: [{ tabId: "agent_still_open", agentId: "still_open" }],
      layoutOnlyAgentTabs: [{ tabId: "agent_layout_only", agentId: "layout_only" }],
      terminalTabs: [],
      otherTabs: [],
    });
  });
});
