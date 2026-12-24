import { QueryClient, type QueryKey } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import {
  inspectQueryConnectionScope,
  queryConnectionScope,
  queryNeedsConnectionRefresh,
  sameQueryConnectionScope,
  trackQueryConnectionScope,
  type QueryConnectionScope,
} from "./query-connection-scope";

function buildQuery(
  scope?: QueryConnectionScope,
  queryFn: () => Promise<string> = async () => "value",
) {
  const queryClient = new QueryClient();
  const queryKey: QueryKey = ["directory", "server-1", "/repo"];
  const query = queryClient.getQueryCache().build(queryClient, {
    queryKey,
    queryFn: scope ? trackQueryConnectionScope(scope, queryFn) : queryFn,
  });
  return query;
}

async function buildFetchedQuery(scope: QueryConnectionScope) {
  const query = buildQuery(scope);
  await query.fetch();
  return query;
}

describe("query connection scope metadata", () => {
  const connection = {};
  const scope: QueryConnectionScope = {
    serverId: "server-1",
    connection,
    epoch: 1,
    connected: true,
  };

  it("reads fetch-bound scope ownership and ignores mutable observer metadata", async () => {
    const fetched = await buildFetchedQuery(scope);
    expect(queryConnectionScope(fetched)).toEqual(scope);

    fetched.setOptions({ meta: { connectionScope: { ...scope, epoch: 2 } } });
    expect(queryConnectionScope(fetched)).toEqual(scope);

    expect(queryConnectionScope(buildQuery())).toBeNull();
    const malformed = buildQuery();
    malformed.setOptions({ meta: { connectionScope: { serverId: 1 } } });
    expect(queryConnectionScope(malformed)).toBeNull();
    malformed.setOptions({ meta: { connectionScope: scope } });
    expect(queryConnectionScope(malformed)).toBeNull();
  });

  it("compares every connection identity field by value", () => {
    expect(sameQueryConnectionScope(scope, { ...scope })).toBe(true);
    expect(sameQueryConnectionScope(scope, { ...scope, serverId: "server-2" })).toBe(false);
    expect(sameQueryConnectionScope(scope, { ...scope, connection: {} })).toBe(false);
    expect(sameQueryConnectionScope(scope, { ...scope, epoch: 2 })).toBe(false);
    expect(sameQueryConnectionScope(scope, { ...scope, connected: false })).toBe(false);
  });

  it("requests refresh when a materialized query was produced by another scope", async () => {
    const query = await buildFetchedQuery(scope);
    expect(queryNeedsConnectionRefresh(query, scope)).toBe(false);
    expect(queryNeedsConnectionRefresh(query, { ...scope, epoch: 2 })).toBe(true);
    expect(queryNeedsConnectionRefresh(query, { ...scope, connection: {} })).toBe(true);
    expect(queryNeedsConnectionRefresh(buildQuery(), scope)).toBe(false);
    expect(queryNeedsConnectionRefresh(undefined, scope)).toBe(false);
  });

  it("attributes an in-flight fetch to its own scope before any result exists", async () => {
    const pending = Promise.withResolvers<string>();
    const query = buildQuery(scope, () => pending.promise);
    const fetchPromise = query.fetch();
    expect(queryConnectionScope(query)).toBeNull();
    expect(queryNeedsConnectionRefresh(query, scope)).toBe(false);
    expect(queryNeedsConnectionRefresh(query, { ...scope, epoch: 2 })).toBe(true);
    pending.resolve("value");
    await fetchPromise;
    expect(queryConnectionScope(query)).toEqual(scope);
  });

  it("does not attribute a cancelled fetch's late completion to the query", async () => {
    const late = Promise.withResolvers<string>();
    const query = buildQuery(scope, () => late.promise);
    const fetchPromise = query.fetch().catch(() => undefined);
    void query.cancel({ revert: true });
    late.resolve("late");
    await fetchPromise;
    expect(queryConnectionScope(query)).toBeNull();
  });

  it("ignores a late completion from a superseded fetch after a newer scope settled", async () => {
    const late = Promise.withResolvers<string>();
    const query = buildQuery(scope, () => late.promise);
    const firstFetch = query.fetch().catch(() => undefined);
    void query.cancel({ revert: true });
    const replacementScope = { ...scope, epoch: 2 };
    query.setOptions({
      queryFn: trackQueryConnectionScope(replacementScope, async () => "fresh"),
    });
    await query.fetch();
    expect(queryConnectionScope(query)).toEqual(replacementScope);

    late.resolve("late");
    await firstFetch;
    expect(queryConnectionScope(query)).toEqual(replacementScope);
  });

  it("keeps invalidated success data hidden until it settles or fails", async () => {
    const query = await buildFetchedQuery(scope);
    expect(inspectQueryConnectionScope(query, scope).refreshPending).toBe(false);

    query.setState({
      data: "value",
      status: "success",
      isInvalidated: true,
      fetchStatus: "idle",
    });
    expect(inspectQueryConnectionScope(query, scope).refreshPending).toBe(true);

    query.setState({ status: "error", error: new Error("failed"), fetchStatus: "idle" });
    expect(inspectQueryConnectionScope(query, scope).refreshPending).toBe(false);

    query.setState({ fetchStatus: "fetching" });
    expect(inspectQueryConnectionScope(query, scope).refreshPending).toBe(true);
    expect(inspectQueryConnectionScope(query, { ...scope, epoch: 2 }).refreshPending).toBe(true);
  });

  it("keeps stale data's producing scope when a newer scope fails and refetches", async () => {
    const query = await buildFetchedQuery(scope);
    const newerScope = { ...scope, epoch: 2 };
    let complete: () => Promise<string> = async () => {
      throw new Error("newer scope failed");
    };
    query.setOptions({
      queryFn: trackQueryConnectionScope(newerScope, async () => complete()),
    });
    await query.fetch().catch(() => undefined);
    expect(query.state.data).toBe("value");
    expect(queryConnectionScope(query)).toEqual(scope);
    expect(queryNeedsConnectionRefresh(query, newerScope)).toBe(false);

    const refreshed = Promise.withResolvers<string>();
    complete = () => refreshed.promise;
    const refetch = query.fetch().catch(() => undefined);
    expect(queryConnectionScope(query)).toEqual(scope);
    expect(queryNeedsConnectionRefresh(query, newerScope)).toBe(false);
    expect(inspectQueryConnectionScope(query, newerScope).refreshPending).toBe(true);
    await query.cancel({ revert: true });
    await refetch;
    expect(query.state.data).toBe("value");
    expect(queryConnectionScope(query)).toEqual(scope);
    expect(queryNeedsConnectionRefresh(query, newerScope)).toBe(false);
    expect(inspectQueryConnectionScope(query, newerScope).refreshPending).toBe(false);

    refreshed.resolve("fresh");
    await query.fetch();
    expect(query.state.data).toBe("fresh");
    expect(queryConnectionScope(query)).toEqual(newerScope);
  });
});
