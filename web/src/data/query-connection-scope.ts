import {
  skipToken,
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

interface PendingConnectionFetch {
  token: symbol;
  scope: QueryConnectionScope;
  previousResultScope: QueryConnectionScope | null;
  settled: boolean;
}

interface QueryConnectionOwnership {
  resultScope: QueryConnectionScope | null;
  pending: PendingConnectionFetch | null;
}

interface ConnectionScopedQuery {
  readonly state: {
    readonly fetchStatus: "idle" | "fetching" | "paused";
    readonly isInvalidated: boolean;
    readonly status: "pending" | "error" | "success";
  };
}

const queryConnectionOwnershipKey: unique symbol = Symbol("byspace.queryConnectionOwnership");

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

function isNullableConnectionScope(value: unknown): value is QueryConnectionScope | null {
  return value === null || isQueryConnectionScope(value);
}

function isPendingConnectionFetch(value: unknown): value is PendingConnectionFetch {
  if (typeof value !== "object" || value === null) return false;
  if (!("token" in value) || typeof value.token !== "symbol") return false;
  if (!("scope" in value) || !isQueryConnectionScope(value.scope)) return false;
  if (!("previousResultScope" in value) || !isNullableConnectionScope(value.previousResultScope)) {
    return false;
  }
  if (!("settled" in value) || typeof value.settled !== "boolean") return false;
  return true;
}

function isQueryConnectionOwnership(value: unknown): value is QueryConnectionOwnership {
  if (typeof value !== "object" || value === null) return false;
  if (!("resultScope" in value) || !isNullableConnectionScope(value.resultScope)) return false;
  if (
    !("pending" in value) ||
    !(value.pending === null || isPendingConnectionFetch(value.pending))
  ) {
    return false;
  }
  return true;
}

function readQueryConnectionOwnership(
  query: ConnectionScopedQuery | undefined,
): QueryConnectionOwnership | null {
  if (!query) return null;
  const descriptor = Object.getOwnPropertyDescriptor(query, queryConnectionOwnershipKey);
  if (!descriptor) return null;
  const stored: unknown = descriptor.value;
  return isQueryConnectionOwnership(stored) ? stored : null;
}

function queryConnectionOwnership(query: ConnectionScopedQuery): QueryConnectionOwnership {
  const existing = readQueryConnectionOwnership(query);
  if (existing) return existing;
  const created: QueryConnectionOwnership = {
    resultScope: null,
    pending: null,
  };
  Object.defineProperty(query, queryConnectionOwnershipKey, {
    value: created,
    enumerable: false,
    configurable: false,
    writable: false,
  });
  return created;
}

function activeFetchMatchesScope(
  query: ConnectionScopedQuery,
  ownership: QueryConnectionOwnership | null,
  scope: QueryConnectionScope,
): boolean {
  if (query.state.fetchStatus === "idle") return false;
  if (ownership?.pending) {
    return sameQueryConnectionScope(ownership.pending.scope, scope);
  }
  return false;
}

function hasForeignActiveFetch(
  query: ConnectionScopedQuery,
  ownership: QueryConnectionOwnership | null,
  scope: QueryConnectionScope,
): boolean {
  if (query.state.fetchStatus === "idle") return false;
  return !activeFetchMatchesScope(query, ownership, scope);
}

function resolvedResultScope(
  query: ConnectionScopedQuery,
  ownership: QueryConnectionOwnership | null,
): QueryConnectionScope | null {
  if (!ownership) return null;
  if (ownership.pending?.settled && query.state.fetchStatus === "idle") {
    return ownership.pending.scope;
  }
  return ownership.resultScope;
}

export function queryConnectionScope(
  query: ConnectionScopedQuery | undefined,
): QueryConnectionScope | null {
  if (!query) return null;
  return resolvedResultScope(query, readQueryConnectionOwnership(query));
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
  const stored = resolvedResultScope(query, ownership);
  if (stored !== null) return !sameQueryConnectionScope(stored, scope);
  return hasForeignActiveFetch(query, ownership, scope);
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
  token: symbol,
  signal: AbortSignal,
): void {
  const ownership = queryConnectionOwnership(query);
  const previousResultScope = resolvedResultScope(query, ownership);
  ownership.resultScope = previousResultScope;
  ownership.pending = {
    token,
    scope,
    previousResultScope,
    settled: false,
  };
  signal.addEventListener(
    "abort",
    () => {
      const current = readQueryConnectionOwnership(query);
      if (!current?.pending || current.pending.token !== token) return;
      current.resultScope = current.pending.previousResultScope;
      current.pending = null;
    },
    { once: true },
  );
}

function abandonConnectionFetch(query: ConnectionScopedQuery, token: symbol): void {
  const ownership = readQueryConnectionOwnership(query);
  if (!ownership?.pending || ownership.pending.token !== token) return;
  ownership.resultScope = ownership.pending.previousResultScope;
  ownership.pending = null;
}

function settleConnectionFetch(query: ConnectionScopedQuery, token: symbol): void {
  const ownership = readQueryConnectionOwnership(query);
  if (!ownership?.pending || ownership.pending.token !== token) return;
  ownership.pending.settled = true;
}

export function trackQueryConnectionScope<TQueryFnData, TQueryKey extends QueryKey>(
  scope: QueryConnectionScope,
  queryFn: QueryFunction<TQueryFnData, TQueryKey>,
): QueryFunction<TQueryFnData, TQueryKey> {
  return async function trackedQueryFunction(context) {
    const query = context.client.getQueryCache().find({
      queryKey: context.queryKey,
      exact: true,
    });
    if (!query) return queryFn(context);
    const token = Symbol("queryConnectionFetch");
    const signal = context.signal;
    beginConnectionFetch(query, scope, token, signal);
    try {
      const result = await queryFn(context);
      if (signal.aborted) abandonConnectionFetch(query, token);
      else settleConnectionFetch(query, token);
      return result;
    } catch (error) {
      if (signal.aborted) abandonConnectionFetch(query, token);
      else settleConnectionFetch(query, token);
      throw error;
    }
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
): void {
  const { queryClient, queryKey, connectionScope, queryFn } = input;
  const query = queryClient.getQueryCache().find({ queryKey, exact: true });
  if (!query) return;
  if (hasForeignActiveFetch(query, readQueryConnectionOwnership(query), connectionScope)) {
    void queryClient.cancelQueries({ queryKey, exact: true });
  }
  void queryClient.invalidateQueries({
    queryKey: input.invalidateQueryKey,
    exact: input.invalidateExact,
    refetchType: "none",
    predicate: (candidate) => queryNeedsConnectionRefresh(candidate, connectionScope),
  });
  if (!input.requestEnabled || typeof queryFn !== "function") return;
  const resultScope = queryConnectionScope(query);
  if (resultScope !== null && sameQueryConnectionScope(resultScope, connectionScope)) return;
  if (activeFetchMatchesScope(query, readQueryConnectionOwnership(query), connectionScope)) {
    return;
  }
  // Wait for the commit's observer effects before deciding whether an enabled
  // observer still needs the request, so disabling every observer wins the turn.
  queueMicrotask(() => {
    const current = queryClient.getQueryCache().find({ queryKey, exact: true });
    if (!current || current !== query || !current.isActive()) return;
    const currentResultScope = queryConnectionScope(current);
    if (
      currentResultScope !== null &&
      sameQueryConnectionScope(currentResultScope, connectionScope)
    ) {
      return;
    }
    const currentOwnership = readQueryConnectionOwnership(current);
    if (activeFetchMatchesScope(current, currentOwnership, connectionScope)) return;
    if (current.state.fetchStatus !== "idle") {
      void queryClient.cancelQueries({ queryKey, exact: true });
    }
    const options = { ...current.options, queryFn };
    void current.fetch(options, { cancelRefetch: false }).catch(() => undefined);
  });
}
