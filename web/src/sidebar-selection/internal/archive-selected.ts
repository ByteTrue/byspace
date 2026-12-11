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
import {
  archiveWorkspaceOptimistically,
  WorkspaceDirectoryRemovalError,
  worktreeCleanupToastId,
  type WorkspaceArchiveTarget,
} from "@/workspace/workspace-archive";

export interface BulkArchiveConnection extends CheckoutStatusConnection {
  archiveWorkspace: (workspaceId: string) => Promise<{
    error: string | null;
    directoryError: string | null;
    directoryCleanupPending: boolean;
    directoryCleanupKey: string;
  }>;
}

export interface BulkArchiveWorkspacesDeps {
  getDaemonConnection: (serverId: string) => BulkArchiveConnection | null;
  readWorktreeRisk: typeof readWorktreeArchiveRisk;
  confirmRiskyBulkArchive: typeof confirmRiskyBulkWorktreeArchive;
  archiveWithoutUndo: typeof archiveWorkspaceOptimistically;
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
    getDaemonConnection: (serverId) => getHostRuntimeStore().getDaemonConnection(serverId),
    readWorktreeRisk: readWorktreeArchiveRisk,
    confirmRiskyBulkArchive: confirmRiskyBulkWorktreeArchive,
    archiveWithoutUndo: archiveWorkspaceOptimistically,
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

function formatArchiveFailureMessage(failures: ReadonlyArray<{ error: unknown }>): string {
  if (failures.length > 1) {
    return i18n.t("sidebar.workspace.toasts.archiveMultipleFailed", { count: failures.length });
  }
  const error = failures[0]?.error;
  return error instanceof Error ? error.message : i18n.t("sidebar.workspace.toasts.archiveFailed");
}

interface ResolvedWorkspaceTarget {
  entry: SidebarWorkspaceEntry;
  connection: BulkArchiveConnection;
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
        worktrees.map(async ({ entry, connection }) => {
          const risk = await deps.readWorktreeRisk(connection, entry.workspaceDirectory);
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

  const failures: Array<{ error: unknown }> = [];
  let succeededCount = 0;

  await Promise.all(
    resolved.map(async ({ entry, connection }) => {
      const workspace = { serverId: entry.serverId, workspaceId: entry.workspaceId };
      try {
        await deps.archiveWithoutUndo({ connection, workspace });
        deps.purgeWorkspaceState(workspace);
        succeededCount += 1;
      } catch (error) {
        if (error instanceof WorkspaceDirectoryRemovalError && error.cleanupPending) {
          deps.purgeWorkspaceState(workspace);
          succeededCount += 1;
          toast.show(
            i18n.t("sidebar.workspace.toasts.archiveDirectoryCleanupPending", {
              path: entry.workspaceDirectory,
            }),
            {
              id: worktreeCleanupToastId({
                serverId: entry.serverId,
                cleanupKey: error.cleanupKey,
              }),
              variant: "warning",
              durationMs: null,
            },
          );
          return;
        }
        failures.push({ error });
      }
    }),
  );

  if (failures.length > 0) {
    toast.error(formatArchiveFailureMessage(failures));
  } else if (succeededCount > 0) {
    toast.show(
      succeededCount === 1
        ? i18n.t("sidebar.workspace.toasts.archived")
        : i18n.t("sidebar.workspace.toasts.archivedCount", { count: succeededCount }),
      { variant: "success" },
    );
  }

  return failures.length === 0;
}
