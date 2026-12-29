import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import type { ToastApi } from "@/widgets/toast-host";
import type { CheckoutStatusConnection } from "@/git/checkout-status-cache";
import {
  confirmRiskyBulkWorktreeArchive,
  readWorktreeArchiveRisk,
  type WorktreeArchiveConfirmationInput,
} from "@/git/worktree-archive-warning";
import type { SidebarWorkspaceEntry } from "@/sidebar/use-sidebar-workspaces-list";
import { i18n } from "@/i18n/i18next";
import type { ActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { useWorkspaceLayoutStore } from "@/stores/workspace-layout-store";
import { redirectIfArchivingActiveWorkspace } from "@/sidebar/workspace-archive-redirect";
import { buildWorkspaceTabPersistenceKey } from "@/workspace-tabs/model";
import { workspaceArchiveUndo, type WorkspaceArchiveUndoEntry } from "@/workspace/archive-undo";
import {
  getConnectedArchiveClient,
  inspectWorkspaceArchive,
  type WorkspaceArchiveUndoConnection,
  type WorkspaceArchiveTarget,
} from "@/workspace/workspace-archive";

export type BulkArchiveConnection = CheckoutStatusConnection &
  WorkspaceArchiveUndoConnection &
  Pick<WorkspaceGitClient, "previewWorkspaceArchive">;

export interface BulkArchiveWorkspacesDeps {
  getDaemonConnection: (serverId: string) => BulkArchiveConnection | null;
  readWorktreeRisk: typeof readWorktreeArchiveRisk;
  confirmRiskyBulkArchive: typeof confirmRiskyBulkWorktreeArchive;
  archiveWithUndo: typeof workspaceArchiveUndo.archive;
  purgeWorkspaceState: (workspace: WorkspaceArchiveTarget) => void;
  redirectActiveWorkspace: (workspace: WorkspaceArchiveTarget) => void;
}

function defaultPurgeWorkspaceState(workspace: WorkspaceArchiveTarget): void {
  const workspaceKey = buildWorkspaceTabPersistenceKey(workspace);
  if (workspaceKey) {
    useWorkspaceLayoutStore.getState().purgeWorkspace(workspaceKey);
  }
}

export function createDefaultBulkArchiveDeps(
  getActiveWorkspaceSelection: () => ActiveWorkspaceSelection | null,
): BulkArchiveWorkspacesDeps {
  return {
    getDaemonConnection: getConnectedArchiveClient,
    readWorktreeRisk: readWorktreeArchiveRisk,
    confirmRiskyBulkArchive: confirmRiskyBulkWorktreeArchive,
    archiveWithUndo: workspaceArchiveUndo.archive,
    purgeWorkspaceState: defaultPurgeWorkspaceState,
    redirectActiveWorkspace: (workspace) => {
      redirectIfArchivingActiveWorkspace({
        serverId: workspace.serverId,
        workspaceId: workspace.workspaceId,
        activeWorkspaceSelection: getActiveWorkspaceSelection(),
      });
    },
  };
}

interface ResolvedWorkspaceTarget {
  entry: SidebarWorkspaceEntry;
  connection: BulkArchiveConnection;
  force?: boolean;
  review?: string;
}

export async function archiveSelectedWorkspaces(input: {
  workspaces: readonly SidebarWorkspaceEntry[];
  toast: ToastApi;
  onArchiveStarted: () => void;
  deps: BulkArchiveWorkspacesDeps;
}): Promise<boolean> {
  const { workspaces, toast, onArchiveStarted, deps } = input;
  if (workspaces.length === 0) return false;

  const resolved: ResolvedWorkspaceTarget[] = [];
  for (const entry of workspaces) {
    const connection = deps.getDaemonConnection(entry.serverId);
    if (!connection) {
      toast.error(i18n.t("sidebar.workspace.toasts.hostDisconnected"));
      return false;
    }
    resolved.push({ entry, connection });
  }

  const riskyWorkspaces: WorktreeArchiveConfirmationInput[] = [];
  try {
    const risks = await Promise.all(
      resolved.map(async (target) => {
        const { entry, connection } = target;
        const { item, review, force } = await inspectWorkspaceArchive(
          connection,
          entry.workspaceId,
        );
        target.review = review;
        target.force = force;
        const risk = item.dispose
          ? await deps.readWorktreeRisk(connection, entry.workspaceDirectory)
          : null;
        return {
          workspaceName: entry.name,
          diffStat: entry.diffStat,
          impact: item,
          isDirty: force,
          aheadOfOrigin: risk?.aheadOfOrigin,
        };
      }),
    );
    riskyWorkspaces.push(...risks);
    if (!(await deps.confirmRiskyBulkArchive({ totalCount: resolved.length, riskyWorkspaces })))
      return false;
    if (resolved.length > 1) {
      await Promise.all(
        resolved.map(async ({ entry, connection, review }) => {
          if (
            deps.getDaemonConnection(entry.serverId) !== connection ||
            (await inspectWorkspaceArchive(connection, entry.workspaceId)).review !== review
          )
            throw new Error(i18n.t("workspace.git.actions.archiveWarning.changed"));
        }),
      );
    }
  } catch (error) {
    toast.error(
      error instanceof Error ? error.message : i18n.t("sidebar.workspace.toasts.archiveFailed"),
    );
    return false;
  }

  if (
    resolved.some(
      ({ entry, connection }) => deps.getDaemonConnection(entry.serverId) !== connection,
    )
  ) {
    toast.error(i18n.t("sidebar.workspace.toasts.hostDisconnected"));
    return false;
  }
  for (const { entry } of resolved) {
    deps.redirectActiveWorkspace({ serverId: entry.serverId, workspaceId: entry.workspaceId });
  }

  onArchiveStarted();

  function undoEntry(item: ResolvedWorkspaceTarget): WorkspaceArchiveUndoEntry {
    const workspace = { serverId: item.entry.serverId, workspaceId: item.entry.workspaceId };
    return {
      connection: item.connection,
      workspace,
      name: item.entry.name,
      force: item.force,
      review: item.review,
      onArchiveCommitted: () => deps.purgeWorkspaceState(workspace),
    };
  }
  const batch = await deps.archiveWithUndo({ entries: resolved.map(undoEntry), toast });
  return batch.failures.length === 0;
}
