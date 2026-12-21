import { useCallback } from "react";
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
import {
  archiveWorkspaceOptimistically,
  formatDirectoryLeftBehindMessage,
  WorkspaceArchiveRejectedError,
} from "@/workspace/workspace-archive";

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
    workspaceKind,
    name,
    isDirty,
    aheadOfOrigin,
    diffStat,
    warningLabels = DEFAULT_WORKTREE_ARCHIVE_WARNING_LABELS,
    onArchiveStarted,
    onSetHiding,
  } = input;
  const { t } = useTranslation();
  const toast = useToast();

  const archiveWorkspaceRecord = useCallback(
    async (force: boolean) => {
      const connection = getHostRuntimeStore().getDaemonConnection(serverId);
      if (!connection) {
        toast.error(t("sidebar.workspace.toasts.hostDisconnected"));
        return;
      }
      onSetHiding?.(true);
      try {
        onArchiveStarted();
        const workspace = { serverId, workspaceId };
        let left;
        try {
          left = await archiveWorkspaceOptimistically({ connection, workspace, force });
        } catch (error) {
          if (
            !(error instanceof WorkspaceArchiveRejectedError && error.requiresConfirmation) ||
            force
          )
            throw error;
          if (
            !(await confirmRiskyWorktreeArchive(
              { workspaceName: name, isDirty: true, aheadOfOrigin },
              warningLabels,
            ))
          )
            return;
          left = await archiveWorkspaceOptimistically({ connection, workspace, force: true });
        }
        purgeArchivedWorkspaceState(workspace);
        if (left)
          toast.show(formatDirectoryLeftBehindMessage(left), {
            variant: "warning",
            durationMs: 5000,
          });
      } catch (error) {
        toast.error(
          error instanceof Error ? error.message : t("sidebar.workspace.toasts.archiveFailed"),
        );
      } finally {
        onSetHiding?.(false);
      }
    },
    [
      onArchiveStarted,
      onSetHiding,
      serverId,
      t,
      toast,
      workspaceId,
      name,
      aheadOfOrigin,
      warningLabels,
    ],
  );

  const archive = useCallback(() => {
    void (async () => {
      if (workspaceKind === "worktree") {
        const confirmed = await confirmRiskyWorktreeArchive(
          {
            workspaceName: name,
            isDirty,
            aheadOfOrigin,
            diffStat,
          },
          warningLabels,
        );
        if (!confirmed) {
          return;
        }
      }
      await archiveWorkspaceRecord(workspaceKind === "worktree" && isDirty === true);
    })();
  }, [
    aheadOfOrigin,
    archiveWorkspaceRecord,
    diffStat,
    isDirty,
    name,
    warningLabels,
    workspaceKind,
  ]);

  return {
    archive,
  };
}
