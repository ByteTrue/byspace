import type { Query, QueryClient, QueryKey } from "@tanstack/react-query";

// Directory-backed caches stay keyed by (serverId, cwd[, query]). The connection
// scope is query metadata so a cached result can be attributed to the connection
// that requested it without widening the key or mirroring React state.
export interface QueryConnectionScope {
  serverId: string;
  connection: object | null;
  epoch: number;
  connected: boolean;
}

interface ConnectionScopedQuery {
  readonly meta: { readonly connectionScope?: unknown } | undefined;
  readonly state: {
    readonly dataUpdateCount: number;
    readonly errorUpdateCount: number;
    readonly isInvalidated: boolean;
    readonly fetchStatus: "idle" | "fetching" | "paused";
    readonly status: "pending" | "error" | "success";
  };
}

function isQueryConnectionScope(value: unknown): value is QueryConnectionScope {
  if (typeof value !== "object" || value === null) return false;
  if (!("serverId" in value) || typeof value.serverId !== "string") return false;
  if (!("connection" in value)) return false;
  const { connection } = value;
  if (connection !== null && typeof connection !== "object") return false;
  if (!("epoch" in value) || typeof value.epoch !== "number") return false;
  if (!("connected" in value) || typeof value.connected !== "boolean") return false;
  return true;
}

export function queryConnectionScope(
  query: ConnectionScopedQuery | undefined,
): QueryConnectionScope | null {
  const stored = query?.meta?.connectionScope;
  return isQueryConnectionScope(stored) ? stored : null;
}

export function sameQueryConnectionScope(
  left: QueryConnectionScope,
  right: QueryConnectionScope,
): boolean {
  return (
    left.serverId === right.serverId &&
    left.connection === right.connection &&
    left.epoch === right.epoch &&
    left.connected === right.connected
  );
}

export function queryNeedsConnectionRefresh(
  query: ConnectionScopedQuery | undefined,
  scope: QueryConnectionScope,
): boolean {
  const stored = queryConnectionScope(query);
  return stored !== null && !sameQueryConnectionScope(stored, scope);
}

export function isQueryConnectionRefreshPending(
  query: ConnectionScopedQuery | undefined,
  scope: QueryConnectionScope,
): boolean {
  if (queryNeedsConnectionRefresh(query, scope)) return true;
  const state = query?.state;
  if (state?.isInvalidated !== true) return false;
  return state.fetchStatus !== "idle" || state.status !== "error";
}

export interface QueryConnectionScopeStatus {
  scopeChanged: boolean;
  refreshPending: boolean;
  observedUpdateCount: number;
  wasFetching: boolean;
}

export function inspectQueryConnectionScope(
  query: ConnectionScopedQuery | undefined,
  scope: QueryConnectionScope,
): QueryConnectionScopeStatus {
  return {
    scopeChanged: queryNeedsConnectionRefresh(query, scope),
    refreshPending: isQueryConnectionRefreshPending(query, scope),
    observedUpdateCount: (query?.state.dataUpdateCount ?? 0) + (query?.state.errorUpdateCount ?? 0),
    wasFetching: query?.state.fetchStatus !== "idle",
  };
}

// Refetch once after React Query has updated each observer's options for the new
// connection (its passive effect runs before this microtask). `cancelRefetch:
// false` lets a second observer join the first request instead of replacing it.
function refetchConnectionScopedQuery(queryClient: QueryClient, queryKey: QueryKey): void {
  queueMicrotask(() => {
    const query = queryClient.getQueryCache().find({ queryKey, exact: true });
    if (!query || query.getObserversCount() === 0) return;
    void query.fetch(undefined, { cancelRefetch: false }).catch(() => undefined);
  });
}

export interface ConnectionScopeQueryRefreshInput {
  queryClient: QueryClient;
  queryKey: QueryKey;
  connectionScope: QueryConnectionScope;
  observedUpdateCount: number;
  wasFetching: boolean;
  requestEnabled: boolean;
  invalidateQueryKey: QueryKey;
  invalidateExact: boolean;
}

export function refreshQueryAfterConnectionScopeChange(
  input: ConnectionScopeQueryRefreshInput,
): void {
  const { queryClient, queryKey } = input;
  const query = queryClient.getQueryCache().find({ queryKey, exact: true });
  if (!query) return;
  const updateCount = query.state.dataUpdateCount + query.state.errorUpdateCount;
  const freshRequestCompleted = !input.wasFetching && updateCount !== input.observedUpdateCount;
  if (!freshRequestCompleted && input.wasFetching) {
    void queryClient.cancelQueries({ queryKey, exact: true });
  }
  const isReplacedScopeQuery = (candidate: Query) =>
    (!freshRequestCompleted && candidate === query) ||
    queryNeedsConnectionRefresh(candidate, input.connectionScope);
  void queryClient.invalidateQueries({
    queryKey: input.invalidateQueryKey,
    exact: input.invalidateExact,
    refetchType: "none",
    predicate: isReplacedScopeQuery,
  });
  if (freshRequestCompleted || !input.requestEnabled || query.state.fetchStatus !== "idle") return;
  refetchConnectionScopedQuery(queryClient, queryKey);
}
