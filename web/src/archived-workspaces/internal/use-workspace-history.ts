import { useCallback, useMemo, useSyncExternalStore } from "react";
import { useFetchInfiniteQuery } from "@/data/query";
import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import { getHostRuntimeStore, isHostRuntimeConnected, useHosts } from "@/runtime/host-runtime";

const PAGE_SIZE = 20;

type ArchivePage = Awaited<ReturnType<WorkspaceGitClient["listArchivedWorkspaces"]>>;
type CursorByHost = Record<string, ArchivePage["nextCursor"]>;
export type WorkspaceHistoryRow = ArchivePage["workspaces"][number] & {
  serverId: string;
  serverName: string;
};

export function useWorkspaceHistory(
  selectedServerId: string | null,
  search: string,
  enabled = true,
) {
  const runtime = getHostRuntimeStore();
  useSyncExternalStore(
    (notify) => runtime.subscribeAll(notify),
    () => (enabled ? runtime.getVersion() : null),
    () => (enabled ? runtime.getVersion() : null),
  );
  const hosts = useHosts()
    .filter((host) => selectedServerId === null || host.serverId === selectedServerId)
    .map(({ serverId, label }) => {
      const snapshot = runtime.getSnapshot(serverId);
      return {
        serverId,
        label,
        epoch: snapshot?.connectionEpoch,
        client: isHostRuntimeConnected(snapshot)
          ? runtime.getDaemonConnection(serverId)?.workspaceGit
          : undefined,
      };
    });
  const initialPageParam: CursorByHost = Object.fromEntries(
    hosts.filter(({ client }) => client).map(({ serverId }) => [serverId, null]),
  );
  const query = useFetchInfiniteQuery({
    staleTimeMs: 0,
    queryKey: [
      "workspace-archive-history",
      search,
      hosts.map(({ serverId, epoch, client }) => [serverId, epoch, Boolean(client)]),
    ],
    enabled: enabled && Object.keys(initialPageParam).length > 0,
    // Re-entering History after recovery reloads the archive from the Host.
    gcTime: search ? 30_000 : 0,
    initialPageParam,
    queryFn: async ({ pageParam }) => {
      const targets = hosts.filter(({ serverId }) => Object.hasOwn(pageParam, serverId));
      const responses = await Promise.allSettled(
        targets.map(async ({ serverId, client }) => {
          if (!client) throw new Error("Host disconnected");
          const before = pageParam[serverId];
          return client.listArchivedWorkspaces({
            limit: PAGE_SIZE,
            ...(search ? { query: search } : {}),
            ...(before ? { before } : {}),
          });
        }),
      );
      const rows: WorkspaceHistoryRow[] = [];
      const errors: string[] = [];
      const next: CursorByHost = {};
      for (const [index, result] of responses.entries()) {
        const host = targets[index];
        if (result.status === "rejected") {
          errors.push(host.serverId);
          continue;
        }
        rows.push(
          ...result.value.workspaces.map((row) => ({
            ...row,
            serverId: host.serverId,
            serverName: host.label,
          })),
        );
        if (result.value.nextCursor) next[host.serverId] = result.value.nextCursor;
      }
      return { rows, errors, next };
    },
    getNextPageParam: ({ next }) => (Object.keys(next).length > 0 ? next : undefined),
  });

  const sortedRows = useMemo(() => {
    const rows = new Map<string, WorkspaceHistoryRow>();
    for (const page of query.data?.pages ?? [])
      for (const row of page.rows) rows.set(JSON.stringify([row.serverId, row.workspaceId]), row);
    return [...rows.values()].sort((a, b) => Date.parse(b.archivedAt) - Date.parse(a.archivedAt));
  }, [query.data]);
  const failedHosts = new Set(
    hosts.filter(({ client }) => !client).map(({ serverId }) => serverId),
  );
  for (const page of query.data?.pages ?? []) {
    for (const id of page.errors) failedHosts.add(id);
  }
  const { fetchNextPage, refetch } = query;
  const loadMore = useCallback(() => {
    if (enabled && query.hasNextPage && !query.isFetching) void fetchNextPage();
  }, [enabled, fetchNextPage, query.hasNextPage, query.isFetching]);
  const refresh = useCallback(() => void refetch(), [refetch]);
  return {
    rows: sortedRows,
    failedHosts: hosts.filter(({ serverId }) => failedHosts.has(serverId)),
    isError: query.isError || (hosts.length > 0 && failedHosts.size === hosts.length),
    isLoading: query.isLoading,
    isFetching: query.isFetching,
    hasMore: query.hasNextPage,
    loadMore,
    refresh,
  };
}
