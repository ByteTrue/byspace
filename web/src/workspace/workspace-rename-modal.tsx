import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { AdaptiveRenameModal } from "@/components/rename-modal";
import { useToast } from "@/contexts/toast-context";
import { invalidateCheckoutGitQueriesForConnection } from "@/git/query-keys";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { isValidRenameBranchRef } from "@/workspace/branch-rename-guard";

// The subset of a workspace the branch rename dialog needs. Narrower than SidebarWorkspaceEntry so
// the command center can build one from the active route selection without a sidebar row.
export interface RenamableWorkspace {
  serverId: string;
  workspaceId: string;
  workspaceDirectory: string;
  currentBranch: string | null;
  name: string;
}

export interface WorkspaceRenameModalProps {
  visible: boolean;
  workspace: RenamableWorkspace;
  onClose: () => void;
  /**
   * Prefix for the modal's testIDs. The sidebar callers keep passing
   * `sidebar-workspace-rename-modal-${workspaceKey}` — e2e/browser/sidebar-workspace-rename.spec.ts
   * builds its locators from that prefix.
   */
  testID?: string;
}

/**
 * Owns the checkout.rename_branch mutation and every branch-rename string, so a caller only
 * tracks its own open/closed boolean. Errors surface inline inside AdaptiveRenameModal; the dialog
 * stays open on failure.
 */
export function WorkspaceRenameModal({
  visible,
  workspace,
  onClose,
  testID,
}: WorkspaceRenameModalProps) {
  const { t } = useTranslation();
  const toast = useToast();
  const queryClient = useQueryClient();

  const renameMutation = useMutation({
    mutationFn: async (branch: string) => {
      if (!isValidRenameBranchRef(branch)) {
        throw new Error(t("sidebar.workspace.rename.invalidBranchName"));
      }
      const connection = getHostRuntimeStore().getDaemonConnection(
        workspace.serverId,
      )?.workspaceGit;
      if (!connection) {
        throw new Error(t("sidebar.workspace.toasts.hostDisconnected"));
      }
      if (!workspace.workspaceDirectory) {
        throw new Error(t("sidebar.workspace.toasts.workspacePathUnavailable"));
      }
      const result = await connection.renameBranch({
        cwd: workspace.workspaceDirectory,
        branch,
      });
      if (!result.success) {
        throw new Error(result.error?.message || t("sidebar.workspace.toasts.renameBranchFailed"));
      }
      await invalidateCheckoutGitQueriesForConnection(queryClient, {
        serverId: workspace.serverId,
        cwd: workspace.workspaceDirectory,
      });
      toast.show(
        t("sidebar.workspace.toasts.branchRenamed", {
          branch: result.currentBranch ?? branch,
        }),
        { variant: "success" },
      );
    },
  });
  const renameAsync = renameMutation.mutateAsync;

  const handleSubmit = useCallback(
    async (value: string) => {
      await renameAsync(value.trim());
    },
    [renameAsync],
  );

  const initialBranch = workspace.currentBranch ?? workspace.name;

  return (
    <AdaptiveRenameModal
      visible={visible}
      title={t("sidebar.workspace.rename.title")}
      initialValue={initialBranch}
      placeholder={initialBranch}
      submitLabel={t("sidebar.workspace.rename.submit")}
      onClose={onClose}
      onSubmit={handleSubmit}
      testID={testID}
    />
  );
}
