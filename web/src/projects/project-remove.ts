import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
export interface ProjectRemoveTarget {
  serverId: string;
  projectId: string;
}

export type ProjectRemoveOutcome =
  | { kind: "removed"; serverIds: string[] }
  | { kind: "host_disconnected"; serverIds: string[] }
  | { kind: "failed"; serverIds: string[] };

type ProjectRemoveConnection = Pick<WorkspaceGitClient, "removeProject">;

export async function removeProjectFromHosts(input: {
  targets: readonly ProjectRemoveTarget[];
  getDaemonConnection: (serverId: string) => ProjectRemoveConnection | null;
}): Promise<ProjectRemoveOutcome> {
  const connections: Array<{
    serverId: string;
    projectId: string;
    connection: ProjectRemoveConnection;
  }> = [];
  const disconnectedServerIds: string[] = [];

  for (const target of input.targets) {
    const connection = input.getDaemonConnection(target.serverId);
    if (!connection) {
      disconnectedServerIds.push(target.serverId);
      continue;
    }
    connections.push({ serverId: target.serverId, projectId: target.projectId, connection });
  }

  if (disconnectedServerIds.length > 0) {
    return { kind: "host_disconnected", serverIds: disconnectedServerIds };
  }

  const results = await Promise.allSettled(
    connections.map(async ({ connection, projectId }) => {
      await connection.removeProject(projectId);
    }),
  );
  const failedServerIds: string[] = [];
  for (const [index, result] of results.entries()) {
    if (result.status === "rejected") {
      const failed = connections[index];
      if (failed) {
        failedServerIds.push(failed.serverId);
      }
    }
  }

  if (failedServerIds.length > 0) {
    return { kind: "failed", serverIds: failedServerIds };
  }

  return { kind: "removed", serverIds: connections.map((entry) => entry.serverId) };
}
