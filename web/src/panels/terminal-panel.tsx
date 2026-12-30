// Port of archive/expo-app:packages/app/src/panels/terminal-panel.tsx: same descriptor and pane, DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/terminal-pane.py; edit it directly.
import { useCallback } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Terminal } from "lucide-react";
import invariant from "tiny-invariant";
import type { ListTerminalsResponse } from "@/protocol/messages";
import { deriveTerminalActivityStatusBucket } from "@/protocol/terminal-activity";
import { TerminalPane } from "@/panels/terminal-pane";
import { usePaneContext, usePaneFocus } from "@/panels/pane-context";
import { definePanel, type PanelDescriptor } from "@/panels/panel-registry";
import { queryClient } from "@/data/query-client";
import { buildTerminalsQueryKey } from "@/screens/workspace/terminals/state";
import { usePanelStore } from "@/stores/panel-store";
import { useSessionStore } from "@/stores/session-store";
import { useWorkspaceDirectory, useWorkspaceFields } from "@/stores/session-store-hooks";
import { useTerminalTabLauncher } from "@/workspace-tabs/launcher";
import { buildWorkspaceTabPersistenceKey, type WorkspaceTabTarget } from "@/workspace-tabs/model";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useFileExplorerActions } from "@/file-explorer/use-file-explorer-actions";
import { openExplorerSidebarView } from "@/workspace-tabs/explorer-sidebar";
import type { LiveTerminalInputAttempt } from "@/terminal/runtime/terminal-input-attempt";

type ListTerminalsPayload = ListTerminalsResponse["payload"];

function trimNonEmpty(value: string | null | undefined): string | null {
  if (typeof value !== "string") {
    return null;
  }
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function useTerminalPanelDescriptor(
  target: WorkspaceTabTarget,
  context: { serverId: string; workspaceId: string },
): PanelDescriptor {
  if (target.kind !== "terminal") {
    throw new Error(`Terminal panel descriptor requires terminal target, got ${target.kind}`);
  }
  const { t } = useTranslation();
  const connection = useSessionStore(
    (state) => state.sessions[context.serverId]?.connection?.terminal ?? null,
  );
  const workspaceDirectory = useWorkspaceDirectory(context.serverId, context.workspaceId);
  const terminalsQuery = useQuery(
    {
      queryKey: buildTerminalsQueryKey(
        context.serverId,
        workspaceDirectory,
        context.workspaceId || null,
      ),
      enabled: Boolean(connection && workspaceDirectory),
      queryFn: async (): Promise<ListTerminalsPayload> => {
        if (!connection || !workspaceDirectory) {
          throw new Error("Workspace directory not found");
        }
        return connection.listTerminals(workspaceDirectory, undefined, {
          workspaceId: context.workspaceId || undefined,
        });
      },
      staleTime: 5_000,
    },
    queryClient,
  );
  const terminal =
    terminalsQuery.data?.terminals.find((entry) => entry.id === target.terminalId) ?? null;
  const label =
    trimNonEmpty(terminal?.title ?? terminal?.name ?? null) ??
    t("workspace.tabs.fallback.terminal");

  return {
    label,
    subtitle: t("workspace.tabs.fallback.terminal"),
    tooltip: label,
    titleState: terminalsQuery.isPending ? "loading" : "ready",
    icon: Terminal,
    statusBucket: deriveTerminalActivityStatusBucket(terminal?.activity),
  };
}

function TerminalPanel() {
  const { serverId, workspaceId, tabId, target, openFileInWorkspace } = usePaneContext();
  const { isWorkspaceFocused, isPaneFocused } = usePaneFocus();
  const launch = useTerminalTabLauncher();
  const launchTerminal = useCallback(
    () => launch?.({ kind: "terminal" }, { kind: "replace", tabId }),
    [launch, tabId],
  );
  const workspaceFields = useWorkspaceFields(serverId, workspaceId, (w) => ({
    workspaceDirectory: w.workspaceDirectory,
    isGitCheckout: w.projectKind === "git",
  }));
  const workspaceDirectory = workspaceFields?.workspaceDirectory || null;
  const isGitCheckout = workspaceFields?.isGitCheckout ?? false;
  const isCompact = useIsCompactFormFactor();
  const { revealDirectoryIfCurrent } = useFileExplorerActions({
    serverId,
    workspaceId,
    workspaceRoot: workspaceDirectory,
  });
  const handleRevealTerminalDirectory = useCallback(
    async (path: string, attempt: LiveTerminalInputAttempt) => {
      if (
        !workspaceDirectory ||
        attempt.serverId !== serverId ||
        attempt.workspaceId !== workspaceId ||
        !attempt.isCurrent()
      )
        return;
      const found = await revealDirectoryIfCurrent(path, attempt.isCurrent);
      if (!found || !attempt.isCurrent()) return;
      openExplorerSidebarView({
        isCompact,
        workspaceKey: buildWorkspaceTabPersistenceKey({ serverId, workspaceId }),
        checkout: { serverId, cwd: workspaceDirectory, isGit: isGitCheckout },
        view: "files",
      });
    },
    [isCompact, isGitCheckout, revealDirectoryIfCurrent, serverId, workspaceDirectory, workspaceId],
  );
  const openCompactFileExplorer = usePanelStore((state) => state.openCompactFileExplorer);
  const handleOpenFileExplorer = useCallback(() => {
    if (!workspaceDirectory) {
      return;
    }
    openCompactFileExplorer({ serverId, cwd: workspaceDirectory, isGit: isGitCheckout });
  }, [isGitCheckout, openCompactFileExplorer, serverId, workspaceDirectory]);
  invariant(target.kind === "terminal", "TerminalPanel requires terminal target");

  if (!workspaceDirectory) {
    return (
      <div className="flex flex-1 items-center justify-center p-4">
        <span>Workspace directory not found.</span>
      </div>
    );
  }

  return (
    <TerminalPane
      key={JSON.stringify([serverId, workspaceId, workspaceDirectory, target.terminalId])}
      serverId={serverId}
      workspaceId={workspaceId}
      onLaunchTerminal={launch ? launchTerminal : undefined}
      cwd={workspaceDirectory}
      terminalId={target.terminalId}
      isWorkspaceFocused={isWorkspaceFocused}
      isPaneFocused={isPaneFocused}
      onOpenFileExplorer={handleOpenFileExplorer}
      onOpenWorkspaceFile={openFileInWorkspace}
      onRevealTerminalDirectory={handleRevealTerminalDirectory}
    />
  );
}

export const terminalPanelRegistration = definePanel("terminal", {
  component: TerminalPanel,
  useDescriptor: useTerminalPanelDescriptor,
});
