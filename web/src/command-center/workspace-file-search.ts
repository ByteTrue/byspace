import { skipToken, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo } from "react";
import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import { useFetchQuery } from "@/data/query";
import {
  inspectQueryConnectionScope,
  refreshQueryAfterConnectionScopeChange,
  trackQueryConnectionScope,
  type QueryConnectionScope,
} from "@/data/query-connection-scope";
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

export type WorkspaceFileSearchConnection = Pick<WorkspaceGitClient, "getDirectorySuggestions">;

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

function abortedFileSearchError(): Error {
  const error = new Error("Workspace file search aborted");
  error.name = "AbortError";
  return error;
}

function fileSearchQuery(
  connectionScope: QueryConnectionScope,
  connection: WorkspaceFileSearchConnection | null,
  request: FileSearchRequest,
) {
  const { serverId, cwd, query } = request;
  if (!connection || !cwd) return skipToken;
  return trackQueryConnectionScope(
    connectionScope,
    async function searchFiles({
      signal,
    }: {
      signal: AbortSignal;
    }): Promise<WorkspaceFileSearchResult | null> {
      if (signal.aborted) throw abortedFileSearchError();
      const payload = await connection.getDirectorySuggestions({
        cwd,
        query,
        includeFiles: true,
        includeDirectories: false,
        limit: FILE_SEARCH_LIMIT,
      });
      if (signal.aborted) throw abortedFileSearchError();
      if (payload.error) return null;
      const entries = payload.entries.map(({ path }) => describeWorkspaceFilePath(path));
      return { serverId, cwd, entries };
    },
  );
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
  const connectionScope = useMemo<QueryConnectionScope>(
    () => ({ serverId, connection, epoch, connected }),
    [serverId, connection, epoch, connected],
  );
  const cachedQuery = queryClient.getQueryCache().find({ queryKey, exact: true });
  const scopeStatus = inspectQueryConnectionScope(cachedQuery, connectionScope);
  const connectionScopeChanged = scopeStatus.scopeChanged;
  const requestEnabled = active && online && !debouncing;
  const refreshingScope = scopeStatus.refreshPending && active && online;

  const queryFn = useMemo(
    () =>
      fileSearchQuery(connectionScope, connection, {
        serverId,
        cwd: cwd ?? "",
        query,
      }),
    [connection, connectionScope, cwd, query, serverId],
  );
  const search = useFetchQuery({
    queryKey,
    enabled: requestEnabled,
    dataShape: "list",
    connectionScope,
    staleTimeMs: 0,
    gcTime: 0,
    retry: false,
    queryFn,
  });

  useEffect(() => {
    if (!connectionScopeChanged) return;
    return refreshQueryAfterConnectionScopeChange({
      queryClient,
      queryKey,
      connectionScope,
      requestEnabled,
      invalidateQueryKey: queryKey,
      invalidateExact: true,
      queryFn,
    });
  }, [connectionScope, connectionScopeChanged, queryClient, queryFn, queryKey, requestEnabled]);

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
  const connection = useHostRuntimeConnection(serverId)?.workspaceGit ?? null;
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
