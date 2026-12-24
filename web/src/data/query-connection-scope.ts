import {
  skipToken,
  type QueryCache,
  type QueryClient,
  type QueryFunction,
  type QueryKey,
  type QueryState,
} from "@tanstack/react-query";

// Directory-backed caches stay keyed by (serverId, cwd[, query]). The connection
// scope is owned by the query cache entry and only advances when a fetch for that
// scope actually settles, so mutable observer options never relabel cached data.
export interface QueryConnectionScope {
  serverId: string;
  connection: object | null;
  epoch: number;
  connected: boolean;
}

interface QueryConnectionFetch {
  scope: QueryConnectionScope;
}

interface QueryConnectionOwnership {
  resultScope: QueryConnectionScope | null;
  settledScope: QueryConnectionScope | null;
  activeFetch: QueryConnectionFetch | null;
}

const ownershipKey = Symbol("byspace.queryConnectionOwnership");
const subscribed = Symbol("byspace.queryConnectionCacheSubscription");

interface ConnectionScopedQuery {
  readonly state: Pick<QueryState, "fetchStatus" | "isInvalidated" | "status">;
  readonly [ownershipKey]?: QueryConnectionOwnership;
}

function queryConnectionOwnership(query: ConnectionScopedQuery): QueryConnectionOwnership {
  if (query[ownershipKey]) return query[ownershipKey];
  const created: QueryConnectionOwnership = {
    resultScope: null,
    settledScope: null,
    activeFetch: null,
  };
  Object.defineProperty(query, ownershipKey, { value: created });
  return created;
}

function subscribeToQueryCache(cache: QueryCache): void {
  if (subscribed in cache) return;
  cache.subscribe((event) => {
    if (event.type !== "updated") return;
    const { action, query } = event;
    if (action.type !== "success" && action.type !== "error") return;
    if (action.type === "success" && action.manual) return;
    const scoped: ConnectionScopedQuery = query;
    const ownership = scoped[ownershipKey];
    if (!ownership?.activeFetch) return;
    const { scope } = ownership.activeFetch;
    ownership.activeFetch = null;
    ownership.settledScope = scope;
    if (action.type === "success" || query.state.data === undefined) {
      ownership.resultScope = scope;
    }
  });
  Object.defineProperty(cache, subscribed, { value: true });
}

function activeFetchScope(query: ConnectionScopedQuery): QueryConnectionScope | null {
  if (query.state.fetchStatus === "idle") return null;
  return query[ownershipKey]?.activeFetch?.scope ?? null;
}

export function queryConnectionScope(
  query: ConnectionScopedQuery | undefined,
): QueryConnectionScope | null {
  return query?.[ownershipKey]?.resultScope ?? null;
}

// TanStack can retain a different key's last successful data while this key is
// pending. Its producing query, not the new request, owns those rows.
export function keepPreviousConnectionData(scope: QueryConnectionScope) {
  return function previousData<T>(
    data: T | undefined,
    previous: ConnectionScopedQuery | undefined,
  ) {
    const source = queryConnectionScope(previous);
    if (!source || !sameQueryConnectionScope(source, scope)) return undefined;
    return data;
  };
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
  if (!query) return false;
  const settled = query[ownershipKey]?.settledScope;
  if (settled && !sameQueryConnectionScope(settled, scope)) return true;
  const active = activeFetchScope(query);
  return active !== null && !sameQueryConnectionScope(active, scope);
}

export interface QueryConnectionScopeStatus {
  scopeChanged: boolean;
  refreshPending: boolean;
}

export function inspectQueryConnectionScope(
  query: ConnectionScopedQuery | undefined,
  scope: QueryConnectionScope,
): QueryConnectionScopeStatus {
  const scopeChanged = queryNeedsConnectionRefresh(query, scope);
  const state = query?.state;
  const invalidated =
    state?.isInvalidated === true && (state.fetchStatus !== "idle" || state.status !== "error");
  const refreshPending = scopeChanged || invalidated;
  return { scopeChanged, refreshPending };
}

interface ConnectionFetchInput extends QueryConnectionFetch {
  query: ConnectionScopedQuery;
  signal: AbortSignal;
}

function beginConnectionFetch(input: ConnectionFetchInput): void {
  const { query, scope, signal } = input;
  if (signal.aborted) return;
  const ownership = queryConnectionOwnership(query);
  const fetch = { scope };
  ownership.activeFetch = fetch;
  signal.addEventListener(
    "abort",
    () => {
      if (ownership.activeFetch === fetch) ownership.activeFetch = null;
    },
    { once: true },
  );
}

export function trackQueryConnectionScope<TQueryFnData, TQueryKey extends QueryKey>(
  scope: QueryConnectionScope,
  queryFn: QueryFunction<TQueryFnData, TQueryKey>,
): QueryFunction<TQueryFnData, TQueryKey> {
  return function trackedQueryFunction(context) {
    const cache = context.client.getQueryCache();
    subscribeToQueryCache(cache);
    const query = cache.find({ queryKey: context.queryKey, exact: true });
    if (query) beginConnectionFetch({ query, scope, signal: context.signal });
    return queryFn(context);
  };
}

export interface ConnectionScopeQueryRefreshInput {
  queryClient: QueryClient;
  queryKey: QueryKey;
  connectionScope: QueryConnectionScope;
  requestEnabled: boolean;
  invalidateQueryKey: QueryKey;
  invalidateExact: boolean;
  queryFn: QueryFunction<unknown> | typeof skipToken;
}

export function refreshQueryAfterConnectionScopeChange(
  input: ConnectionScopeQueryRefreshInput,
): () => void {
  let cancelled = false;
  queueMicrotask(() => {
    if (cancelled || !input.requestEnabled || typeof input.queryFn !== "function") return;
    const query = input.queryClient.getQueryCache().find({
      queryKey: input.queryKey,
      exact: true,
    });
    if (!query || !query.isActive() || !queryNeedsConnectionRefresh(query, input.connectionScope)) {
      return;
    }
    const active = activeFetchScope(query);
    if (active && sameQueryConnectionScope(active, input.connectionScope)) return;
    if (query.state.fetchStatus !== "idle") {
      void input.queryClient.cancelQueries({ queryKey: input.queryKey, exact: true });
    }
    void input.queryClient.invalidateQueries({
      queryKey: input.invalidateQueryKey,
      exact: input.invalidateExact,
      refetchType: "none",
      predicate: (candidate) => queryNeedsConnectionRefresh(candidate, input.connectionScope),
    });
    // The observer owns the error state; don't surface a second unhandled rejection.
    const options = { ...query.options, queryFn: input.queryFn };
    void query.fetch(options, { cancelRefetch: false }).catch(() => undefined);
  });
  return () => {
    cancelled = true;
  };
}
