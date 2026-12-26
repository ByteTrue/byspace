import { isChiefEphemeralSession, isChiefMainSession } from "@/protocol/agent-labels";
import type { Agent } from "@/stores/session-store";
import type { WorkspaceTabSnapshot } from "@/stores/workspace-layout-actions";
import { isWorkspaceRootAgent } from "@/subagents/workspace-root-policy";
import { normalizeWorkspaceOpaqueId } from "@/utils/workspace-identity";

export interface WorkspaceAgentVisibility {
  activeAgentIds: Set<string>;
  autoOpenAgentIds: Set<string>;
  knownAgentIds: Set<string>;
}

function agentBelongsToWorkspace(agent: Agent, workspaceId: string): boolean {
  return normalizeWorkspaceOpaqueId(agent.workspaceId) === workspaceId;
}

function collectSessionAgentVisibility(
  sessionAgents: Iterable<Agent>,
  agentsById: Map<string, Agent>,
  workspaceId: string,
  activeAgentIds: Set<string>,
  autoOpenAgentIds: Set<string>,
  knownAgentIds: Set<string>,
): void {
  const deferredAutoOpenAgentIds: string[] = [];
  for (const agent of sessionAgents) {
    if (!agentBelongsToWorkspace(agent, workspaceId)) {
      continue;
    }
    // A throwaway Chief turn (the archiver, a Dream run, a temporary task) is deleted after its
    // turn, so it is not a conversation and must never earn a tab.
    if (isChiefEphemeralSession(agent.labels)) {
      continue;
    }
    knownAgentIds.add(agent.id);
    if (agent.archivedAt) {
      continue;
    }
    activeAgentIds.add(agent.id);
    const parentAgent = agent.parentAgentId ? agentsById.get(agent.parentAgentId) : undefined;
    if (isWorkspaceRootAgent(agent, parentAgent)) {
      if (isChiefMainSession(agent.labels)) {
        autoOpenAgentIds.add(agent.id);
      } else {
        deferredAutoOpenAgentIds.push(agent.id);
      }
    }
  }
  for (const id of deferredAutoOpenAgentIds) {
    autoOpenAgentIds.add(id);
  }
}

export function deriveWorkspaceAgentVisibility(input: {
  sessionAgents: Map<string, Agent> | undefined;
  agentDetails?: Map<string, Agent> | undefined;
  workspaceId: string | null | undefined;
}): WorkspaceAgentVisibility {
  const { sessionAgents, agentDetails } = input;
  const workspaceId = normalizeWorkspaceOpaqueId(input.workspaceId);
  if ((!sessionAgents && !agentDetails) || !workspaceId) {
    return {
      activeAgentIds: new Set<string>(),
      autoOpenAgentIds: new Set<string>(),
      knownAgentIds: new Set<string>(),
    };
  }

  const activeAgentIds = new Set<string>();
  const autoOpenAgentIds = new Set<string>();
  const knownAgentIds = new Set<string>();
  const agentsById = new Map<string, Agent>([
    ...(agentDetails?.entries() ?? []),
    ...(sessionAgents?.entries() ?? []),
  ]);
  if (sessionAgents) {
    collectSessionAgentVisibility(
      sessionAgents.values(),
      agentsById,
      workspaceId,
      activeAgentIds,
      autoOpenAgentIds,
      knownAgentIds,
    );
  }
  for (const agent of agentDetails?.values() ?? []) {
    if (agentBelongsToWorkspace(agent, workspaceId) && !isChiefEphemeralSession(agent.labels)) {
      knownAgentIds.add(agent.id);
    }
  }

  return { activeAgentIds, autoOpenAgentIds, knownAgentIds };
}

export function buildWorkspaceTabSnapshot(input: {
  agentVisibility: WorkspaceAgentVisibility;
  agentsHydrated: boolean;
  terminalsHydrated: boolean;
  knownTerminalIds: Iterable<string>;
  standaloneTerminalIds: Iterable<string>;
  hasActivePendingTerminalCreate: boolean;
  hasActivePendingDraftCreate: boolean;
}): WorkspaceTabSnapshot {
  return {
    agentsHydrated: input.agentsHydrated,
    terminalsHydrated: input.terminalsHydrated,
    activeAgentIds: input.agentVisibility.activeAgentIds,
    autoOpenAgentIds: input.agentVisibility.autoOpenAgentIds,
    knownAgentIds: input.agentVisibility.knownAgentIds,
    knownTerminalIds: input.knownTerminalIds,
    standaloneTerminalIds: input.standaloneTerminalIds,
    hasActivePendingTerminalCreate: input.hasActivePendingTerminalCreate,
    hasActivePendingDraftCreate: input.hasActivePendingDraftCreate,
  };
}

export function workspaceAgentVisibilityEqual(
  a: WorkspaceAgentVisibility,
  b: WorkspaceAgentVisibility,
): boolean {
  return (
    setsEqual(a.activeAgentIds, b.activeAgentIds) &&
    setsEqual(a.autoOpenAgentIds, b.autoOpenAgentIds) &&
    setsEqual(a.knownAgentIds, b.knownAgentIds)
  );
}

function setsEqual(a: Set<string>, b: Set<string>): boolean {
  if (a.size !== b.size) {
    return false;
  }
  for (const item of a) {
    if (!b.has(item)) {
      return false;
    }
  }
  return true;
}

// Prune agent tabs that are no longer active once agents are hydrated.
// Archived agents get pruned so that archiving on one connection closes the tab on all connections.
export function shouldPruneWorkspaceAgentTab(input: {
  agentId: string;
  agentsHydrated: boolean;
  activeAgentIds: Set<string>;
}): boolean {
  if (!input.agentId.trim()) {
    return false;
  }
  if (!input.agentsHydrated) {
    return false;
  }
  return !input.activeAgentIds.has(input.agentId);
}
