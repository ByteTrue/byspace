import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { isHomeWorkspace } from "@/chief/home-workspace";
import { useToast } from "@/contexts/toast-context";
import { useCheckoutStatusQuery } from "@/git/use-status-query";
import {
  BRANCH_RENAME_BLOCK_REASON_KEYS,
  getBranchRenameGuard,
} from "@/workspace/branch-rename-guard";
import { WorkspaceRenameModal } from "@/workspace/workspace-rename-modal";
import { useKeyboardActionHandler } from "@/hooks/use-keyboard-action-handler";
import type { KeyboardActionId } from "@/keyboard/keyboard-action-dispatcher";
import { useActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { useWorkspaceFields } from "@/stores/session-store-hooks";

const WORKSPACE_RENAME_ACTIONS: readonly KeyboardActionId[] = ["workspace.rename"];

/**
 * The branch rename dialog used to live only on the sidebar row, so it was unreachable whenever
 * that row was not rendered — a collapsed group, a collapsed Pinned section, or focus mode.
 *
 * Sidebar rows keep their own modal instances so right-clicking an inactive row renames that
 * workspace's branch rather than the active route selection.
 */
export function WorkspaceRenameHost() {
  const { t } = useTranslation();
  const toast = useToast();
  const selection = useActiveWorkspaceSelection();
  const serverId = selection?.serverId ?? null;
  const routeWorkspaceId = selection?.workspaceId ?? null;
  const fields = useWorkspaceFields(serverId, routeWorkspaceId, (workspace) => {
    const rawBranch = workspace.gitRuntime?.currentBranch?.trim();
    const currentBranch = rawBranch && rawBranch !== "HEAD" ? rawBranch : null;
    const pr = workspace.githubRuntime?.pullRequest;
    return {
      id: workspace.id,
      name: workspace.name,
      workspaceDirectory: workspace.workspaceDirectory,
      projectKind: workspace.projectKind,
      workspaceKind: workspace.workspaceKind,
      currentBranch,
      defaultBranch: workspace.gitRuntime?.defaultBranch ?? null,
      upstreamRef: workspace.gitRuntime?.upstreamRef ?? null,
      hasPullRequest: Boolean(pr && (!pr.headRefName || pr.headRefName === currentBranch)),
      isHome: isHomeWorkspace(workspace),
    };
  });
  const { status: checkoutStatus } = useCheckoutStatusQuery({
    serverId: serverId ?? "",
    cwd: fields?.workspaceDirectory ?? "",
  });
  const effectiveCurrentBranch =
    checkoutStatus?.isGit && checkoutStatus.currentBranch?.trim()
      ? checkoutStatus.currentBranch.trim()
      : (fields?.currentBranch ?? null);
  const renameGuard = useMemo(
    () =>
      fields
        ? getBranchRenameGuard({
            isHome: fields.isHome,
            projectKind: fields.projectKind,
            workspaceKind: fields.workspaceKind,
            currentBranch: effectiveCurrentBranch,
            defaultBranch: checkoutStatus?.defaultBranch ?? fields.defaultBranch,
            upstreamRef: checkoutStatus?.upstreamRef ?? fields.upstreamRef,
            hasPullRequest: fields.hasPullRequest,
          })
        : ({ visible: false, allowed: false, reason: null } as const),
    [checkoutStatus?.defaultBranch, checkoutStatus?.upstreamRef, effectiveCurrentBranch, fields],
  );
  const [isOpen, setIsOpen] = useState(false);
  const openFrameRef = useRef<number | null>(null);

  const cancelPendingOpen = useCallback(() => {
    if (openFrameRef.current !== null) {
      cancelAnimationFrame(openFrameRef.current);
      openFrameRef.current = null;
    }
  }, []);

  useEffect(() => cancelPendingOpen, [cancelPendingOpen]);

  const handle = useCallback(() => {
    if (!fields || !renameGuard.visible) return false;
    if (!renameGuard.allowed) {
      toast.error(t(BRANCH_RENAME_BLOCK_REASON_KEYS[renameGuard.reason]));
      return true;
    }
    cancelPendingOpen();
    openFrameRef.current = requestAnimationFrame(() => {
      openFrameRef.current = null;
      setIsOpen(true);
    });
    return true;
  }, [cancelPendingOpen, fields, renameGuard, t, toast]);

  const handleClose = useCallback(() => {
    cancelPendingOpen();
    setIsOpen(false);
  }, [cancelPendingOpen]);

  useEffect(() => {
    cancelPendingOpen();
    setIsOpen(false);
  }, [cancelPendingOpen, serverId, routeWorkspaceId]);

  useKeyboardActionHandler({
    handlerId: "workspace-rename-global",
    actions: WORKSPACE_RENAME_ACTIONS,
    enabled: serverId !== null && fields !== null && renameGuard.visible,
    priority: 0,
    handle,
  });

  const workspace = useMemo(
    () =>
      serverId && fields
        ? {
            serverId,
            workspaceId: fields.id,
            workspaceDirectory: fields.workspaceDirectory,
            currentBranch: effectiveCurrentBranch,
            name: fields.name,
          }
        : null,
    [effectiveCurrentBranch, fields, serverId],
  );

  if (!workspace || !renameGuard.visible) return null;

  return (
    <WorkspaceRenameModal
      visible={isOpen}
      workspace={workspace}
      onClose={handleClose}
      testID="workspace-rename-modal-global"
    />
  );
}
