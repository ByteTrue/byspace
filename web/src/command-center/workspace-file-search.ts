import { skipToken } from "@tanstack/react-query";
import { useCallback, useMemo } from "react";
import { useFetchQuery } from "@/data/query";
import { useDebouncedValue } from "@/lib/use-debounced-value";
import {
  useHostRuntimeConnection,
  useHostRuntimeConnectionEpoch,
  useHostRuntimeIsConnected,
} from "@/runtime/host-runtime";
import { openWorkspaceFileFromExplorer } from "@/screens/workspace/workspace-file-open-command";
import { scorePathMatch } from "@/protocol/search/text-match";
import { useActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { usePanelStore } from "@/stores/panel-store";
import { useWorkspaceDirectory } from "@/stores/session-store-hooks";
import { useWorkspaceLayoutStore } from "@/stores/workspace-layout-store";
import { clearCommandCenterFocusRestoreElement } from "@/command-center/command-center-focus-restore";
import { buildWorkspaceTabPersistenceKey } from "@/workspace-tabs/model";
import {
  describeWorkspaceFilePath,
  type WorkspaceFileSearchEntry,
} from "./workspace-file-search-model";

const FILE_SEARCH_DEBOUNCE_MS = 100;
const FILE_SEARCH_LIMIT = 100;

export function useWorkspaceFileSearch(input: { enabled: boolean; query: string }): {
  entries: readonly WorkspaceFileSearchEntry[];
  loading: boolean;
  failed: boolean;
  openFile(path: string): void;
} {
  const selection = useActiveWorkspaceSelection();
  const serverId = selection?.serverId ?? "";
  const workspaceId = selection?.workspaceId ?? null;
  const cwd = useWorkspaceDirectory(serverId, workspaceId);
  const connection = useHostRuntimeConnection(serverId);
  const connected = useHostRuntimeIsConnected(serverId);
  const epoch = useHostRuntimeConnectionEpoch(serverId);
  const query = useDebouncedValue(input.query, input.query.trim() ? FILE_SEARCH_DEBOUNCE_MS : 0);
  const active = input.enabled && cwd !== null;
  const online = connected && Boolean(connection);
  const debouncing = input.query !== query;
  const search = useFetchQuery({
    queryKey: ["command-center-files", serverId, workspaceId, cwd, query],
    enabled: active && online && !debouncing,
    dataShape: "list",
    staleTimeMs: 0,
    gcTime: 0,
    retry: false,
    queryFn:
      connection && cwd
        ? async () => {
            const payload = await connection.getDirectorySuggestions({
              cwd,
              query,
              includeFiles: true,
              includeDirectories: false,
              limit: FILE_SEARCH_LIMIT,
            });
            if (payload.error) throw new Error(payload.error);
            return {
              serverId,
              workspaceId,
              cwd,
              epoch,
              entries: payload.entries.map(({ path }) => describeWorkspaceFilePath(path)),
            };
          }
        : skipToken,
  });
  const loading = active && online && (debouncing || search.isFetching || search.isPending);
  const failed = active && (!online || (!loading && search.isError));

  const openFile = useCallback(
    (path: string) => {
      if (!serverId || !workspaceId) return;
      clearCommandCenterFocusRestoreElement();
      openWorkspaceFileFromExplorer({
        filePath: path,
        persistenceKey: buildWorkspaceTabPersistenceKey({ serverId, workspaceId }),
        closeExplorerAfterOpen: true,
        showMobileAgent: usePanelStore.getState().showMobileAgent,
        openWorkspaceTabInFocusedPane: (workspaceKey, target, placement) =>
          useWorkspaceLayoutStore.getState().openTab({
            workspaceKey,
            target,
            intent: "reveal",
            placement,
          }),
        focusWorkspaceTab: useWorkspaceLayoutStore.getState().focusTab,
      });
    },
    [serverId, workspaceId],
  );

  // Keep matching rows while typing, but never carry them across a workspace or reconnect.
  const entries = useMemo(() => {
    const data = search.data;
    if (
      !active ||
      failed ||
      !data ||
      data.serverId !== serverId ||
      data.workspaceId !== workspaceId ||
      data.cwd !== cwd ||
      data.epoch !== epoch
    ) {
      return [];
    }
    if (!loading) return data.entries;
    return data.entries.filter((entry) => scorePathMatch(input.query.trim(), entry.path));
  }, [active, cwd, epoch, failed, input.query, loading, search.data, serverId, workspaceId]);

  return { entries, loading, failed, openFile };
}
