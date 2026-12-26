import type { WorkspaceLayout } from "@/stores/workspace-layout-store";
import type { WorkspaceTab, WorkspaceTabTarget } from "@/workspace-tabs/model";
import { selectVisibleAgentIds } from "./visible-agent-ids";

export interface ViewedWorkspaceTimeline {
  replaceVisibleAgentIds(sourceId: string, agentIds: string[]): void;
}

export interface WorkspaceViewedTimelinePorts {
  prepareAgentTimeline(serverId: string, agentId: string): void;
}

export interface WorkspaceViewedTimelineInput {
  serverId: string;
  workspaceKey: string | null;
  layout: WorkspaceLayout | null;
  tabs: WorkspaceTab[];
  routeFocused: boolean;
  focusedPaneOnly: boolean;
  previewAgentId: string | null;
  timelineOwner: ViewedWorkspaceTimeline | null;
}

export function selectWorkspaceVisibleAgentIds(input: {
  layout: WorkspaceLayout | null;
  tabs: WorkspaceTab[];
  routeFocused: boolean;
  focusedPaneOnly: boolean;
  previewAgentId: string | null;
}): string[] {
  const visibleTabAgentIds = selectVisibleAgentIds({
    layout: input.layout,
    tabs: input.tabs,
    routeFocused: input.routeFocused,
    focusedPaneOnly: input.focusedPaneOnly,
  });
  if (input.previewAgentId && !visibleTabAgentIds.includes(input.previewAgentId)) {
    return [...visibleTabAgentIds, input.previewAgentId];
  }
  return visibleTabAgentIds;
}

function sameAgentIds(left: readonly string[], right: readonly string[]): boolean {
  return left.length === right.length && left.every((agentId, index) => agentId === right[index]);
}

export class WorkspaceViewedTimelineBinding {
  private lastPreparedServerId: string | null = null;
  private lastPreparedAgentIds: string[] = [];
  private activeOwner: ViewedWorkspaceTimeline | null = null;
  private activeWorkspaceKey: string | null = null;
  private publishedAgentIds: string[] = [];

  constructor(private readonly ports: WorkspaceViewedTimelinePorts) {}

  publish(input: WorkspaceViewedTimelineInput): string[] {
    const visibleAgentIds = selectWorkspaceVisibleAgentIds(input);
    const nextOwner = input.timelineOwner;
    const nextWorkspaceKey = input.workspaceKey;
    const ownerChanged = this.activeOwner !== nextOwner;
    const workspaceChanged = this.activeWorkspaceKey !== nextWorkspaceKey;
    if (ownerChanged || workspaceChanged) {
      this.clearPublished();
    }
    if (!nextOwner || !nextWorkspaceKey) {
      return visibleAgentIds;
    }
    if (
      this.activeOwner === nextOwner &&
      this.activeWorkspaceKey === nextWorkspaceKey &&
      sameAgentIds(this.publishedAgentIds, visibleAgentIds)
    ) {
      return visibleAgentIds;
    }
    nextOwner.replaceVisibleAgentIds(nextWorkspaceKey, visibleAgentIds);
    this.activeOwner = nextOwner;
    this.activeWorkspaceKey = nextWorkspaceKey;
    this.publishedAgentIds = [...visibleAgentIds];
    return visibleAgentIds;
  }

  prepare(input: WorkspaceViewedTimelineInput): void {
    const visibleAgentIds = selectWorkspaceVisibleAgentIds(input);
    if (
      this.lastPreparedServerId === input.serverId &&
      sameAgentIds(this.lastPreparedAgentIds, visibleAgentIds)
    ) {
      return;
    }
    this.lastPreparedServerId = input.serverId;
    this.lastPreparedAgentIds = [...visibleAgentIds];
    for (const agentId of visibleAgentIds) {
      this.ports.prepareAgentTimeline(input.serverId, agentId);
    }
  }

  dispose(): void {
    this.clearPublished();
  }

  private clearPublished(): void {
    if (this.activeOwner && this.activeWorkspaceKey) {
      this.activeOwner.replaceVisibleAgentIds(this.activeWorkspaceKey, []);
    }
    this.activeOwner = null;
    this.activeWorkspaceKey = null;
    this.publishedAgentIds = [];
  }
}

export interface WorkspaceFocusTarget {
  agentId: string | null;
  terminalId: string | null;
}

export interface WorkspaceFocusPorts {
  setFocusedTarget(serverId: string, target: WorkspaceFocusTarget): void;
}

export interface WorkspaceFocusInput {
  focused: boolean;
  serverId: string;
  target: WorkspaceFocusTarget;
}

function sameFocusTarget(left: WorkspaceFocusTarget, right: WorkspaceFocusTarget): boolean {
  return left.agentId === right.agentId && left.terminalId === right.terminalId;
}

export class WorkspaceFocusBinding {
  private activeServerId: string | null = null;
  private activeTarget: WorkspaceFocusTarget | null = null;

  constructor(private readonly ports: WorkspaceFocusPorts) {}

  update(input: WorkspaceFocusInput): void {
    if (!input.focused) {
      this.clear();
      return;
    }
    if (this.activeServerId !== null && this.activeServerId !== input.serverId) {
      this.clear();
    }
    if (
      this.activeServerId === input.serverId &&
      this.activeTarget &&
      sameFocusTarget(this.activeTarget, input.target)
    ) {
      return;
    }
    this.activeServerId = input.serverId;
    this.activeTarget = { ...input.target };
    this.ports.setFocusedTarget(input.serverId, { ...input.target });
  }

  dispose(): void {
    this.clear();
  }

  private clear(): void {
    if (this.activeServerId === null) {
      return;
    }
    const serverId = this.activeServerId;
    this.activeServerId = null;
    this.activeTarget = null;
    this.ports.setFocusedTarget(serverId, { agentId: null, terminalId: null });
  }
}

export function resolveWorkspaceFocusTarget(input: {
  previewAgentId: string | null;
  activeTabTarget: WorkspaceTabTarget | null;
}): WorkspaceFocusTarget {
  if (input.previewAgentId) {
    return { agentId: input.previewAgentId, terminalId: null };
  }
  if (input.activeTabTarget?.kind === "agent") {
    return { agentId: input.activeTabTarget.agentId, terminalId: null };
  }
  if (input.activeTabTarget?.kind === "terminal") {
    return { agentId: null, terminalId: input.activeTabTarget.terminalId };
  }
  return { agentId: null, terminalId: null };
}
