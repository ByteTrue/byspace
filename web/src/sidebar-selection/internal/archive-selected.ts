import type { ToastApi } from "@/widgets/toast-host";
import type { CheckoutStatusConnection } from "@/git/checkout-status-cache";
import {
  confirmRiskyBulkWorktreeArchive,
  readWorktreeArchiveRisk,
  type WorktreeArchiveConfirmationInput,
} from "@/git/worktree-archive-warning";
import type { SidebarWorkspaceEntry } from "@/sidebar/use-sidebar-workspaces-list";
import { i18n } from "@/i18n/i18next";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import type { ActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { useWorkspaceLayoutStore } from "@/stores/workspace-layout-store";
import { redirectIfArchivingActiveWorkspace } from "@/sidebar/workspace-archive-redirect";
import { buildWorkspaceTabPersistenceKey } from "@/workspace-tabs/model";
import { workspaceArchiveUndo, type WorkspaceArchiveUndoEntry } from "@/workspace/archive-undo";
import {
  WorkspaceArchiveRejectedError,
  type WorkspaceArchiveUndoConnection,
  type WorkspaceArchiveTarget,
} from "@/workspace/workspace-archive";

export type BulkArchiveConnection = CheckoutStatusConnection & WorkspaceArchiveUndoConnection;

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
    getDaemonConnection: (serverId) =>
      getHostRuntimeStore().getDaemonConnection(serverId)?.workspaceGit ?? null,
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
  const worktrees = resolved.filter((item) => item.entry.workspaceKind === "worktree");
  if (worktrees.length > 0) {
    try {
      const risks = await Promise.all(
        worktrees.map(async (item) => {
          const { entry, connection } = item;
          const risk = await deps.readWorktreeRisk(connection, entry.workspaceDirectory);
          item.force = risk.isDirty === true;
          return {
            workspaceName: entry.name,
            diffStat: entry.diffStat,
            isDirty: risk.isDirty,
            aheadOfOrigin: risk.aheadOfOrigin,
          } satisfies WorktreeArchiveConfirmationInput;
        }),
      );
      riskyWorkspaces.push(...risks);
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : i18n.t("sidebar.workspace.toasts.archiveFailed"),
      );
      return false;
    }
  }

  if (riskyWorkspaces.length > 0) {
    const confirmed = await deps.confirmRiskyBulkArchive({
      totalCount: resolved.length,
      riskyWorkspaces,
    });
    if (!confirmed) {
      return false;
    }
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
      onArchiveCommitted: () => deps.purgeWorkspaceState(workspace),
    };
  }
  const batch = await deps.archiveWithUndo({ entries: resolved.map(undoEntry), toast });
  const changed = resolved.filter(
    (item) =>
      !item.force &&
      batch.failures.some(
        ({ workspace, error }) =>
          workspace.serverId === item.entry.serverId &&
          workspace.workspaceId === item.entry.workspaceId &&
          error instanceof WorkspaceArchiveRejectedError &&
          error.requiresConfirmation,
      ),
  );
  if (!changed.length) return batch.failures.length === 0;
  const confirmed = await deps.confirmRiskyBulkArchive({
    totalCount: changed.length,
    riskyWorkspaces: changed.map(({ entry }) => ({ workspaceName: entry.name, isDirty: true })),
  });
  if (!confirmed) return false;
  const retried = await batch.archiveMore(
    changed.map((item) => undoEntry({ ...item, force: true })),
  );
  return batch.failures.length === changed.length && retried.failures.length === 0;
}
