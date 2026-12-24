import { QueryClient, type QueryKey } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import {
  isQueryConnectionRefreshPending,
  queryConnectionScope,
  queryNeedsConnectionRefresh,
  sameQueryConnectionScope,
  type QueryConnectionScope,
} from "./query-connection-scope";

function buildQuery(scope?: QueryConnectionScope) {
  const queryClient = new QueryClient();
  const queryKey: QueryKey = ["directory", "server-1", "/repo"];
  const query = queryClient.getQueryCache().build(queryClient, {
    queryKey,
    queryFn: async () => "value",
    ...(scope ? { meta: { connectionScope: scope } } : {}),
  });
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

  it("reads the stored connection scope and rejects malformed metadata", () => {
    expect(queryConnectionScope(buildQuery(scope))).toEqual(scope);
    expect(queryConnectionScope(buildQuery())).toBeNull();
    const malformed = buildQuery();
    malformed.setOptions({ meta: { connectionScope: { serverId: 1 } } });
    expect(queryConnectionScope(malformed)).toBeNull();
  });

  it("compares every connection identity field by value", () => {
    expect(sameQueryConnectionScope(scope, { ...scope })).toBe(true);
    expect(sameQueryConnectionScope(scope, { ...scope, serverId: "server-2" })).toBe(false);
    expect(sameQueryConnectionScope(scope, { ...scope, connection: {} })).toBe(false);
    expect(sameQueryConnectionScope(scope, { ...scope, epoch: 2 })).toBe(false);
    expect(sameQueryConnectionScope(scope, { ...scope, connected: false })).toBe(false);
  });

  it("requests refresh when a materialized query was produced by another scope", () => {
    expect(queryNeedsConnectionRefresh(buildQuery(scope), scope)).toBe(false);
    expect(queryNeedsConnectionRefresh(buildQuery(scope), { ...scope, epoch: 2 })).toBe(true);
    expect(queryNeedsConnectionRefresh(buildQuery(scope), { ...scope, connection: {} })).toBe(true);
    expect(queryNeedsConnectionRefresh(buildQuery(), scope)).toBe(false);
    expect(queryNeedsConnectionRefresh(undefined, scope)).toBe(false);
  });

  it("keeps invalidated success data hidden until it settles or fails", () => {
    const query = buildQuery(scope);
    expect(isQueryConnectionRefreshPending(query, scope)).toBe(false);

    query.setState({
      data: "value",
      status: "success",
      isInvalidated: true,
      fetchStatus: "idle",
    });
    expect(isQueryConnectionRefreshPending(query, scope)).toBe(true);

    query.setState({ status: "error", error: new Error("failed"), fetchStatus: "idle" });
    expect(isQueryConnectionRefreshPending(query, scope)).toBe(false);

    query.setState({ fetchStatus: "fetching" });
    expect(isQueryConnectionRefreshPending(query, scope)).toBe(true);
    expect(isQueryConnectionRefreshPending(query, { ...scope, epoch: 2 })).toBe(true);
  });
});
