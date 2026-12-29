import { useCallback, useRef } from "react";
import { useTranslation } from "react-i18next";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { useToast } from "@/contexts/toast-context";
import {
  confirmRiskyWorktreeArchive,
  DEFAULT_WORKTREE_ARCHIVE_WARNING_LABELS,
  type WorktreeArchiveWarningLabels,
} from "@/git/worktree-archive-warning";
import type { WorkspaceDescriptor } from "@/stores/session-store";
import { useWorkspaceLayoutStore } from "@/stores/workspace-layout-store";
import { buildWorkspaceTabPersistenceKey } from "@/workspace-tabs/model";
import { workspaceArchiveUndo } from "@/workspace/archive-undo";
import { inspectWorkspaceArchive } from "@/workspace/workspace-archive";

function purgeArchivedWorkspaceState(input: { serverId: string; workspaceId: string }): void {
  const workspaceKey = buildWorkspaceTabPersistenceKey(input);
  if (workspaceKey) {
    useWorkspaceLayoutStore.getState().purgeWorkspace(workspaceKey);
  }
}

export interface ArchiveWorkspaceInput {
  serverId: string;
  workspaceId: string;
  workspaceKind: WorkspaceDescriptor["workspaceKind"];
  path: string;
  name: string;
  isDirty?: boolean | null;
  aheadOfOrigin?: number | null;
  diffStat?: { additions: number; deletions: number } | null;
  warningLabels?: WorktreeArchiveWarningLabels;
  onArchiveStarted: () => void;
  onSetHiding?: (hiding: boolean) => void;
}

export interface WorkspaceArchiveController {
  archive: () => void;
}

export function useWorkspaceArchive(input: ArchiveWorkspaceInput): WorkspaceArchiveController {
  const {
    serverId,
    workspaceId,
    name,
    aheadOfOrigin,
    diffStat,
    warningLabels = DEFAULT_WORKTREE_ARCHIVE_WARNING_LABELS,
    onArchiveStarted,
    onSetHiding,
  } = input;
  const { t } = useTranslation();
  const toast = useToast();

  const checking = useRef(false);
  const archive = useCallback(() => {
    if (checking.current) return;
    const connection = getHostRuntimeStore().getDaemonConnection(serverId)?.workspaceGit;
    if (!connection) {
      toast.error(t("sidebar.workspace.toasts.hostDisconnected"));
      return;
    }
    checking.current = true;
    void (async () => {
      try {
        const { item, review, force } = await inspectWorkspaceArchive(connection, workspaceId);
        const confirmed = await confirmRiskyWorktreeArchive(
          { workspaceName: name, impact: item, isDirty: force, aheadOfOrigin, diffStat },
          warningLabels,
        );
        if (!confirmed) return;
        if (getHostRuntimeStore().getDaemonConnection(serverId)?.workspaceGit !== connection)
          throw new Error(t("sidebar.workspace.toasts.hostDisconnected"));
        onSetHiding?.(true);
        onArchiveStarted();
        const workspace = { serverId, workspaceId };
        await workspaceArchiveUndo.archive({
          entries: [
            {
              connection,
              workspace,
              name,
              review,
              force,
              onArchiveCommitted: () => purgeArchivedWorkspaceState(workspace),
            },
          ],
          toast,
        });
      } catch (error) {
        toast.error(
          error instanceof Error ? error.message : t("sidebar.workspace.toasts.archiveFailed"),
        );
      } finally {
        checking.current = false;
        onSetHiding?.(false);
      }
    })();
  }, [
    serverId,
    workspaceId,
    name,
    aheadOfOrigin,
    diffStat,
    warningLabels,
    t,
    toast,
    onSetHiding,
    onArchiveStarted,
  ]);
  return {
    archive,
  };
}
