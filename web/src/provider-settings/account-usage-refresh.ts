import type { QueryClient } from "@tanstack/react-query";
import type { BySpaceProviderUsageResult } from "@/daemon";

export interface UsageConnection {
  listProviderAccountUsage(options: {
    sourceId: string;
    refresh: true;
  }): Promise<BySpaceProviderUsageResult>;
}

interface RefreshOptions {
  queryClient: QueryClient;
  connection: UsageConnection;
  serverId: string;
  sourceId: string;
}

// Native requests cannot be recalled, but stale replies must not resurrect a removed
// host, overwrite newer quota, or cross a provider-configuration invalidation.
const activeRefreshes = new WeakMap<QueryClient, Map<string, AbortController>>();

export async function refreshAccountUsage({
  queryClient,
  connection,
  serverId,
  sourceId,
}: RefreshOptions) {
  let active = activeRefreshes.get(queryClient);
  if (!active) {
    active = new Map();
    activeRefreshes.set(queryClient, active);
  }
  const key = JSON.stringify([serverId, sourceId]);
  active.get(key)?.abort();
  const controller = new AbortController();
  active.set(key, controller);
  const queryKey = ["host", serverId, "provider-account-usage"];
  const unsubscribe = queryClient.getQueryCache().subscribe((event) => {
    const matches = queryKey.every((part, index) => event.query.queryKey[index] === part);
    if (!matches) return;
    const invalidated = event.type === "updated" && event.action.type === "invalidate";
    if (event.type === "removed" || invalidated) controller.abort();
  });
  try {
    // A cached list started before this explicit request must not land afterwards.
    await queryClient.cancelQueries({ queryKey });
    if (controller.signal.aborted) return;
    const result = await connection.listProviderAccountUsage({ sourceId, refresh: true });
    if (controller.signal.aborted) return;
    queryClient.setQueriesData<BySpaceProviderUsageResult["providers"]>(
      { queryKey },
      (previous) => {
        if (!previous?.some((report) => report.sourceId === sourceId)) return previous;
        return previous.filter((report) => report.sourceId !== sourceId).concat(result.providers);
      },
    );
  } catch (error) {
    if (!controller.signal.aborted) throw error;
  } finally {
    unsubscribe();
    if (active.get(key) === controller) active.delete(key);
  }
}
