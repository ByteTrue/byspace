import { useCallback, useEffect, useMemo, type ReactElement, type ReactNode } from "react";
import { skipToken, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useFetchQuery } from "@/data/query";
import { useDebouncedValue } from "@/lib/use-debounced-value";
import {
  inspectQueryConnectionScope,
  refreshQueryAfterConnectionScopeChange,
  trackQueryConnectionScope,
} from "@/data/query-connection-scope";
import { Button } from "@/ui/button";
import {
  useHostRuntimeConnection,
  useHostRuntimeConnectionEpoch,
  useHostRuntimeIsConnected,
} from "@/runtime/host-runtime";
import { Spinner } from "@/ui/spinner";
import { resolveFileFilterView, type FileFilterMatch, type FileFilterResponse } from "./model";

export const FILE_FILTER_QUERY_KEY = "fileExplorerFilter";

const FILTER_DEBOUNCE_MS = 100;
const FILTER_LIMIT = 100;

function useFilterSearch(
  serverId: string,
  cwd: string,
  normalizedQuery: string,
  showHiddenFiles: boolean,
) {
  const connection = useHostRuntimeConnection(serverId)?.workspaceGit ?? null;
  const connected = useHostRuntimeIsConnected(serverId);
  const epoch = useHostRuntimeConnectionEpoch(serverId);
  const queryClient = useQueryClient();
  const debouncedQuery = useDebouncedValue(normalizedQuery, FILTER_DEBOUNCE_MS);
  const debouncing = normalizedQuery.length > 1 && debouncedQuery !== normalizedQuery;
  const online = connected && Boolean(connection);
  const enabled = online && Boolean(cwd && normalizedQuery) && !debouncing;
  const queryKey = useMemo(
    () => [FILE_FILTER_QUERY_KEY, serverId, cwd, normalizedQuery],
    [serverId, cwd, normalizedQuery],
  );
  const connectionScope = useMemo(
    () => ({ serverId, connection, epoch, connected }),
    [serverId, connection, epoch, connected],
  );
  const cached = queryClient.getQueryCache().find({ queryKey, exact: true });
  const { scopeChanged } = inspectQueryConnectionScope(cached, connectionScope);
  const queryFn = useMemo(() => {
    if (!connection || !connected) return skipToken;
    return trackQueryConnectionScope(connectionScope, async ({ signal }) => {
      const response = await connection.getDirectorySuggestions({
        query: normalizedQuery,
        cwd,
        includeFiles: true,
        includeDirectories: true,
        limit: FILTER_LIMIT,
      });
      signal.throwIfAborted();
      if (response.error) throw new Error(response.error);
      return { query: normalizedQuery, entries: response.entries };
    });
  }, [connection, connected, connectionScope, cwd, normalizedQuery]);
  // Only this exact key may supply offline rows. A list placeholder can be
  // owned by a different directory or even a different Host.
  const search = useFetchQuery<FileFilterResponse>({
    dataShape: "value",
    staleTimeMs: 0,
    gcTime: 0,
    retry: false,
    queryKey,
    enabled,
    queryFn,
  });
  useEffect(() => {
    if (!online) {
      void queryClient.cancelQueries({ queryKey, exact: true });
      return;
    }
    if (!scopeChanged) return;
    return refreshQueryAfterConnectionScopeChange({
      queryClient,
      queryKey,
      connectionScope,
      requestEnabled: enabled,
      invalidateQueryKey: queryKey,
      invalidateExact: true,
      queryFn,
    });
  }, [online, scopeChanged, queryClient, queryKey, connectionScope, enabled, queryFn]);

  const view = resolveFileFilterView({
    query: normalizedQuery,
    response: online && scopeChanged ? undefined : search.data,
    error: online ? search.error?.message || null : null,
    isFetching: online && (search.isFetching || debouncing || scopeChanged),
    showHiddenFiles,
  });
  const { refetch } = search;
  const retry = useCallback(() => {
    void refetch();
  }, [refetch]);
  return { view, online, retry, canRetry: enabled && !search.isFetching };
}

export function FileFilterResults({
  serverId,
  cwd,
  query,
  showHiddenFiles,
  renderMatch,
}: {
  serverId: string;
  cwd: string;
  query: string;
  showHiddenFiles: boolean;
  renderMatch: (match: FileFilterMatch) => ReactNode;
}): ReactElement | null {
  const { t } = useTranslation();
  const { view, online, retry, canRetry } = useFilterSearch(
    serverId,
    cwd,
    query.trim(),
    showHiddenFiles,
  );
  const rows =
    view.status === "results" ? (
      <div data-testid="file-filter-results" className="min-h-0 flex-1 overflow-y-auto px-1.5 py-2">
        {view.matches.map(renderMatch)}
      </div>
    ) : null;
  if (!online || view.status === "error") {
    return (
      <>
        <div role="alert" className="flex items-center gap-2 px-3 py-3 text-xs text-destructive">
          <span className="min-w-0 flex-1 break-words">
            {view.status === "error"
              ? view.message
              : t("common.errors.daemonConnectionDisconnected")}
          </span>
          <Button variant="outline" size="xs" disabled={!canRetry} onClick={retry}>
            {t("common.actions.retry")}
          </Button>
        </div>
        {rows}
      </>
    );
  }

  if (view.status === "loading") {
    return (
      <div className="flex items-center gap-2 px-3 py-3 text-xs text-muted-foreground">
        <Spinner className="size-3.5" />
        <span>{t("workspace.fileExplorer.filter.loading")}</span>
      </div>
    );
  }

  if (view.status === "empty") {
    return (
      <p className="px-3 py-3 text-xs text-muted-foreground">
        {t("workspace.fileExplorer.filter.empty")}
      </p>
    );
  }

  return rows;
}
