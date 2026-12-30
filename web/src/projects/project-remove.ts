import { isHomeProjectViewKey } from "@/chief/home-workspace";
import type { ArchiveImpact, WorkspaceGitClient } from "@/daemon/daemon-connection";
import type { DaemonPermission } from "@/protocol/daemon-permissions";

export function canRemoveProjectInSettings(
  projectViewKey: string,
  permissions: readonly DaemonPermission[] | undefined,
): boolean {
  if (isHomeProjectViewKey(projectViewKey)) return false;
  return permissions === undefined || permissions.includes("workspace.manage");
}

export interface ProjectRemoveTarget {
  serverId: string;
  projectId: string;
}

export type ProjectReview = ProjectRemoveTarget & { impact: ArchiveImpact };
export type ProjectRemoveOutcome =
  | {
      kind: "canceled" | "removed" | "host_disconnected" | "inspection_failed" | "changed";
      serverIds: string[];
    }
  | { kind: "failed"; serverIds: string[]; removed: string[]; incomplete: string[] }
  | { kind: "incomplete"; serverIds: string[] };

interface ProjectRemoveConnection {
  readonly isConnected: boolean;
  readonly workspaceGit: Pick<WorkspaceGitClient, "removeProject" | "previewProjectRemoval">;
}

export async function removeProjectFromHosts(input: {
  targets: readonly ProjectRemoveTarget[];
  getDaemonConnection: (serverId: string) => ProjectRemoveConnection | null;
  confirm: (reviews: ProjectReview[]) => Promise<boolean>;
}): Promise<ProjectRemoveOutcome> {
  const hosts: Array<ProjectRemoveTarget & { connection: ProjectRemoveConnection }> = [];
  const disconnected: string[] = [];
  for (const target of input.targets) {
    const connection = input.getDaemonConnection(target.serverId);
    if (connection?.isConnected) hosts.push({ ...target, connection });
    else disconnected.push(target.serverId);
  }
  if (disconnected.length) return { kind: "host_disconnected", serverIds: disconnected };

  async function inspect({
    connection,
    projectId,
    serverId,
  }: (typeof hosts)[number]): Promise<ProjectReview> {
    const impact = await connection.workspaceGit.previewProjectRemoval(projectId);
    return { serverId, projectId, impact };
  }
  let reviews: ProjectReview[];
  try {
    reviews = await Promise.all(hosts.map(inspect));
  } catch {
    return { kind: "inspection_failed", serverIds: [] };
  }
  if (!(await input.confirm(reviews))) return { kind: "canceled", serverIds: [] };

  // All hosts must still agree before the first commit. Each host then
  // repeats its check under its own lifecycle reservations.
  try {
    if (hosts.length > 1) {
      const latest = await Promise.all(hosts.map(inspect));
      if (latest.some((r, i) => r.impact.revision !== reviews[i]?.impact.revision))
        return { kind: "changed", serverIds: [] };
    }
  } catch {
    return { kind: "inspection_failed", serverIds: [] };
  }
  const lost = hosts.filter(
    (h) => !h.connection.isConnected || input.getDaemonConnection(h.serverId) !== h.connection,
  );
  if (lost.length) return { kind: "host_disconnected", serverIds: lost.map((h) => h.serverId) };
  const results = await Promise.allSettled(
    hosts.map(async (h, i) => {
      const review = reviews[i];
      if (!review) throw new Error("Missing project removal preview");
      return h.connection.workspaceGit.removeProject(
        h.projectId,
        undefined,
        review.impact.revision,
      );
    }),
  );
  const removed: string[] = [],
    failed: string[] = [],
    incomplete: string[] = [];
  for (const [i, h] of hosts.entries()) {
    const result = results[i];
    if (result?.status === "fulfilled") {
      removed.push(h.serverId);
      if (result.value.cleanupIncomplete) incomplete.push(h.serverId);
    } else failed.push(h.serverId);
  }
  if (failed.length) return { kind: "failed", serverIds: failed, removed, incomplete };
  if (incomplete.length) return { kind: "incomplete", serverIds: incomplete };
  return { kind: "removed", serverIds: removed };
}
