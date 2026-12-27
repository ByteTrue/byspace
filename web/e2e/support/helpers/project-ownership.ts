interface OwnedResourceResult {
  project?: { projectId: string } | null;
  workspace?: { projectId: string } | null;
}

interface ProjectWorkspaceGitConnection {
  addProject?: (...args: unknown[]) => Promise<OwnedResourceResult>;
  createBySpaceWorktree?: (...args: unknown[]) => Promise<OwnedResourceResult>;
  createWorkspace?: (...args: unknown[]) => Promise<OwnedResourceResult>;
  removeProject(projectId: string): Promise<unknown>;
}

interface ProjectConnection {
  close(): Promise<void>;
  workspaceGit: ProjectWorkspaceGitConnection;
}

/**
 * Makes a test client own every project it creates. Closing the client removes
 * those projects first, which also terminates their workspaces and terminals.
 */
export function withProjectOwnership<Connection extends object>(
  connection: Connection,
): Connection {
  const target = connection as Connection & ProjectConnection;
  const projectIds = new Set<string>();
  let closed = false;

  async function trackProject(result: OwnedResourceResult) {
    const projectId = result.project?.projectId ?? result.workspace?.projectId;
    if (projectId) projectIds.add(projectId);
    return result;
  }

  const workspaceGit = target.workspaceGit;
  const wrappedWorkspaceGit = new Proxy(workspaceGit, {
    get(_workspaceTarget, property) {
      if (property === "addProject" && workspaceGit.addProject) {
        const addProject = workspaceGit.addProject.bind(workspaceGit);
        return async (...args: unknown[]) => trackProject(await addProject(...args));
      }
      if (property === "createWorkspace" && workspaceGit.createWorkspace) {
        const createWorkspace = workspaceGit.createWorkspace.bind(workspaceGit);
        return async (...args: unknown[]) => trackProject(await createWorkspace(...args));
      }
      if (property === "createBySpaceWorktree" && workspaceGit.createBySpaceWorktree) {
        const createBySpaceWorktree = workspaceGit.createBySpaceWorktree.bind(workspaceGit);
        return async (...args: unknown[]) => trackProject(await createBySpaceWorktree(...args));
      }
      if (property === "removeProject") {
        return async (projectId: string) => {
          const result = await workspaceGit.removeProject(projectId);
          projectIds.delete(projectId);
          return result;
        };
      }
      const value = Reflect.get(workspaceGit, property, workspaceGit);
      return typeof value === "function" ? value.bind(workspaceGit) : value;
    },
  });

  return new Proxy(connection, {
    get(_target, property) {
      if (property === "workspaceGit") {
        return wrappedWorkspaceGit;
      }
      if (property === "close") {
        return async () => {
          if (closed) return;
          closed = true;
          for (const projectId of projectIds) {
            await workspaceGit.removeProject(projectId).catch(() => undefined);
          }
          await target.close();
        };
      }
      const value = Reflect.get(target, property, target);
      return typeof value === "function" ? value.bind(target) : value;
    },
  });
}
