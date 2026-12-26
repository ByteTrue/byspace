import { describe, expect, it } from "vitest";
import type { WorkspaceLayout } from "@/stores/workspace-layout-store";
import type { WorkspaceTab, WorkspaceTabTarget } from "@/workspace-tabs/model";
import {
  WorkspaceFocusBinding,
  WorkspaceViewedTimelineBinding,
  resolveWorkspaceFocusTarget,
  type WorkspaceFocusTarget,
  type ViewedWorkspaceTimeline,
} from "./workspace-presence";

const layout: WorkspaceLayout = {
  focusedPaneId: "main",
  root: { kind: "pane", pane: { id: "main", tabIds: ["a", "hidden"], focusedTabId: "a" } },
};

const tabs: WorkspaceTab[] = [
  { tabId: "a", target: { kind: "agent", agentId: "agent-a" }, createdAt: 1 },
  { tabId: "hidden", target: { kind: "agent", agentId: "agent-b" }, createdAt: 2 },
];

function createTimelineOwner(name: string) {
  const calls: Array<{ sourceId: string; agentIds: string[] }> = [];
  const owner: ViewedWorkspaceTimeline = {
    replaceVisibleAgentIds: (sourceId, agentIds) => {
      calls.push({ sourceId, agentIds: [...agentIds] });
    },
  };
  return { name, owner, calls };
}

function createViewedInput(
  overrides: Partial<Parameters<WorkspaceViewedTimelineBinding["publish"]>[0]> = {},
) {
  const prepared: Array<{ serverId: string; agentId: string }> = [];
  const binding = new WorkspaceViewedTimelineBinding({
    prepareAgentTimeline: (serverId, agentId) => prepared.push({ serverId, agentId }),
  });
  return {
    binding,
    prepared,
    input: {
      serverId: "server-a",
      workspaceKey: "server-a:workspace-a",
      layout,
      tabs,
      routeFocused: true,
      focusedPaneOnly: false,
      previewAgentId: null,
      timelineOwner: null as ViewedWorkspaceTimeline | null,
      ...overrides,
    },
  };
}

describe("WorkspaceViewedTimelineBinding", () => {
  it("prepares and publishes the visible agents including the compact preview", () => {
    const owner = createTimelineOwner("first");
    const world = createViewedInput({
      timelineOwner: owner.owner,
      previewAgentId: "agent-preview",
    });

    world.binding.publish(world.input);
    world.binding.prepare(world.input);

    expect(world.prepared).toEqual([
      { serverId: "server-a", agentId: "agent-a" },
      { serverId: "server-a", agentId: "agent-preview" },
    ]);
    expect(owner.calls).toEqual([
      {
        sourceId: "server-a:workspace-a",
        agentIds: ["agent-a", "agent-preview"],
      },
    ]);
  });

  it("clears published agents on route blur and republishes on return", () => {
    const owner = createTimelineOwner("first");
    const world = createViewedInput({ timelineOwner: owner.owner });

    world.binding.publish(world.input);
    world.binding.prepare(world.input);
    world.binding.publish({ ...world.input, routeFocused: false });
    world.binding.prepare({ ...world.input, routeFocused: false });
    world.binding.publish(world.input);
    world.binding.prepare(world.input);

    expect(world.prepared).toEqual([
      { serverId: "server-a", agentId: "agent-a" },
      { serverId: "server-a", agentId: "agent-a" },
    ]);
    expect(owner.calls).toEqual([
      { sourceId: "server-a:workspace-a", agentIds: ["agent-a"] },
      { sourceId: "server-a:workspace-a", agentIds: [] },
      { sourceId: "server-a:workspace-a", agentIds: ["agent-a"] },
    ]);
  });

  it("clears the previous workspace source and timeline owner before publishing replacements", () => {
    const first = createTimelineOwner("first");
    const second = createTimelineOwner("second");
    const world = createViewedInput({ timelineOwner: first.owner });

    world.binding.publish(world.input);
    world.binding.publish({
      ...world.input,
      workspaceKey: "server-a:workspace-b",
    });
    world.binding.publish({
      ...world.input,
      workspaceKey: "server-a:workspace-b",
      timelineOwner: second.owner,
    });
    world.binding.publish({
      ...world.input,
      workspaceKey: "server-a:workspace-b",
      timelineOwner: null,
    });

    expect(first.calls).toEqual([
      { sourceId: "server-a:workspace-a", agentIds: ["agent-a"] },
      { sourceId: "server-a:workspace-a", agentIds: [] },
      { sourceId: "server-a:workspace-b", agentIds: ["agent-a"] },
      { sourceId: "server-a:workspace-b", agentIds: [] },
    ]);
    expect(second.calls).toEqual([
      { sourceId: "server-a:workspace-b", agentIds: ["agent-a"] },
      { sourceId: "server-a:workspace-b", agentIds: [] },
    ]);
  });

  it("clears the active source on dispose without duplicating unchanged publishes", () => {
    const owner = createTimelineOwner("first");
    const world = createViewedInput({ timelineOwner: owner.owner });

    world.binding.publish(world.input);
    world.binding.publish({ ...world.input, tabs: [...tabs] });
    world.binding.dispose();

    expect(owner.calls).toEqual([
      { sourceId: "server-a:workspace-a", agentIds: ["agent-a"] },
      { sourceId: "server-a:workspace-a", agentIds: [] },
    ]);
  });

  it("limits visible agents to the focused pane in compact/focus layouts", () => {
    const owner = createTimelineOwner("first");
    const splitLayout: WorkspaceLayout = {
      focusedPaneId: "right",
      root: {
        kind: "group",
        group: {
          id: "root",
          direction: "horizontal",
          sizes: [0.5, 0.5],
          children: [
            { kind: "pane", pane: { id: "left", tabIds: ["a"], focusedTabId: "a" } },
            { kind: "pane", pane: { id: "right", tabIds: ["b"], focusedTabId: "b" } },
          ],
        },
      },
    };
    const splitTabs: WorkspaceTab[] = [
      { tabId: "a", target: { kind: "agent", agentId: "agent-a" }, createdAt: 1 },
      { tabId: "b", target: { kind: "agent", agentId: "agent-b" }, createdAt: 2 },
    ];
    const world = createViewedInput({
      layout: splitLayout,
      tabs: splitTabs,
      focusedPaneOnly: true,
      timelineOwner: owner.owner,
    });

    world.binding.publish(world.input);
    world.binding.dispose();

    expect(owner.calls[0]).toEqual({
      sourceId: "server-a:workspace-a",
      agentIds: ["agent-b"],
    });
  });
});

function createFocusWorld() {
  const calls: Array<{ serverId: string; target: WorkspaceFocusTarget }> = [];
  const binding = new WorkspaceFocusBinding({
    setFocusedTarget: (serverId, target) => calls.push({ serverId, target }),
  });
  return { binding, calls };
}

describe("WorkspaceFocusBinding", () => {
  it("publishes the focused target while the route is focused and skips duplicate updates", () => {
    const { binding, calls } = createFocusWorld();

    binding.update({
      focused: true,
      serverId: "server-a",
      target: { agentId: "agent-a", terminalId: null },
    });
    binding.update({
      focused: true,
      serverId: "server-a",
      target: { agentId: "agent-a", terminalId: null },
    });
    binding.update({
      focused: true,
      serverId: "server-a",
      target: { agentId: null, terminalId: "terminal-a" },
    });

    expect(calls).toEqual([
      { serverId: "server-a", target: { agentId: "agent-a", terminalId: null } },
      { serverId: "server-a", target: { agentId: null, terminalId: "terminal-a" } },
    ]);
  });

  it("clears on route blur and on server switch, but does not write when mounted blurred", () => {
    const { binding, calls } = createFocusWorld();

    binding.update({
      focused: false,
      serverId: "server-a",
      target: { agentId: "agent-a", terminalId: null },
    });
    binding.update({
      focused: true,
      serverId: "server-a",
      target: { agentId: "agent-a", terminalId: null },
    });
    binding.update({
      focused: false,
      serverId: "server-a",
      target: { agentId: "agent-a", terminalId: null },
    });
    binding.update({
      focused: true,
      serverId: "server-a",
      target: { agentId: "agent-a", terminalId: null },
    });
    binding.update({
      focused: true,
      serverId: "server-b",
      target: { agentId: "agent-b", terminalId: null },
    });

    expect(calls).toEqual([
      { serverId: "server-a", target: { agentId: "agent-a", terminalId: null } },
      { serverId: "server-a", target: { agentId: null, terminalId: null } },
      { serverId: "server-a", target: { agentId: "agent-a", terminalId: null } },
      { serverId: "server-a", target: { agentId: null, terminalId: null } },
      { serverId: "server-b", target: { agentId: "agent-b", terminalId: null } },
    ]);
  });

  it("clears the active target on dispose", () => {
    const { binding, calls } = createFocusWorld();

    binding.update({
      focused: true,
      serverId: "server-a",
      target: { agentId: "agent-a", terminalId: null },
    });
    binding.dispose();
    binding.dispose();

    expect(calls).toEqual([
      { serverId: "server-a", target: { agentId: "agent-a", terminalId: null } },
      { serverId: "server-a", target: { agentId: null, terminalId: null } },
    ]);
  });
});

describe("resolveWorkspaceFocusTarget", () => {
  it("prefers the compact preview and falls back to the active tab target", () => {
    expect(
      resolveWorkspaceFocusTarget({
        previewAgentId: "agent-preview",
        activeTabTarget: { kind: "terminal", terminalId: "terminal-a" } as WorkspaceTabTarget,
      }),
    ).toEqual({ agentId: "agent-preview", terminalId: null });
    expect(
      resolveWorkspaceFocusTarget({
        previewAgentId: null,
        activeTabTarget: { kind: "terminal", terminalId: "terminal-a" },
      }),
    ).toEqual({ agentId: null, terminalId: "terminal-a" });
    expect(
      resolveWorkspaceFocusTarget({
        previewAgentId: null,
        activeTabTarget: { kind: "agent", agentId: "agent-a" },
      }),
    ).toEqual({ agentId: "agent-a", terminalId: null });
    expect(
      resolveWorkspaceFocusTarget({
        previewAgentId: null,
        activeTabTarget: { kind: "file", path: "/repo/a.ts" },
      }),
    ).toEqual({ agentId: null, terminalId: null });
  });
});
