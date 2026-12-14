import { useEffect, useMemo, useState } from "react";
import { useShallow } from "zustand/shallow";
import { type AgentHistoryHostError, useAgentHistory } from "@/screens/use-agent-history";
import { useSessionStore } from "@/stores/session-store";
import { type ArchivedWorkspace, groupArchivedWorkspaces } from "./group";

const SEARCH_DEBOUNCE_MS = 180;

export function useDebouncedSearch(value: string): string {
  const trimmed = value.trim();
  const [debounced, setDebounced] = useState(trimmed);

  useEffect(() => {
    if (!trimmed) {
      setDebounced("");
      return;
    }
    const timer = setTimeout(() => setDebounced(trimmed), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [trimmed]);

  return trimmed ? debounced : "";
}

export interface ArchivedWorkspaceSearchResult {
  workspaces: ArchivedWorkspace[];
  isLoading: boolean;
  isInitialLoad: boolean;
  isError: boolean;
  hasMore: boolean;
  isLoadingMore: boolean;
  isSearchSupported: boolean;
  isSearchTruncated: boolean;
  isSearching: boolean;
  matchedByHost: boolean;
  pending: boolean;
  hostErrors: AgentHistoryHostError[];
  refreshAll: () => Promise<void>;
  loadMore: () => void;
}

export function useArchivedWorkspaceSearch(
  queryOrOptions:
    | string
    | {
        query: string;
        enabled?: boolean;
        requireQuery?: boolean;
      },
  maybeOptions?: {
    enabled?: boolean;
    requireQuery?: boolean;
  },
): ArchivedWorkspaceSearchResult {
  const options =
    typeof queryOrOptions === "string"
      ? {
          query: queryOrOptions,
          enabled: maybeOptions?.enabled,
          requireQuery: maybeOptions?.requireQuery ?? true,
        }
      : queryOrOptions;
  const enabled = options.enabled ?? true;
  const requireQuery = options.requireQuery ?? false;
  const trimmedQuery = options.query.trim();
  const search = useDebouncedSearch(options.query);
  const requested = enabled && (!requireQuery || trimmedQuery.length > 0);
  // A Host's fuzzy matches only belong to the query it actually searched.
  const shouldFetch = requested && (!requireQuery || search === trimmedQuery);

  const history = useAgentHistory({
    enabled: shouldFetch,
    search,
    keepPreviousResults: !requireQuery,
  });

  // Select the per-server workspaces maps by reference so `useShallow` stays
  // a cheap `Object.is` check on every store write while `CommandCenter` is
  // closed, instead of allocating fresh `Set`s on each snapshot.
  const workspacesByServer = useSessionStore(
    useShallow((state) => {
      if (!shouldFetch) {
        return undefined;
      }
      const next: Record<string, (typeof state.sessions)[string]["workspaces"]> = {};
      for (const [serverId, session] of Object.entries(state.sessions)) {
        if (session.workspaces.size > 0) {
          next[serverId] = session.workspaces;
        }
      }
      return next;
    }),
  );

  const activeIds = useMemo(() => {
    const byServer = new Map<string, ReadonlySet<string>>();
    if (!workspacesByServer) {
      return byServer;
    }
    for (const [serverId, workspaces] of Object.entries(workspacesByServer)) {
      byServer.set(serverId, new Set(workspaces.keys()));
    }
    return byServer;
  }, [workspacesByServer]);

  const workspaces = useMemo(
    () => (shouldFetch ? groupArchivedWorkspaces({ agents: history.agents, activeIds }) : []),
    [activeIds, history.agents, shouldFetch],
  );
  const isSearching = trimmedQuery !== search || history.isPreviousResults;
  const awaitingHistory = history.isLoading || history.isRevalidating || isSearching;
  const pending = requested && awaitingHistory;

  return {
    workspaces,
    isLoading: history.isLoading,
    isInitialLoad: history.isInitialLoad,
    isError: shouldFetch && history.isError,
    hasMore: history.hasMore,
    isLoadingMore: history.isLoadingMore,
    isSearchSupported: true,
    isSearchTruncated: history.isSearchTruncated,
    isSearching,
    matchedByHost: search.length > 0,
    pending,
    hostErrors: shouldFetch ? history.hostErrors : [],
    refreshAll: history.refreshAll,
    loadMore: history.loadMore,
  };
}
