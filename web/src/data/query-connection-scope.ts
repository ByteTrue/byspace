import {
  skipToken,
  type QueryCache,
  type QueryClient,
  type QueryFunction,
  type QueryKey,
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
  token: symbol;
  scope: QueryConnectionScope;
}

interface QueryConnectionOwnership {
  resultScope: QueryConnectionScope | null;
  settledScope: QueryConnectionScope | null;
  activeFetch: QueryConnectionFetch | null;
}

interface ConnectionScopedQuery {
  readonly state: {
    readonly fetchStatus: "idle" | "fetching" | "paused";
    readonly isInvalidated: boolean;
    readonly status: "pending" | "error" | "success";
  };
}

const queryConnectionOwnershipKey: unique symbol = Symbol("byspace.queryConnectionOwnership");
const queryCacheSubscriptionKey: unique symbol = Symbol("byspace.queryConnectionCacheSubscription");

interface OwnedQuery extends ConnectionScopedQuery {
  readonly [queryConnectionOwnershipKey]: QueryConnectionOwnership;
}

interface SubscribedQueryCache extends QueryCache {
  readonly [queryCacheSubscriptionKey]: true;
}

function isOwnedQuery(query: ConnectionScopedQuery): query is OwnedQuery {
  return queryConnectionOwnershipKey in query;
}

function isSubscribedQueryCache(cache: QueryCache): cache is SubscribedQueryCache {
  return queryCacheSubscriptionKey in cache;
}

function readQueryConnectionOwnership(
  query: ConnectionScopedQuery | undefined,
): QueryConnectionOwnership | null {
  if (!query || !isOwnedQuery(query)) return null;
  return query[queryConnectionOwnershipKey];
}

function queryConnectionOwnership(query: ConnectionScopedQuery): QueryConnectionOwnership {
  if (isOwnedQuery(query)) return query[queryConnectionOwnershipKey];
  const created: QueryConnectionOwnership = {
    resultScope: null,
    settledScope: null,
    activeFetch: null,
  };
  Object.defineProperty(query, queryConnectionOwnershipKey, { value: created });
  return created;
}

function subscribeToQueryCache(cache: QueryCache): void {
  if (isSubscribedQueryCache(cache)) return;
  cache.subscribe((event) => {
    if (event.type !== "updated") return;
    const { action, query } = event;
    if (action.type !== "success" && action.type !== "error") return;
    if (action.type === "success" && action.manual) return;
    const ownership = readQueryConnectionOwnership(query);
    if (!ownership || !ownership.activeFetch) return;
    const { scope } = ownership.activeFetch;
    ownership.activeFetch = null;
    ownership.settledScope = scope;
    if (action.type === "success" || query.state.data === undefined) {
      ownership.resultScope = scope;
    }
  });
  Object.defineProperty(cache, queryCacheSubscriptionKey, { value: true });
}

function activeFetchScope(
  query: ConnectionScopedQuery,
  ownership: QueryConnectionOwnership | null,
): QueryConnectionScope | null {
  if (query.state.fetchStatus === "idle") return null;
  if (!ownership || !ownership.activeFetch) return null;
  return ownership.activeFetch.scope;
}

export function queryConnectionScope(
  query: ConnectionScopedQuery | undefined,
): QueryConnectionScope | null {
  if (!query) return null;
  const ownership = readQueryConnectionOwnership(query);
  if (!ownership) return null;
  return ownership.resultScope;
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
  const ownership = readQueryConnectionOwnership(query);
  if (!ownership) return false;
  if (ownership.settledScope !== null && !sameQueryConnectionScope(ownership.settledScope, scope)) {
    return true;
  }
  const active = activeFetchScope(query, ownership);
  return active !== null && !sameQueryConnectionScope(active, scope);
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
}

export function inspectQueryConnectionScope(
  query: ConnectionScopedQuery | undefined,
  scope: QueryConnectionScope,
): QueryConnectionScopeStatus {
  return {
    scopeChanged: queryNeedsConnectionRefresh(query, scope),
    refreshPending: isQueryConnectionRefreshPending(query, scope),
  };
}

function beginConnectionFetch(
  query: ConnectionScopedQuery,
  scope: QueryConnectionScope,
  signal: AbortSignal,
): void {
  if (signal.aborted) return;
  const ownership = queryConnectionOwnership(query);
  const token = Symbol("queryConnectionFetch");
  ownership.activeFetch = { token, scope };
  signal.addEventListener(
    "abort",
    () => {
      const current = readQueryConnectionOwnership(query);
      if (!current || !current.activeFetch || current.activeFetch.token !== token) return;
      current.activeFetch = null;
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
    if (query) beginConnectionFetch(query, scope, context.signal);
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
    if (cancelled) return;
    const query = input.queryClient.getQueryCache().find({
      queryKey: input.queryKey,
      exact: true,
    });
    if (!query || !query.isActive()) return;
    const ownership = readQueryConnectionOwnership(query);
    const active = activeFetchScope(query, ownership);
    const hasForeignActiveFetch =
      active !== null && !sameQueryConnectionScope(active, input.connectionScope);
    const needsRefresh = queryNeedsConnectionRefresh(query, input.connectionScope);
    if (hasForeignActiveFetch) {
      void input.queryClient.cancelQueries({ queryKey: input.queryKey, exact: true });
    }
    void input.queryClient.invalidateQueries({
      queryKey: input.invalidateQueryKey,
      exact: input.invalidateExact,
      refetchType: "none",
      predicate: (candidate) => queryNeedsConnectionRefresh(candidate, input.connectionScope),
    });
    if (!input.requestEnabled || typeof input.queryFn !== "function") return;
    if (!needsRefresh) return;
    const currentActive = activeFetchScope(query, readQueryConnectionOwnership(query));
    if (currentActive !== null && sameQueryConnectionScope(currentActive, input.connectionScope)) {
      return;
    }
    if (query.state.fetchStatus !== "idle") {
      void input.queryClient.cancelQueries({ queryKey: input.queryKey, exact: true });
    }
    const options = { ...query.options, queryFn: input.queryFn };
    void query.fetch(options, { cancelRefetch: false }).catch(() => undefined);
  });
  return () => {
    cancelled = true;
  };
}
