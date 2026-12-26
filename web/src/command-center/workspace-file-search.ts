import { skipToken } from "@tanstack/react-query";
import { useCallback, useMemo } from "react";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { useFetchQuery } from "@/data/query";
import { useDebouncedValue } from "@/lib/use-debounced-value";
import {
  useHostRuntimeConnection,
  useHostRuntimeConnectionEpoch,
  useHostRuntimeIsConnected,
} from "@/runtime/host-runtime";
import { openWorkspaceFileFromExplorer } from "@/screens/workspace/workspace-file-open-command";
import { useActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { usePanelStore } from "@/stores/panel-store";
import { useWorkspaceDirectory } from "@/stores/session-store-hooks";
import { useWorkspaceLayoutStore } from "@/stores/workspace-layout-store";
import { clearCommandCenterFocusRestoreElement } from "@/command-center/command-center-focus-restore";
import { buildWorkspaceTabPersistenceKey } from "@/workspace-tabs/model";
import {
  describeWorkspaceFilePath,
  selectWorkspaceFileSearchEntries,
  workspaceFileSearchQueryKey,
  type WorkspaceFileSearchEntry,
  type WorkspaceFileSearchResult,
} from "./workspace-file-search-model";

const FILE_SEARCH_DEBOUNCE_MS = 100;
const FILE_SEARCH_LIMIT = 100;

export type WorkspaceFileSearchConnection = Pick<DaemonConnection, "getDirectorySuggestions">;

export interface WorkspaceFileSearchQueryScope {
  serverId: string;
  cwd: string | null;
  connection: WorkspaceFileSearchConnection | null;
  connected: boolean;
  epoch: number;
}

interface FileSearchRequest {
  serverId: string;
  cwd: string;
  epoch: number;
  query: string;
}

function fileSearchQuery(
  connection: WorkspaceFileSearchConnection | null,
  request: FileSearchRequest,
) {
  const { serverId, cwd, epoch, query } = request;
  if (!connection || !cwd) return skipToken;
  return async function searchFiles(): Promise<WorkspaceFileSearchResult | null> {
    const payload = await connection.getDirectorySuggestions({
      cwd,
      query,
      includeFiles: true,
      includeDirectories: false,
      limit: FILE_SEARCH_LIMIT,
    });
    if (payload.error) return null;
    const entries = payload.entries.map(({ path }) => describeWorkspaceFilePath(path));
    return { serverId, cwd, epoch, entries };
  };
}

export function useWorkspaceFileSearchQuery(input: {
  enabled: boolean;
  query: string;
  scope: WorkspaceFileSearchQueryScope;
}): {
  entries: readonly WorkspaceFileSearchEntry[];
  loading: boolean;
  failed: boolean;
} {
  const { serverId, cwd, connection, connected, epoch } = input.scope;
  const query = useDebouncedValue(input.query, input.query.trim() ? FILE_SEARCH_DEBOUNCE_MS : 0);
  const active = input.enabled && cwd !== null;
  const online = connected && Boolean(connection);
  const debouncing = input.query !== query;
  const enabled = active && online && !debouncing;
  const queryFn = fileSearchQuery(connection, { serverId, cwd: cwd ?? "", epoch, query });
  const search = useFetchQuery({
    queryKey: workspaceFileSearchQueryKey(serverId, cwd, query),
    enabled,
    dataShape: "list",
    staleTimeMs: 0,
    gcTime: 0,
    retry: false,
    queryFn,
  });
  const pending = debouncing || search.isFetching || search.isPending;
  const loading = active && online && pending;
  const rejected = search.isError || search.data === null;
  const failed = active && (!online || (!loading && rejected));

  const entries = useMemo(
    () =>
      selectWorkspaceFileSearchEntries({
        active,
        failed,
        loading,
        serverId,
        cwd,
        epoch,
        query: input.query,
        data: search.data,
      }),
    [active, cwd, epoch, failed, input.query, loading, search.data, serverId],
  );

  return { entries, loading, failed };
}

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
  const { entries, loading, failed } = useWorkspaceFileSearchQuery({
    enabled: input.enabled,
    query: input.query,
    scope: { serverId, cwd, connection, connected, epoch },
  });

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

  return { entries, loading, failed, openFile };
}
