import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { CompactReviewProvider } from "@/review/compact-delivery";
import { useLocation } from "react-router";
import { parseHostWorkspaceRouteFromPathname } from "@/utils/host-routes";
import { useCompactPanelSwipe } from "@/app/use-compact-panel-swipe";
import {
  CompactPreviewContext,
  type CompactPreviewTarget,
} from "@/screens/workspace/compact-preview";
import {
  createWorkspaceFileTabTarget,
  normalizeWorkspaceFileLocation,
} from "@/workspace/file-open";
import { CompactExplorerSidebar } from "@/app/compact-explorer-sidebar";
import {
  resolveCompactExplorerSidebarHostModel,
  type CompactExplorerSidebarHostModel,
} from "@/app/compact-explorer-sidebar-host-state";
import { DiffDocumentWorkspaceCacheProvider } from "@/git/diff-document/workspace-cache";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { useWorkspaceCheckoutStatus } from "@/screens/workspace/use-workspace-checkout-status";
import { useActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { usePanelStore } from "@/stores/panel-store";
import { useWorkspace } from "@/stores/session-store-hooks";

function workspaceGitConnection(connection: ReturnType<typeof useHostRuntimeConnection>) {
  return connection?.workspaceGit ?? null;
}

function useActiveCompactExplorerSidebarModel(
  enabled: boolean,
): CompactExplorerSidebarHostModel | null {
  const selection = useActiveWorkspaceSelection();
  const workspace = useWorkspace(selection?.serverId ?? null, selection?.workspaceId ?? null);
  const isExplorerActive = usePanelStore((state) => state.mobilePanel.target === "file-explorer");
  const showMobileAgent = usePanelStore((state) => state.showMobileAgent);
  const connection = useHostRuntimeConnection(selection?.serverId ?? "");
  const isConnected = useHostRuntimeIsConnected(selection?.serverId ?? "");
  const retainedModelRef = useRef<CompactExplorerSidebarHostModel | null>(null);
  const { checkoutQuery } = useWorkspaceCheckoutStatus({
    connection: workspaceGitConnection(connection),
    isConnected,
    isRouteFocused: enabled && selection !== null,
    normalizedServerId: selection?.serverId ?? "",
    normalizedWorkspaceId: selection?.workspaceId ?? "",
    workspaceDirectory: workspace?.workspaceDirectory || null,
  });
  const resolvedModel = useMemo(
    () =>
      resolveCompactExplorerSidebarHostModel({
        previous: isExplorerActive ? retainedModelRef.current : null,
        selection,
        workspace,
        isGit: checkoutQuery.data?.isGit ?? false,
      }),
    [checkoutQuery.data?.isGit, isExplorerActive, selection, workspace],
  );

  useEffect(() => {
    if (!selection) {
      retainedModelRef.current = null;
      if (enabled && isExplorerActive) {
        showMobileAgent();
      }
      return;
    }
    if (!isExplorerActive) {
      retainedModelRef.current = null;
      return;
    }
    if (resolvedModel) {
      retainedModelRef.current = resolvedModel;
    }
  }, [enabled, isExplorerActive, resolvedModel, selection, showMobileAgent]);

  return selection ? (resolvedModel ?? (isExplorerActive ? retainedModelRef.current : null)) : null;
}

export function CompactExplorerSidebarHost({
  children,
  enabled,
}: {
  children: ReactNode;
  enabled: boolean;
  presentation?: "overlay" | "dock";
}) {
  const model = useActiveCompactExplorerSidebarModel(enabled);
  const showMobileAgent = usePanelStore((state) => state.showMobileAgent);
  const { pathname } = useLocation();
  const active = enabled && parseHostWorkspaceRouteFromPathname(pathname) ? model : null;
  useCompactPanelSwipe(active);
  const key = active?.persistenceKey;
  const [current, setCurrent] = useState<{ key: string; target: CompactPreviewTarget } | null>(
    null,
  );
  // Discard the old target before children can mount it under a different workspace.
  if (current && current.key !== key) setCurrent(null);
  const setPreview = useCallback(
    (target: CompactPreviewTarget | null) => {
      setCurrent(key && target ? { key, target } : null);
    },
    [key],
  );
  const context = useMemo(
    () => (key ? { key, preview: current?.target ?? null, setPreview } : null),
    [key, current, setPreview],
  );
  const handleOpenFile = useCallback(
    (filePath: string) => {
      const location = normalizeWorkspaceFileLocation({ path: filePath });
      if (!location) return;
      showMobileAgent();
      setPreview(createWorkspaceFileTabTarget(location));
    },
    [showMobileAgent, setPreview],
  );

  return (
    <CompactReviewProvider workspaceKey={key}>
      <CompactPreviewContext.Provider value={context}>
        {children}
        {enabled && model ? (
          <DiffDocumentWorkspaceCacheProvider key={model.persistenceKey}>
            <CompactExplorerSidebar
              serverId={model.serverId}
              workspaceId={model.workspaceId}
              workspaceRoot={model.workspaceRoot}
              isGit={model.isGit}
              onOpenFile={handleOpenFile}
            />
          </DiffDocumentWorkspaceCacheProvider>
        ) : null}
      </CompactPreviewContext.Provider>
    </CompactReviewProvider>
  );
}
