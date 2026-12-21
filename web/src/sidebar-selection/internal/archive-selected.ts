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
  formatDirectoryLeftBehindMessage,
  WorkspaceArchiveRejectedError,
  type WorkspaceArchiveConnection,
  type WorkspaceArchiveTarget,
} from "@/workspace/workspace-archive";

export type BulkArchiveConnection = CheckoutStatusConnection & WorkspaceArchiveConnection;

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

  const failures: Array<{ error: unknown }> = [];
  const leftovers: string[] = [];
  let succeededCount = 0;

  const changed: ResolvedWorkspaceTarget[] = [];
  async function runArchive(item: ResolvedWorkspaceTarget): Promise<void> {
    const { entry, connection, force } = item;
    const workspace = { serverId: entry.serverId, workspaceId: entry.workspaceId };
    try {
      const left = await deps.archiveWithoutUndo({ connection, workspace, force });
      if (left) leftovers.push(formatDirectoryLeftBehindMessage(left));
      deps.purgeWorkspaceState(workspace);
      succeededCount += 1;
    } catch (error) {
      if (!force && error instanceof WorkspaceArchiveRejectedError && error.requiresConfirmation)
        changed.push(item);
      else failures.push({ error });
    }
  }
  await Promise.all(resolved.map(runArchive));
  if (
    changed.length &&
    (await deps.confirmRiskyBulkArchive({
      totalCount: changed.length,
      riskyWorkspaces: changed.map(({ entry }) => ({ workspaceName: entry.name, isDirty: true })),
    }))
  ) {
    await Promise.all(changed.map((item) => runArchive({ ...item, force: true })));
  }

  if (leftovers.length > 0) {
    if (failures.length) leftovers.unshift(formatArchiveFailureMessage(failures));
    toast.show(leftovers.join("\n"), {
      variant: failures.length ? "error" : "warning",
      durationMs: 5000,
    });
  } else if (failures.length > 0) {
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
