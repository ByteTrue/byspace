import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useToast } from "@/contexts/toast-context";
import { useFileExplorerActions } from "@/file-explorer/use-file-explorer-actions";
import { useFileDownload } from "@/hooks/use-file-download";
import { writeText } from "@/platform/clipboard";
import { openExplorerSidebarView } from "@/workspace-tabs/explorer-sidebar";
import { buildWorkspaceTabPersistenceKey } from "@/workspace-tabs/model";
import {
  createWorkspaceFileCommands,
  type WorkspaceFileActionFailure,
  type WorkspaceFileCommands,
} from "./internal/commands";

const FAILURE_KEYS = {
  copy: "workspace.tabs.toasts.copyFailed",
  revealInFileManager: "workspace.fileExplorer.errors.revealFailed",
  openInDefaultApp: "workspace.fileActions.openInDefaultAppFailed",
  outsideWorkspace: "workspace.fileActions.outsideWorkspace",
  notFoundInFiles: "workspace.fileActions.notFoundInFiles",
} as const satisfies Record<WorkspaceFileActionFailure, string>;

const COPIED_LABEL_KEYS = {
  path: "workspace.fileActions.pathCopiedLabel",
  relativePath: "workspace.fileActions.relativePathCopiedLabel",
} as const;

export interface UseWorkspaceFileActionsInput {
  serverId: string;
  workspaceId?: string | null;
  workspaceRoot: string;
  onRevealInFiles?: () => void;
}

export function useWorkspaceFileActions({
  serverId,
  workspaceId,
  workspaceRoot,
  onRevealInFiles,
}: UseWorkspaceFileActionsInput): WorkspaceFileCommands {
  const { t } = useTranslation();
  const toast = useToast();
  const isCompact = useIsCompactFormFactor();
  const root = workspaceRoot.trim();
  const downloadFile = useFileDownload({ serverId, workspaceId, workspaceRoot: root });
  const { revealEntry } = useFileExplorerActions({ serverId, workspaceId, workspaceRoot: root });

  return useMemo(
    () =>
      createWorkspaceFileCommands({
        workspaceRoot: root,
        fileManager: null,
        defaultApp: null,
        writeClipboard: async (text) => {
          await writeText(text);
        },
        notifyCopied: (what) => toast.copied(t(COPIED_LABEL_KEYS[what])),
        notifyFailure: (failure, cause) =>
          toast.error(
            failure !== "copy" && cause instanceof Error ? cause.message : t(FAILURE_KEYS[failure]),
          ),
        download: ({ cwd, path, fileName }) => downloadFile({ cwd, path, fileName }),
        revealInFiles: (relativePath) => {
          onRevealInFiles?.();
          openExplorerSidebarView({
            isCompact,
            workspaceKey: workspaceId
              ? buildWorkspaceTabPersistenceKey({ serverId, workspaceId })
              : null,
            checkout: root ? { serverId, cwd: root, isGit: false } : null,
            view: "files",
          });
          return revealEntry(relativePath);
        },
      }),
    [downloadFile, isCompact, onRevealInFiles, revealEntry, root, serverId, t, toast, workspaceId],
  );
}
