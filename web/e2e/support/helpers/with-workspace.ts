import { execSync } from "node:child_process";
import path from "node:path";
import type { Page } from "@playwright/test";
import { waitForTabBar } from "./launcher";
import { selectWorkspaceInSidebar } from "./sidebar";
import { createTempGitRepo, resolveTempRoot } from "./workspace";
import {
  connectWorkspaceSetupConnection,
  openHomeWithProject,
  type WorkspaceSetupDaemonConnection,
} from "./workspace-setup";

export interface CreatedWorkspace {
  workspaceId: string;
  repoPath: string;
  navigateTo(): Promise<void>;
}

export interface WithWorkspaceOptions {
  worktree?: boolean;
  prefix?: string;
  prepareRepo?: (repoPath: string) => void;
}

export type WithWorkspace = (options?: WithWorkspaceOptions) => Promise<CreatedWorkspace>;

interface WorktreeRecord {
  repoPath: string;
  worktreePath: string;
}

export interface WithWorkspaceHandle {
  withWorkspace: WithWorkspace;
  cleanup: () => Promise<void>;
}

export function createWithWorkspace(page: Page): WithWorkspaceHandle {
  let connection: WorkspaceSetupDaemonConnection | null = null;
  const repos: Array<{ cleanup: () => Promise<void> }> = [];
  const worktrees: WorktreeRecord[] = [];
  const projectIds = new Set<string>();

  const withWorkspace: WithWorkspace = async (options) => {
    if (!connection) {
      connection = await connectWorkspaceSetupConnection();
    }
    const prefix = options?.prefix ?? (options?.worktree ? "wt-" : "ws-");
    const repo = await createTempGitRepo(prefix);
    repos.push(repo);
    options?.prepareRepo?.(repo.path);

    let workspacePath = repo.path;
    let projectId: string | undefined;
    if (options?.worktree) {
      const tempRoot = await resolveTempRoot();
      workspacePath = path.join(
        tempRoot,
        `byspace-wt-${Date.now()}-${Math.random().toString(36).slice(2)}`,
      );
      const branchName = `byspace-wt-${Date.now()}`;
      execSync(
        `git worktree add ${JSON.stringify(workspacePath)} -b ${JSON.stringify(branchName)} main`,
        { cwd: repo.path, stdio: "ignore" },
      );
      worktrees.push({ repoPath: repo.path, worktreePath: workspacePath });
      // Register the parent project so the sidebar lists it before we navigate.
      const added = await connection.workspaceGit.addProject(repo.path);
      if (!added.project) {
        throw new Error(added.error ?? `Failed to add project ${repo.path}`);
      }
      projectId = added.project.projectId;
      projectIds.add(projectId);
    }

    const created = await connection.workspaceGit.createWorkspace({
      source: { kind: "directory", path: workspacePath, ...(projectId ? { projectId } : {}) },
    });
    if (!created.workspace) {
      throw new Error(created.error ?? `Failed to create workspace ${workspacePath}`);
    }
    const workspaceId = created.workspace.id;
    projectIds.add(created.workspace.projectId);

    return {
      workspaceId,
      repoPath: workspacePath,
      navigateTo: async () => {
        await openHomeWithProject(page, repo.path);
        await selectWorkspaceInSidebar(page, workspaceId);
        await waitForTabBar(page);
      },
    };
  };

  return {
    withWorkspace,
    cleanup: async () => {
      if (connection) {
        for (const projectId of projectIds) {
          await connection.workspaceGit.removeProject(projectId).catch(() => undefined);
        }
      }
      for (const { repoPath, worktreePath } of worktrees) {
        try {
          execSync(`git worktree remove ${JSON.stringify(worktreePath)} --force`, {
            cwd: repoPath,
            stdio: "ignore",
          });
        } catch {
          // Best-effort cleanup so the original test failure is preserved.
        }
      }
      // Release the daemon's hold on the fixture directories before deleting them.
      // While this client is open the daemon still has a watcher on each repo, and
      // on Windows an open handle makes rmdir fail EBUSY. repo.cleanup() retries on
      // top of this for the handles the daemon has not dropped yet.
      if (connection) {
        await connection.close().catch(() => undefined);
        connection = null;
      }
      for (const repo of repos) {
        await repo.cleanup();
      }
    },
  };
}
