import { getHostRuntimeStore } from "@/runtime/host-runtime";
import {
  clearWorkspaceArchivePending,
  markWorkspaceArchivePending,
  markWorkspaceArchiveUndoPending,
  isWorkspaceArchiveIntentCurrent,
  settleWorkspaceArchiveIntent,
  type WorkspaceArchiveIntent,
} from "@/contexts/session-workspace-upserts";
import {
  useSessionStore,
  type WorkspaceDescriptor,
  type Agent,
  type ProjectDescriptor,
} from "@/stores/session-store";
import { queryClient } from "@/data/query-client";
import { agentHistoryQueryKey, allAgentHistoryQueryRootKey } from "@/hooks/agent-history-query-key";
import { resolveWorkspaceMapKeyByIdentity } from "@/utils/workspace-identity";
import { i18n } from "@/i18n/i18next";
import type { SessionOutboundMessage } from "@/protocol/messages";

type ArchivePayload = Extract<
  SessionOutboundMessage,
  { type: "archive_workspace_response" }
>["payload"];
type UndoPayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.archive.undo.response" }
>["payload"];

export interface WorkspaceArchiveTarget {
  serverId: string;
  workspaceId: string;
}

export type WorkspaceDirectoryLeftBehind = NonNullable<ArchivePayload["directoryLeftBehind"]>;

export function formatDirectoryLeftBehindMessage(directory: WorkspaceDirectoryLeftBehind): string {
  return i18n.t("sidebar.workspace.toasts.archivedDirectoryLeftBehind", {
    path: directory.path,
    reason: directory.reason,
  });
}

export interface WorkspaceArchiveConnection {
  archiveWorkspace: (
    workspaceId: string,
    requestId?: string,
    options?: { force?: boolean },
  ) => Promise<
    Pick<ArchivePayload, "requiresConfirmation" | "canceled" | "error" | "directoryLeftBehind">
  >;
}

export interface WorkspaceArchiveUndoConnection extends WorkspaceArchiveConnection {
  undoWorkspaceArchive: (
    workspaceId: string,
    requestId?: string,
  ) => Promise<Pick<UndoPayload, "accepted" | "error">>;
}

export interface OptimisticWorkspaceArchiveSnapshot {
  workspace: WorkspaceDescriptor | null;
  project: ProjectDescriptor | null;
  agents: Agent[];
  intent: WorkspaceArchiveIntent;
  revision: object;
}

export type WorkspaceArchiveOutcome =
  | { status: "archived"; directoryLeftBehind: WorkspaceDirectoryLeftBehind | null }
  | { status: "canceled" };

const revisions = new Map<string, object>();
function archiveKey(workspace: WorkspaceArchiveTarget): string {
  return JSON.stringify([workspace.serverId, workspace.workspaceId]);
}

export function isWorkspaceListed(workspace: WorkspaceArchiveTarget): boolean {
  return (
    useSessionStore
      .getState()
      .sessions[workspace.serverId]?.workspaces.has(workspace.workspaceId) === true
  );
}

export function isWorkspaceArchiveCurrent(
  workspace: WorkspaceArchiveTarget,
  snapshot: OptimisticWorkspaceArchiveSnapshot,
): boolean {
  return revisions.get(archiveKey(workspace)) === snapshot.revision;
}

export function releaseWorkspaceArchive(
  workspace: WorkspaceArchiveTarget,
  snapshot: OptimisticWorkspaceArchiveSnapshot,
): void {
  const key = archiveKey(workspace);
  if (revisions.get(key) === snapshot.revision) revisions.delete(key);
}

/** A daemon refusal restores the row; a transport failure needs authoritative reconciliation. */
export class WorkspaceArchiveRejectedError extends Error {
  constructor(
    message: string,
    readonly requiresConfirmation: boolean,
  ) {
    super(message);
    this.name = "WorkspaceArchiveRejectedError";
  }
}

export interface WorkspaceArchiveFailure {
  serverId: string;
  workspaceId: string;
  error: unknown;
}

function isWorkspaceArchiveFailure(error: unknown): error is WorkspaceArchiveFailure {
  return (
    typeof error === "object" &&
    error !== null &&
    "serverId" in error &&
    typeof error.serverId === "string" &&
    "workspaceId" in error &&
    typeof error.workspaceId === "string" &&
    "error" in error
  );
}

function hideWorkspaceOptimistically(
  workspace: WorkspaceArchiveTarget,
): OptimisticWorkspaceArchiveSnapshot {
  const workspaces = useSessionStore.getState().sessions[workspace.serverId]?.workspaces;
  const workspaceKey = resolveWorkspaceMapKeyByIdentity({
    workspaces,
    workspaceId: workspace.workspaceId,
  });
  const snapshot = workspaceKey ? (workspaces?.get(workspaceKey) ?? null) : null;
  const intent = markWorkspaceArchivePending(workspace);
  const revision = {};
  revisions.set(archiveKey(workspace), revision);
  const agents = [
    ...(useSessionStore.getState().sessions[workspace.serverId]?.agents.values() ?? []),
  ].filter((agent) => agent.workspaceId === workspace.workspaceId && !agent.archivedAt);
  getHostRuntimeStore().removeWorkspaceSnapshot(workspace.serverId, workspace.workspaceId);
  const project = snapshot
    ? (useSessionStore.getState().sessions[workspace.serverId]?.projects.get(snapshot.projectId) ??
      null)
    : null;
  return { workspace: snapshot, project, agents, intent, revision };
}

function restoreOptimisticallyHiddenWorkspace(input: {
  serverId: string;
  workspaceId: string;
  snapshot: OptimisticWorkspaceArchiveSnapshot;
}): void {
  settleWorkspaceArchiveIntent(input.snapshot.intent);
  if (input.snapshot.workspace && !isWorkspaceListed(input)) {
    getHostRuntimeStore().acceptWorkspaceSnapshots(input.serverId, [input.snapshot.workspace]);
  }
}

/**
 * The archive outcome is unknown: keep the workspace hidden and let the daemon
 * decide. Clearing the pending mark lets the refresh result through, so a
 * workspace the daemon still lists as active comes back on its own.
 */
async function reconcileUndecidedWorkspaceArchive(
  workspace: WorkspaceArchiveTarget,
): Promise<void> {
  clearWorkspaceArchivePending({
    serverId: workspace.serverId,
    workspaceId: workspace.workspaceId,
  });
  try {
    await getHostRuntimeStore().refreshDirectories(workspace.serverId);
  } catch {
    // No live runtime or no connection; the next directory refresh settles it.
  }
}

export interface OptimisticWorkspaceArchive {
  snapshot: OptimisticWorkspaceArchiveSnapshot;
  done: Promise<WorkspaceArchiveOutcome>;
}

export function beginOptimisticWorkspaceArchive(input: {
  connection: WorkspaceArchiveConnection;
  workspace: WorkspaceArchiveTarget;
  force?: boolean;
}): OptimisticWorkspaceArchive {
  const snapshot = hideWorkspaceOptimistically(input.workspace);
  const isCurrent = () => revisions.get(archiveKey(input.workspace)) === snapshot.revision;
  const done = (async (): Promise<WorkspaceArchiveOutcome> => {
    try {
      const payload = await input.connection.archiveWorkspace(
        input.workspace.workspaceId,
        undefined,
        { force: input.force },
      );
      if (!isCurrent()) return { status: "canceled" };
      if (payload.canceled) {
        restoreOptimisticallyHiddenWorkspace({ ...input.workspace, snapshot });
        return { status: "canceled" };
      }
      if (payload.error)
        throw new WorkspaceArchiveRejectedError(payload.error, payload.requiresConfirmation);
      settleWorkspaceArchiveIntent(snapshot.intent);
      void queryClient.invalidateQueries({
        queryKey: agentHistoryQueryKey(input.workspace.serverId),
      });
      void queryClient.invalidateQueries({ queryKey: allAgentHistoryQueryRootKey() });
      return { status: "archived", directoryLeftBehind: payload.directoryLeftBehind };
    } catch (error) {
      if (!isCurrent()) return { status: "canceled" };
      if (error instanceof WorkspaceArchiveRejectedError) {
        restoreOptimisticallyHiddenWorkspace({ ...input.workspace, snapshot });
      } else {
        await reconcileUndecidedWorkspaceArchive(input.workspace);
      }
      throw error;
    }
  })();
  return { snapshot, done };
}

export async function undoWorkspaceArchiveOptimistically(input: {
  connection: WorkspaceArchiveUndoConnection;
  workspace: WorkspaceArchiveTarget;
  snapshot: OptimisticWorkspaceArchiveSnapshot;
}): Promise<void> {
  const { serverId, workspaceId } = input.workspace;
  const revision = {};
  revisions.set(archiveKey(input.workspace), revision);
  const agentIds = new Set(input.snapshot.agents.map((agent) => agent.id));
  const intent = markWorkspaceArchiveUndoPending({ ...input.workspace, agentIds });
  const runtime = getHostRuntimeStore();
  const previousAgents = new Map(
    input.snapshot.agents.map((agent) => [
      agent.id,
      useSessionStore.getState().sessions[serverId]?.agents.get(agent.id),
    ]),
  );
  if (input.snapshot.project) runtime.acceptProjectSnapshot(serverId, input.snapshot.project);
  if (input.snapshot.workspace && !isWorkspaceListed(input.workspace)) {
    runtime.acceptWorkspaceSnapshots(serverId, [input.snapshot.workspace]);
  }
  for (const agent of input.snapshot.agents) {
    const current = previousAgents.get(agent.id) ?? agent;
    runtime.acceptAgentSnapshot(serverId, { ...current, archivedAt: null });
  }
  try {
    const result = await input.connection.undoWorkspaceArchive(workspaceId);
    if (!result.accepted || result.error)
      throw new Error(result.error ?? i18n.t("sidebar.workspace.toasts.undoArchiveFailed"));
    void queryClient.invalidateQueries({ queryKey: agentHistoryQueryKey(serverId) });
    void queryClient.invalidateQueries({ queryKey: allAgentHistoryQueryRootKey() });
  } catch (error) {
    const superseded = revisions.get(archiveKey(input.workspace)) !== revision;
    if (superseded || !isWorkspaceArchiveIntentCurrent(intent)) return;
    settleWorkspaceArchiveIntent(intent);
    runtime.removeWorkspaceSnapshot(serverId, workspaceId);
    for (const [id, agent] of previousAgents) runtime.restoreAgentSnapshot(serverId, id, agent);
    await reconcileUndecidedWorkspaceArchive(input.workspace);
    throw error;
  } finally {
    settleWorkspaceArchiveIntent(intent);
    if (revisions.get(archiveKey(input.workspace)) === revision)
      revisions.delete(archiveKey(input.workspace));
  }
}

export async function archiveWorkspaceOptimistically(input: {
  connection: WorkspaceArchiveConnection;
  workspace: WorkspaceArchiveTarget;
  force?: boolean;
}): Promise<WorkspaceDirectoryLeftBehind | null> {
  const started = beginOptimisticWorkspaceArchive(input);
  try {
    const outcome = await started.done;
    return outcome.status === "archived" ? outcome.directoryLeftBehind : null;
  } finally {
    releaseWorkspaceArchive(input.workspace, started.snapshot);
  }
}

export async function archiveWorkspacesOptimistically(input: {
  getDaemonConnection: (serverId: string) => WorkspaceArchiveConnection | null;
  workspaces: WorkspaceArchiveTarget[];
}): Promise<WorkspaceArchiveFailure[]> {
  const results = await Promise.allSettled(
    input.workspaces.map(async (workspace) => {
      const connection = input.getDaemonConnection(workspace.serverId);
      if (!connection) {
        throw {
          serverId: workspace.serverId,
          workspaceId: workspace.workspaceId,
          error: new Error(i18n.t("sidebar.workspace.toasts.hostDisconnected")),
        } satisfies WorkspaceArchiveFailure;
      }

      try {
        await archiveWorkspaceOptimistically({
          connection,
          workspace,
        });
      } catch (error) {
        throw {
          serverId: workspace.serverId,
          workspaceId: workspace.workspaceId,
          error,
        } satisfies WorkspaceArchiveFailure;
      }
    }),
  );

  return results.flatMap((result) =>
    result.status === "rejected" && isWorkspaceArchiveFailure(result.reason) ? [result.reason] : [],
  );
}
