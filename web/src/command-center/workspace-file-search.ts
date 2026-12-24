import { skipToken, useQueryClient, type QueryClient, type QueryKey } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useState } from "react";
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
  /** Same-client reconnect notification; never part of the directory identity or result. */
  epoch: number;
}

interface FileSearchRequest {
  serverId: string;
  cwd: string;
  query: string;
}

interface AppliedConnectionScope {
  serverId: string;
  connection: WorkspaceFileSearchConnection | null;
  epoch: number;
  connected: boolean;
}

function connectionScopeChange(previous: AppliedConnectionScope, current: AppliedConnectionScope) {
  const serverChanged = previous.serverId !== current.serverId;
  const connectionReplaced = previous.connection !== current.connection;
  const epochAdvanced = previous.epoch !== current.epoch;
  const connectivityChanged = previous.connected !== current.connected;
  return {
    serverChanged,
    connectionNeedsRefresh:
      !serverChanged && (connectionReplaced || epochAdvanced || connectivityChanged),
  };
}

function resetServerFileSearchQueries(queryClient: QueryClient, serverId: string): void {
  const serverQueryKey = ["command-center-files", serverId] as const;
  void queryClient.cancelQueries({ queryKey: serverQueryKey });
  for (const queryInCache of queryClient.getQueryCache().findAll({ queryKey: serverQueryKey })) {
    queryInCache.reset();
  }
}

function cancelUnsharedFileSearchQuery(queryClient: QueryClient, queryKey: QueryKey): void {
  const queryInCache = queryClient.getQueryCache().find({ queryKey, exact: true });
  if (queryInCache && queryInCache.getObserversCount() <= 1) {
    void queryClient.cancelQueries({ queryKey, exact: true });
  }
}

function fileSearchQuery(
  connection: WorkspaceFileSearchConnection | null,
  request: FileSearchRequest,
) {
  const { serverId, cwd, query } = request;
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
    return { serverId, cwd, entries };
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
  const queryClient = useQueryClient();
  const query = useDebouncedValue(input.query, input.query.trim() ? FILE_SEARCH_DEBOUNCE_MS : 0);
  const active = input.enabled && cwd !== null;
  const online = connected && Boolean(connection);
  const debouncing = input.query !== query;
  const queryKey = useMemo(
    () => workspaceFileSearchQueryKey(serverId, cwd, query),
    [serverId, cwd, query],
  );

  // Directory identity is (serverId, cwd, query). The connection epoch counts online
  // transitions on one DaemonConnection, so connection replacement and same-client
  // reconnects are refresh notifications here rather than query key or result fields.
  const [appliedConnectionScope, setAppliedConnectionScope] = useState<AppliedConnectionScope>(
    () => ({
      serverId,
      connection,
      epoch,
      connected,
    }),
  );
  const { serverChanged, connectionNeedsRefresh } = connectionScopeChange(appliedConnectionScope, {
    serverId,
    connection,
    epoch,
    connected,
  });
  const refreshingScope = connectionNeedsRefresh && active && online;

  const enabled = active && online && !debouncing && !connectionNeedsRefresh;
  const queryFn = fileSearchQuery(connection, { serverId, cwd: cwd ?? "", query });
  const search = useFetchQuery({
    queryKey,
    enabled,
    dataShape: "list",
    staleTimeMs: 0,
    gcTime: 0,
    retry: false,
    queryFn,
  });

  useEffect(() => {
    if (!serverChanged && !connectionNeedsRefresh) return;
    if (connectionNeedsRefresh) resetServerFileSearchQueries(queryClient, serverId);
    setAppliedConnectionScope({ serverId, connection, epoch, connected });
  }, [connection, connectionNeedsRefresh, connected, epoch, queryClient, serverChanged, serverId]);

  // A key change or unmount must not leave an old directory request in flight to be
  // picked up by a later visit to the same directory.
  useEffect(
    () => () => cancelUnsharedFileSearchQuery(queryClient, queryKey),
    [queryClient, queryKey],
  );

  const pending = debouncing || refreshingScope || search.isFetching || search.isPending;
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
        query: input.query,
        data: refreshingScope ? null : search.data,
      }),
    [active, cwd, failed, input.query, loading, refreshingScope, search.data, serverId],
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
