import type { AggregatedAgent } from "@/hooks/use-aggregated-agents";
import {
  deriveProjectDisplayName,
  deriveProjectName,
} from "@/runtime/directory-sync/agent-grouping";

export interface ArchivedWorkspace {
  /** Composite `${serverId}:${workspaceId}` — workspace IDs are only unique per host. */
  key: string;
  serverId: string;
  workspaceId: string;
  name: string;
  projectKey: string;
  projectName: string;
  branch: string | null;
  cwd: string;
  /** Latest `archivedAt` across the workspace's agents. */
  archivedAt: Date;
  /** The workspace's agents, most-recently-active first. */
  agents: AggregatedAgent[];
}

function readWorkspaceName(agent: AggregatedAgent): string {
  const named = agent.projectPlacement?.workspaceName?.trim();
  if (named) {
    return named;
  }
  const branch = agent.projectPlacement?.checkout.currentBranch?.trim();
  if (branch) {
    return branch;
  }
  return deriveProjectName(agent.cwd);
}

function findLatestArchivedAt(bucket: readonly AggregatedAgent[]): Date | null {
  let archivedAt: Date | null = null;
  for (const agent of bucket) {
    if (agent.archivedAt && (!archivedAt || agent.archivedAt > archivedAt)) {
      archivedAt = agent.archivedAt;
    }
  }
  return archivedAt;
}

function toArchivedWorkspace(
  key: string,
  bucket: readonly AggregatedAgent[],
): ArchivedWorkspace | null {
  const archivedAt = findLatestArchivedAt(bucket);
  if (!archivedAt) {
    return null;
  }
  const agents = [...bucket].sort(
    (a, b) => b.lastActivityAt.getTime() - a.lastActivityAt.getTime(),
  );
  const lead = agents[0];
  const workspaceId = lead?.workspaceId?.trim();
  if (!lead || !workspaceId) {
    return null;
  }
  const projectKey = lead.projectPlacement?.projectKey ?? deriveProjectName(lead.cwd);
  const projectName = deriveProjectDisplayName({
    projectKey,
    projectName: lead.projectPlacement?.projectName ?? projectKey,
  });
  return {
    key,
    serverId: lead.serverId,
    workspaceId,
    name: readWorkspaceName(lead),
    projectKey,
    projectName,
    branch: lead.projectPlacement?.checkout.currentBranch ?? null,
    cwd: lead.cwd,
    archivedAt,
    agents,
  };
}

/**
 * Folds an agent history stream into archived workspaces, newest archive first.
 */
export function groupArchivedWorkspaces(input: {
  agents: readonly AggregatedAgent[];
  activeIds: ReadonlyMap<string, ReadonlySet<string>>;
}): ArchivedWorkspace[] {
  const byKey = new Map<string, AggregatedAgent[]>();

  for (const agent of input.agents) {
    const workspaceId = agent.workspaceId?.trim();
    if (!workspaceId || input.activeIds.get(agent.serverId)?.has(workspaceId)) {
      continue;
    }
    const key = `${agent.serverId}:${workspaceId}`;
    const bucket = byKey.get(key);
    if (bucket) {
      bucket.push(agent);
    } else {
      byKey.set(key, [agent]);
    }
  }

  const workspaces: ArchivedWorkspace[] = [];
  for (const [key, bucket] of byKey) {
    const workspace = toArchivedWorkspace(key, bucket);
    if (workspace) {
      workspaces.push(workspace);
    }
  }

  return workspaces.sort((a, b) => b.archivedAt.getTime() - a.archivedAt.getTime());
}
