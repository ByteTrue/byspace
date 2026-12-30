import path from "node:path";
import { readFileSync } from "node:fs";
import type {
  AgentSkillSelection,
  AgentSkillTargets,
  AgentSkillsSaveResult,
  AgentSkillsStatus,
  SessionOutboundMessage,
} from "@/protocol/messages";
import type { SchedulesClient } from "@/daemon/daemon-connection";
import type { TerminalActivity } from "@/protocol/terminal-activity";
import { connectToDaemon } from "./daemon-connection-loader";
import { withProjectOwnership } from "./project-ownership";
import { createTempDirectory, createTempGitRepo } from "./workspace";

export interface SeedWorkspaceDescriptor {
  id: string;
  name: string;
  projectId: string;
  projectDisplayName: string;
  projectRootPath: string;
  workspaceDirectory: string;
  diffStat: { additions: number; deletions: number } | null;
  labels?: string[];
}

interface SeedProjectDescriptor {
  projectId: string;
  projectKey?: string;
}

/**
 * The general-purpose E2E daemon client used to seed and drive state out of
 * band (workspaces, agents, terminals) while the UI is exercised through the
 * browser. Domain-specific helpers wrap it for their own flows; specs should
 * prefer those wrappers over reaching for this client directly.
 */
export interface SeedDaemonConnection {
  connect(): Promise<void>;
  close(): Promise<void>;
  subscribeRawMessages(handler: (message: SessionOutboundMessage) => void): () => void;
  schedules: Pick<
    SchedulesClient,
    | "scheduleCreate"
    | "scheduleInspect"
    | "scheduleUpdate"
    | "scheduleDelete"
    | "scheduleList"
    | "schedulePause"
    | "scheduleLogs"
  >;
  workspaceGit: {
    addProject(cwd: string): Promise<{
      project: {
        projectId: string;
        projectKey?: string;
        projectDisplayName: string;
        projectRootPath: string;
      } | null;
      error: string | null;
    }>;
    removeProject(projectId: string): Promise<{ removedWorkspaceIds: string[] }>;
    renameProject(projectId: string, customName: string | null): Promise<void>;
    fetchWorkspaces(options?: { filter?: { projectId?: string } }): Promise<{
      entries: SeedWorkspaceDescriptor[];
    }>;
    setWorkspacePinned(workspaceId: string, pinned: boolean): Promise<{ pinnedAt: string | null }>;
    clearWorkspaceAttention(workspaceId: string): Promise<void>;
    setWorkspaceLabel(input: {
      workspaceId: string;
      label: { name: string; color: "red" };
      assigned: boolean;
    }): Promise<unknown>;
    listProjects(): Promise<{ projects: SeedProjectDescriptor[] }>;
    createWorkspace(input: {
      source:
        | { kind: "directory"; path: string; projectId?: string }
        | {
            kind: "worktree";
            cwd?: string;
            projectId?: string;
            action?: "branch-off" | "checkout";
            refName?: string;
            baseBranch?: string;
            branchName?: string;
            githubPrNumber?: number;
            worktreeSlug?: string;
          };
    }): Promise<{
      workspace: SeedWorkspaceDescriptor | null;
      error: string | null;
      errorCode?: string | null;
      existingWorkspaceId?: string | null;
    }>;
    archiveWorkspace(workspaceId: string): Promise<{ error: string | null }>;
    /**
     * Force the daemon to recompute its git snapshot and diff for a checkout,
     * mirroring the UI's manual refresh. Tests use this to make an out-of-band
     * working-tree write authoritative before asserting on it in the UI, instead
     * of racing the filesystem watcher's debounce.
     */
    checkoutRefresh(cwd: string): Promise<{ success: boolean; error: unknown }>;
  };
  terminal: {
    createTerminal(
      cwd: string,
      name?: string,
      requestId?: string,
      options?: { agentId?: string; command?: string; args?: string[]; workspaceId?: string },
    ): Promise<{
      terminal: {
        id: string;
        name: string;
        cwd: string;
        activity?: TerminalActivity | null;
      } | null;
      error: string | null;
    }>;
    listTerminals(
      cwd?: string,
      requestId?: string,
      options?: { workspaceId?: string },
    ): Promise<{
      terminals: Array<{
        id: string;
        name: string;
        cwd: string;
        title?: string;
        activity?: TerminalActivity | null;
      }>;
      error?: string | null;
    }>;
    subscribeTerminal(
      terminalId: string,
    ): Promise<{ terminalId: string; slot: number; error: null } | { error: string }>;
    sendTerminalInput(
      terminalId: string,
      message:
        | { type: "input"; data: string }
        | { type: "resize"; rows: number; cols: number; intent?: "claim" | "update" },
    ): void;
    captureTerminal(
      terminalId: string,
      options?: { start?: number; end?: number; stripAnsi?: boolean },
    ): Promise<{ terminalId: string; lines: string[]; totalLines: number; requestId: string }>;
    onTerminalStreamEvent(
      handler: (event: { terminalId: string; type: string; data?: Uint8Array }) => void,
    ): () => void;
    killTerminal(terminalId: string): Promise<{ error: string | null }>;
  };
  agent: {
    getAgentSkillsStatus(): Promise<AgentSkillsStatus>;
    saveAgentSkillsSelection(
      selection: AgentSkillSelection,
      targets?: AgentSkillTargets,
      confirmedRemovals?: readonly string[],
    ): Promise<AgentSkillsSaveResult>;
    createAgent(options: {
      provider: string;
      cwd: string;
      workspaceId?: string;
      title?: string;
      modeId?: string;
      model?: string;
      thinkingOptionId?: string;
      featureValues?: Record<string, unknown>;
      initialPrompt?: string;
      labels?: Record<string, string>;
    }): Promise<{ id: string; status: string }>;
    fetchAgents(options?: { scope?: "active" }): Promise<{
      entries: Array<{
        agent: {
          id: string;
          provider: string;
          cwd: string;
          workspaceId?: string;
          model: string | null;
          currentModeId: string | null;
          status: string;
          title?: string | null;
        };
      }>;
    }>;
    fetchRecentProviderSessions(options: {
      cwd: string;
      providers: string[];
      limit: number;
    }): Promise<{
      entries: Array<{
        providerId: string;
        providerHandleId: string;
        cwd: string;
        firstPromptPreview?: string | null;
      }>;
    }>;
    updateAgent(
      agentId: string,
      updates: { name?: string; labels?: Record<string, string> },
    ): Promise<void>;
    setAgentMode(agentId: string, modeId: string): Promise<unknown>;
    waitForAgentUpsert(
      agentId: string,
      predicate: (snapshot: { status: string }) => boolean,
      timeout?: number,
    ): Promise<{ status: string }>;
    cancelAgent(agentId: string): Promise<void>;
    sendAgentMessage(agentId: string, text: string): Promise<void>;
    waitForFinish(
      agentId: string,
      timeout?: number,
    ): Promise<{ status: string; final?: { lastError?: string | null } | null }>;
    archiveAgent(agentId: string): Promise<{ archivedAt: string }>;
    refreshAgent(agentId: string): Promise<unknown>;
    fetchAgent(options: {
      agentId: string;
    }): Promise<{ agent: { id: string; archivedAt?: string | null } } | null>;
    fetchAgentHistory(options?: {
      page?: { limit: number };
    }): Promise<{ entries: Array<{ agent: { id: string } }> }>;
  };
  mcp: {
    getLastServerInfoMessage(): {
      features?: {
        projectAdd?: boolean;
        workspaceRecovery?: boolean;
        workspaceMarkUnread?: boolean;
      } | null;
    } | null;
  };
}

export async function connectSeedConnection(options?: {
  port?: number;
  password?: string;
  /** Use only with a private host whose teardown removes its entire BYSPACE_HOME. */
  projectOwnership?: "client" | "host";
}): Promise<SeedDaemonConnection> {
  const connection = await connectToDaemon<SeedDaemonConnection>({
    connectionIdPrefix: "seed",
    appVersion: loadAppVersion(),
    port: options?.port,
    password: options?.password,
  });
  return options?.projectOwnership === "host" ? connection : withProjectOwnership(connection);
}

/**
 * A temp project opened as a workspace, with a seed client connected to drive
 * it out of band. `cleanup` closes the client and removes the project. This is
 * the canonical bootstrap for specs that need a real workspace plus daemon
 * access; domain helpers (e.g. mock-agent) build on it rather than re-rolling
 * the trio. `repoPath` is the project root on disk (git repo or plain dir).
 */
export interface SeededWorkspace {
  connection: SeedDaemonConnection;
  repoPath: string;
  workspaceId: string;
  workspaceName: string;
  workspaceDirectory: string;
  /** Host-local identity used by daemon project operations. */
  projectId: string;
  /** Opaque cross-host key used by grouped project UI. */
  projectKey: string;
  /** Project label the UI shows (owner/repo for known remotes, else basename). */
  projectDisplayName: string;
  cleanup(): Promise<void>;
}

export async function seedWorkspace(options: {
  repoPrefix: string;
  port?: number;
  password?: string;
  /** Repo fixture options; only applies to git projects (the default). */
  repo?: Parameters<typeof createTempGitRepo>[1];
  /** Set to false to seed a plain non-git directory instead of a git repo. */
  git?: boolean;
}): Promise<SeededWorkspace> {
  const project =
    options.git === false
      ? await createTempDirectory(options.repoPrefix)
      : await createTempGitRepo(options.repoPrefix, options.repo);
  const connection = await connectSeedConnection({
    port: options.port,
    password: options.password,
  });
  try {
    const created = await connection.workspaceGit.createWorkspace({
      source: { kind: "directory", path: project.path },
    });
    if (!created.workspace) {
      throw new Error(created.error ?? `Failed to create workspace ${project.path}`);
    }
    const workspace = created.workspace;
    const listed = await connection.workspaceGit.listProjects();
    const descriptor = listed.projects.find((item) => item.projectId === workspace.projectId);
    if (!descriptor?.projectKey) {
      throw new Error(`Created project ${workspace.projectId} has no project key`);
    }
    return {
      connection,
      repoPath: project.path,
      workspaceId: workspace.id,
      workspaceName: workspace.name,
      workspaceDirectory: workspace.workspaceDirectory,
      projectId: workspace.projectId,
      projectKey: descriptor.projectKey,
      projectDisplayName: workspace.projectDisplayName,
      cleanup: async () => {
        await connection.workspaceGit.removeProject(workspace.projectId).catch(() => undefined);
        await connection.close().catch(() => undefined);
        await project.cleanup().catch(() => undefined);
      },
    };
  } catch (error) {
    await connection.close().catch(() => undefined);
    await project.cleanup().catch(() => undefined);
    throw error;
  }
}

/**
 * Resolves the daemon project id for a directory the UI already registered.
 *
 * A sidebar project row's `data-testid` is keyed by the project *view key*, which for an
 * equivalence view is the project key — not the daemon project id. Passing that suffix to
 * `removeProject` rejects, and cleanup written as `.catch(() => undefined)` hides the failure,
 * leaving the project on the worker's daemon for every later spec file to trip over.
 *
 * `project.add.request` is find-or-create (`findOrCreateProjectForDirectory`), so asking again
 * for a path the UI already added returns the existing record rather than creating a second one.
 */
export async function resolveProjectId(
  connection: SeedDaemonConnection,
  projectPath: string,
): Promise<string> {
  const lookup = await connection.workspaceGit.addProject(projectPath);
  const projectId = lookup.project?.projectId;
  if (!projectId) {
    throw new Error(lookup.error ?? `Could not resolve project id for ${projectPath}`);
  }
  return projectId;
}

function loadAppVersion(): string {
  const packageJsonPath = path.resolve(import.meta.dirname, "../../../package.json");
  const packageJson = JSON.parse(readFileSync(packageJsonPath, "utf8")) as { version?: unknown };
  if (typeof packageJson.version !== "string" || packageJson.version.length === 0) {
    throw new Error(`Missing app version in ${packageJsonPath}`);
  }
  return packageJson.version;
}
