import { act } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import {
  useWorkspaceFileSearchQuery,
  type WorkspaceFileSearchConnection,
  type WorkspaceFileSearchQueryScope,
} from "./workspace-file-search";
import {
  workspaceFileSearchQueryKey,
  type WorkspaceFileSearchEntry,
} from "./workspace-file-search-model";

type SearchPayload = Awaited<ReturnType<WorkspaceFileSearchConnection["getDirectorySuggestions"]>>;

function payload(paths: string[], error: string | null = null): SearchPayload {
  return {
    directories: [],
    entries: paths.map((path) => ({ path, kind: "file" as const })),
    error,
    requestId: "directory-suggestions",
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

type SearchResponder = (
  options: { cwd?: string; query: string },
  call: number,
) => Promise<SearchPayload>;

function createSearchConnection() {
  const requests: Array<{ cwd?: string; query: string }> = [];
  let respond: SearchResponder = async () => payload([]);
  const connection: WorkspaceFileSearchConnection = {
    getDirectorySuggestions: async (options) => {
      requests.push({ cwd: options.cwd, query: options.query });
      return respond(options, requests.length);
    },
  };
  return {
    connection,
    requests,
    respondWith(next: SearchResponder) {
      respond = next;
    },
  };
}

function Harness({
  enabled,
  query,
  scope,
  capture,
}: {
  enabled: boolean;
  query: string;
  scope: WorkspaceFileSearchQueryScope;
  capture: (result: ReturnType<typeof useWorkspaceFileSearchQuery>) => void;
}) {
  const result = useWorkspaceFileSearchQuery({ enabled, query, scope });
  capture(result);
  return null;
}

let roots: Root[] = [];
let queryClient: QueryClient;

beforeEach(() => {
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
});

afterEach(() => {
  for (const mountedRoot of roots.splice(0)) {
    flushSync(() => mountedRoot.unmount());
  }
  queryClient.clear();
  document.body.replaceChildren();
});

interface SearchInput {
  enabled: boolean;
  query: string;
  scope: WorkspaceFileSearchQueryScope;
}

function renderSearch(input: SearchInput) {
  let result!: ReturnType<typeof useWorkspaceFileSearchQuery>;
  const container = document.createElement("div");
  document.body.append(container);
  const searchRoot = createRoot(container);
  roots.push(searchRoot);
  const render = (next: SearchInput) => {
    flushSync(() => {
      searchRoot.render(
        <QueryClientProvider client={queryClient}>
          <Harness
            enabled={next.enabled}
            query={next.query}
            scope={next.scope}
            capture={(nextResult) => {
              result = nextResult;
            }}
          />
        </QueryClientProvider>,
      );
    });
  };
  render(input);
  return {
    get current() {
      return result;
    },
    render,
    unmount() {
      flushSync(() => searchRoot.unmount());
      roots = roots.filter((mountedRoot) => mountedRoot !== searchRoot);
    },
  };
}

interface ObserverInput extends SearchInput {
  id: string;
}

function renderSearchObservers(initial: ObserverInput[]) {
  const results = new Map<string, ReturnType<typeof useWorkspaceFileSearchQuery>>();
  const renderHistory = new Map<string, ReturnType<typeof useWorkspaceFileSearchQuery>[]>();
  const container = document.createElement("div");
  document.body.append(container);
  const searchRoot = createRoot(container);
  roots.push(searchRoot);
  const render = (next: ObserverInput[]) => {
    flushSync(() => {
      searchRoot.render(
        <QueryClientProvider client={queryClient}>
          {next.map((observer) => (
            <Harness
              key={observer.id}
              enabled={observer.enabled}
              query={observer.query}
              scope={observer.scope}
              capture={(nextResult) => {
                results.set(observer.id, nextResult);
                const history = renderHistory.get(observer.id) ?? [];
                history.push(nextResult);
                renderHistory.set(observer.id, history);
              }}
            />
          ))}
        </QueryClientProvider>,
      );
    });
  };
  render(initial);
  return {
    render,
    result(id: string) {
      const result = results.get(id);
      if (!result) throw new Error(`Missing search observer ${id}`);
      return result;
    },
    renders(id: string) {
      return renderHistory.get(id) ?? [];
    },
    unmount() {
      flushSync(() => searchRoot.unmount());
      roots = roots.filter((mountedRoot) => mountedRoot !== searchRoot);
    },
  };
}

const entriesOf = (result: { entries: readonly WorkspaceFileSearchEntry[] }) =>
  result.entries.map((entry) => entry.path);

const baseScope = {
  serverId: "server-1",
  cwd: "/repo-a",
  connected: true,
  epoch: 1,
};

it("isolates results across directories and servers without showing the previous directory", async () => {
  const search = createSearchConnection();
  const firstPending = deferred<SearchPayload>();
  search.respondWith(async (options) =>
    options.cwd === "/repo-a" ? payload(["needle-a.ts"]) : firstPending.promise,
  );
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["needle-a.ts"]));

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, cwd: "/repo-b", connection: search.connection },
  });
  await vi.waitFor(() => expect(search.requests).toHaveLength(2));
  expect(view.current.loading).toBe(true);
  expect(entriesOf(view.current)).toEqual([]);
  firstPending.resolve(payload(["needle-b.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["needle-b.ts"]));
  expect(view.current.loading).toBe(false);

  search.respondWith(async (options) =>
    options.cwd === "/repo-a" ? payload(["needle-server-2.ts"]) : payload([]),
  );
  view.render({
    enabled: true,
    query: "needle",
    scope: {
      ...baseScope,
      serverId: "server-2",
      connection: search.connection,
    },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["needle-server-2.ts"]));
  expect(search.requests).toHaveLength(3);
});

it("keeps the same query key across reconnect, hides the old epoch while loading, and accepts refreshed results", async () => {
  const search = createSearchConnection();
  search.respondWith(async () => payload(["old-needle.ts"]));
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["old-needle.ts"]));

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection, connected: false },
  });
  expect(view.current.failed).toBe(true);
  expect(view.current.loading).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  const refreshed = deferred<SearchPayload>();
  search.respondWith(async () => refreshed.promise);
  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection, epoch: 2 },
  });
  await vi.waitFor(() => expect(search.requests).toHaveLength(2));
  expect(search.requests.map((request) => request.cwd)).toEqual(["/repo-a", "/repo-a"]);
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  refreshed.resolve(payload(["new-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["new-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
  expect(search.requests).toHaveLength(2);
});

it("refetches when a rapid reconnect advances the epoch without rendering disconnected", async () => {
  const search = createSearchConnection();
  const refreshed = deferred<SearchPayload>();
  search.respondWith(async (_options, call) =>
    call === 1 ? payload(["old-needle.ts"]) : refreshed.promise,
  );
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["old-needle.ts"]));

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection, epoch: 2 },
  });
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  await vi.waitFor(() => expect(search.requests).toHaveLength(2));
  expect(search.requests.map((request) => request.cwd)).toEqual(["/repo-a", "/repo-a"]);
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  refreshed.resolve(payload(["new-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["new-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
  expect(search.requests).toHaveLength(2);
});

it("cuts over to a replacement connection in the same epoch and hides results from the old connection", async () => {
  const oldSearch = createSearchConnection();
  oldSearch.respondWith(async () => payload(["old-needle.ts"]));
  const newSearch = createSearchConnection();
  const fresh = deferred<SearchPayload>();
  newSearch.respondWith(async () => fresh.promise);
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: oldSearch.connection },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["old-needle.ts"]));

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: newSearch.connection, epoch: baseScope.epoch },
  });
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  await vi.waitFor(() => expect(newSearch.requests).toHaveLength(1));
  expect(oldSearch.requests).toHaveLength(1);
  fresh.resolve(payload(["new-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["new-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});

it("retains matches while typing but never reuses another connection's placeholder", async () => {
  const initial = createSearchConnection();
  const pending = deferred<SearchPayload>();
  initial.respondWith(async (_options, call) =>
    call === 1 ? payload(["meteor-old.ts"]) : pending.promise,
  );
  const scope = { ...baseScope, connection: initial.connection };
  const view = renderSearch({ enabled: true, query: "meteor-old", scope });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["meteor-old.ts"]));
  view.render({ enabled: true, query: "meteor", scope });
  await vi.waitFor(() => expect(initial.requests).toHaveLength(2));
  expect(view.current.loading).toBe(true);
  expect(entriesOf(view.current)).toEqual(["meteor-old.ts"]);

  const replacement = createSearchConnection();
  const fresh = deferred<SearchPayload>();
  replacement.respondWith(async () => fresh.promise);
  view.render({
    enabled: true,
    query: "meteor",
    scope: { ...scope, connection: replacement.connection },
  });
  await vi.waitFor(() =>
    expect(replacement.requests).toEqual([{ cwd: scope.cwd, query: "meteor" }]),
  );
  expect(view.current.loading).toBe(true);
  expect(entriesOf(view.current)).toEqual([]);
  pending.resolve(payload(["meteor-old.ts"]));
  fresh.resolve(payload(["meteor-new.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["meteor-new.ts"]));
  expect(view.current.loading).toBe(false);
});

it("keeps existing results without refetching when the same connection and epoch are rendered again", async () => {
  const search = createSearchConnection();
  search.respondWith(async () => payload(["same-needle.ts"]));
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["same-needle.ts"]));

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  expect(search.requests).toHaveLength(1);
  expect(entriesOf(view.current)).toEqual(["same-needle.ts"]);
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});

it("cancels the superseded directory request and ignores its late reply when returning to the directory", async () => {
  const firstA = deferred<SearchPayload>();
  const inB = deferred<SearchPayload>();
  const freshA = deferred<SearchPayload>();
  const search = createSearchConnection();
  search.respondWith(async (_options, call) => {
    if (call === 1) return firstA.promise;
    if (call === 2) return inB.promise;
    return freshA.promise;
  });
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  await vi.waitFor(() => expect(search.requests).toHaveLength(1));
  expect(view.current.loading).toBe(true);
  expect(entriesOf(view.current)).toEqual([]);

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, cwd: "/repo-b", connection: search.connection },
  });
  await vi.waitFor(() => expect(search.requests).toHaveLength(2));
  expect(view.current.loading).toBe(true);
  expect(entriesOf(view.current)).toEqual([]);

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, cwd: "/repo-a", connection: search.connection },
  });
  await vi.waitFor(() => expect(search.requests).toHaveLength(3));
  expect(view.current.loading).toBe(true);
  expect(entriesOf(view.current)).toEqual([]);

  await act(async () => {
    firstA.resolve(payload(["stale-a.ts"]));
  });
  expect(entriesOf(view.current)).toEqual([]);
  expect(view.current.loading).toBe(true);

  await act(async () => {
    inB.resolve(payload(["stale-b.ts"]));
  });
  expect(entriesOf(view.current)).toEqual([]);
  expect(view.current.loading).toBe(true);

  freshA.resolve(payload(["fresh-a.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["fresh-a.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
  expect(search.requests.map((request) => request.cwd)).toEqual(["/repo-a", "/repo-b", "/repo-a"]);
});

it("ignores a late failure from the superseded connection when the replacement request succeeds", async () => {
  const oldRequest = deferred<SearchPayload>();
  const freshRequest = deferred<SearchPayload>();
  const oldSearch = createSearchConnection();
  oldSearch.respondWith(async () => oldRequest.promise);
  const newSearch = createSearchConnection();
  newSearch.respondWith(async () => freshRequest.promise);
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: oldSearch.connection },
  });
  await vi.waitFor(() => expect(oldSearch.requests).toHaveLength(1));
  expect(view.current.loading).toBe(true);

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: newSearch.connection },
  });
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);
  await vi.waitFor(() => expect(newSearch.requests).toHaveLength(1));
  expect(oldSearch.requests).toHaveLength(1);

  await act(async () => {
    oldRequest.reject(new Error("old connection closed"));
  });
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  freshRequest.resolve(payload(["fresh-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["fresh-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});

it("fails without retrying in a loop and retries after the connection epoch advances", async () => {
  const recovered = deferred<SearchPayload>();
  const search = createSearchConnection();
  search.respondWith(async (_options, call) => {
    if (call === 1) throw new Error("directory search unavailable");
    return recovered.promise;
  });
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  await vi.waitFor(() => expect(view.current.failed).toBe(true));
  expect(view.current.loading).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);
  expect(search.requests).toHaveLength(1);

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  expect(search.requests).toHaveLength(1);
  expect(view.current.failed).toBe(true);
  expect(view.current.loading).toBe(false);

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection, epoch: 2 },
  });
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);
  await vi.waitFor(() => expect(search.requests).toHaveLength(2));

  recovered.resolve(payload(["recovered-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["recovered-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});

it("models a daemon search error as a failure and retries when the search is enabled again", async () => {
  const retried = deferred<SearchPayload>();
  const search = createSearchConnection();
  search.respondWith(async (_options, call) =>
    call === 1 ? payload([], "search failed") : retried.promise,
  );
  const scope = { ...baseScope, connection: search.connection };
  const view = renderSearch({ enabled: true, query: "needle", scope });
  await vi.waitFor(() => expect(view.current.failed).toBe(true));
  expect(view.current.loading).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  view.render({ enabled: false, query: "needle", scope });
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  view.render({ enabled: true, query: "needle", scope });
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);
  await vi.waitFor(() => expect(search.requests).toHaveLength(2));

  retried.resolve(payload(["retried-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["retried-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});

it("ignores a late reply from the superseded connection while the replacement request is pending", async () => {
  const oldRequest = deferred<SearchPayload>();
  const freshRequest = deferred<SearchPayload>();
  const oldSearch = createSearchConnection();
  oldSearch.respondWith(async () => oldRequest.promise);
  const newSearch = createSearchConnection();
  newSearch.respondWith(async () => freshRequest.promise);
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: oldSearch.connection },
  });
  await vi.waitFor(() => expect(oldSearch.requests).toHaveLength(1));
  expect(view.current.loading).toBe(true);

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: newSearch.connection },
  });
  await vi.waitFor(() => expect(newSearch.requests).toHaveLength(1));
  expect(view.current.loading).toBe(true);
  expect(entriesOf(view.current)).toEqual([]);

  await act(async () => {
    oldRequest.resolve(payload(["stale-old-needle.ts"]));
  });
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  freshRequest.resolve(payload(["fresh-new-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["fresh-new-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});

it("ignores a late server reply after returning to the first server", async () => {
  const firstA = deferred<SearchPayload>();
  const inB = deferred<SearchPayload>();
  const freshA = deferred<SearchPayload>();
  const search = createSearchConnection();
  search.respondWith(async (_options, call) => {
    if (call === 1) return firstA.promise;
    if (call === 2) return inB.promise;
    return freshA.promise;
  });
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  await vi.waitFor(() => expect(search.requests).toHaveLength(1));

  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, serverId: "server-b", connection: search.connection },
  });
  await vi.waitFor(() => expect(search.requests).toHaveLength(2));

  view.render({
    enabled: true,
    query: "needle",
    scope: {
      ...baseScope,
      serverId: "server-1",
      connection: search.connection,
    },
  });
  await vi.waitFor(() => expect(search.requests).toHaveLength(3));
  expect(view.current.loading).toBe(true);
  expect(entriesOf(view.current)).toEqual([]);

  await act(async () => {
    firstA.resolve(payload(["stale-server-a.ts"]));
  });
  expect(entriesOf(view.current)).toEqual([]);
  expect(view.current.loading).toBe(true);

  await act(async () => {
    inB.resolve(payload(["stale-server-b.ts"]));
  });
  expect(entriesOf(view.current)).toEqual([]);
  expect(view.current.loading).toBe(true);

  freshA.resolve(payload(["fresh-server-a.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["fresh-server-a.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});

it.each([
  ["a reconnect", { epoch: baseScope.epoch + 1, replaceConnection: false }],
  ["a same-epoch connection replacement", { epoch: baseScope.epoch, replaceConnection: true }],
] as const)(
  "requests a fresh search when a directory remounts after %s",
  async (_label, change) => {
    const oldSearch = createSearchConnection();
    oldSearch.respondWith(async () => payload(["old-needle.ts"]));
    const view = renderSearch({
      enabled: true,
      query: "needle",
      scope: { ...baseScope, connection: oldSearch.connection },
    });
    await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["old-needle.ts"]));
    view.unmount();

    const fresh = deferred<SearchPayload>();
    if (!change.replaceConnection) oldSearch.respondWith(async () => fresh.promise);
    const newSearch = createSearchConnection();
    newSearch.respondWith(async () => fresh.promise);
    const remounted = renderSearch({
      enabled: true,
      query: "needle",
      scope: {
        ...baseScope,
        connection: change.replaceConnection ? newSearch.connection : oldSearch.connection,
        epoch: change.epoch,
      },
    });
    expect(remounted.current.loading).toBe(true);
    expect(entriesOf(remounted.current)).toEqual([]);

    const freshSearch = change.replaceConnection ? newSearch : oldSearch;
    const expectedFreshRequestCount = change.replaceConnection ? 1 : 2;
    await vi.waitFor(() => expect(freshSearch.requests).toHaveLength(expectedFreshRequestCount));
    fresh.resolve(payload(["new-needle.ts"]));
    await vi.waitFor(() => expect(entriesOf(remounted.current)).toEqual(["new-needle.ts"]));
    expect(remounted.current.loading).toBe(false);
    expect(freshSearch.requests).toHaveLength(expectedFreshRequestCount);
  },
);

it("requests a remounted directory once when the fresh connection answers immediately", async () => {
  const oldSearch = createSearchConnection();
  oldSearch.respondWith(async () => payload(["old-needle.ts"]));
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: oldSearch.connection },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["old-needle.ts"]));
  view.unmount();

  const freshSearch = createSearchConnection();
  freshSearch.respondWith(async () => payload(["new-needle.ts"]));
  const remounted = renderSearch({
    enabled: true,
    query: "needle",
    scope: {
      ...baseScope,
      connection: freshSearch.connection,
      epoch: baseScope.epoch + 1,
    },
  });
  await vi.waitFor(() => expect(entriesOf(remounted.current)).toEqual(["new-needle.ts"]));
  expect(freshSearch.requests).toHaveLength(1);
  expect(oldSearch.requests).toHaveLength(1);
});

it("deduplicates one in-flight search shared by two observers with the same key", async () => {
  const search = createSearchConnection();
  const pending = deferred<SearchPayload>();
  search.respondWith(async () => pending.promise);
  const scope = { ...baseScope, connection: search.connection };
  const view = renderSearchObservers([
    { id: "left", enabled: true, query: "needle", scope },
    { id: "right", enabled: true, query: "needle", scope },
  ]);

  await vi.waitFor(() => expect(search.requests).toHaveLength(1));
  expect(view.result("left").loading).toBe(true);
  expect(view.result("right").loading).toBe(true);
  expect(entriesOf(view.result("left"))).toEqual([]);
  expect(entriesOf(view.result("right"))).toEqual([]);

  pending.resolve(payload(["needle.ts"]));
  await vi.waitFor(() => {
    expect(entriesOf(view.result("left"))).toEqual(["needle.ts"]);
    expect(entriesOf(view.result("right"))).toEqual(["needle.ts"]);
  });
  expect(view.result("left").loading).toBe(false);
  expect(view.result("right").loading).toBe(false);
  expect(search.requests).toHaveLength(1);
});

it("delivers the shared search to the remaining observer after one observer unmounts", async () => {
  const search = createSearchConnection();
  const pending = deferred<SearchPayload>();
  search.respondWith(async () => pending.promise);
  const scope = { ...baseScope, connection: search.connection };
  const survivor = { id: "right", enabled: true, query: "needle", scope };
  const view = renderSearchObservers([
    { id: "left", enabled: true, query: "needle", scope },
    survivor,
  ]);

  await vi.waitFor(() => expect(search.requests).toHaveLength(1));
  view.render([survivor]);
  expect(search.requests).toHaveLength(1);

  pending.resolve(payload(["survivor.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.result("right"))).toEqual(["survivor.ts"]));
  expect(view.result("right").loading).toBe(false);
  expect(view.result("right").failed).toBe(false);
  expect(search.requests).toHaveLength(1);
});

it("keeps another directory's in-flight search running when one observer changes key", async () => {
  const firstA = deferred<SearchPayload>();
  const inB = deferred<SearchPayload>();
  const freshC = deferred<SearchPayload>();
  const search = createSearchConnection();
  search.respondWith(async (options) => {
    if (options.cwd === "/repo-a") return firstA.promise;
    if (options.cwd === "/repo-b") return inB.promise;
    return freshC.promise;
  });
  const scopeA = { ...baseScope, cwd: "/repo-a", connection: search.connection };
  const scopeB = { ...baseScope, cwd: "/repo-b", connection: search.connection };
  const scopeC = { ...baseScope, cwd: "/repo-c", connection: search.connection };
  const view = renderSearchObservers([
    { id: "left", enabled: true, query: "needle", scope: scopeA },
    { id: "right", enabled: true, query: "needle", scope: scopeB },
  ]);

  await vi.waitFor(() => expect(search.requests).toHaveLength(2));
  view.render([
    { id: "left", enabled: true, query: "needle", scope: scopeC },
    { id: "right", enabled: true, query: "needle", scope: scopeB },
  ]);
  await vi.waitFor(() => expect(search.requests).toHaveLength(3));
  expect(view.result("left").loading).toBe(true);
  expect(entriesOf(view.result("left"))).toEqual([]);

  inB.resolve(payload(["needle-b.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.result("right"))).toEqual(["needle-b.ts"]));
  expect(view.result("right").loading).toBe(false);

  await act(async () => {
    firstA.resolve(payload(["stale-a.ts"]));
  });
  expect(entriesOf(view.result("left"))).toEqual([]);
  expect(view.result("left").loading).toBe(true);

  freshC.resolve(payload(["needle-c.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.result("left"))).toEqual(["needle-c.ts"]));
  expect(view.result("left").loading).toBe(false);
  expect(search.requests.map((request) => request.cwd)).toEqual(["/repo-a", "/repo-b", "/repo-c"]);
});

it("refreshes one directory without resetting another directory on the same server", async () => {
  const firstA = deferred<SearchPayload>();
  const inB = deferred<SearchPayload>();
  const freshA = deferred<SearchPayload>();
  const search = createSearchConnection();
  const countByCwd = new Map<string, number>();
  search.respondWith(async (options) => {
    const count = (countByCwd.get(options.cwd ?? "") ?? 0) + 1;
    countByCwd.set(options.cwd ?? "", count);
    if (options.cwd === "/repo-a") return count === 1 ? firstA.promise : freshA.promise;
    return inB.promise;
  });
  const scopeA = { ...baseScope, cwd: "/repo-a", connection: search.connection };
  const scopeB = { ...baseScope, cwd: "/repo-b", connection: search.connection };
  const right = { id: "right", enabled: true, query: "needle", scope: scopeB };
  const view = renderSearchObservers([
    { id: "left", enabled: true, query: "needle", scope: scopeA },
    right,
  ]);

  await vi.waitFor(() => expect(search.requests).toHaveLength(2));
  view.render([
    { id: "left", enabled: true, query: "needle", scope: { ...scopeA, epoch: 2 } },
    right,
  ]);
  expect(view.result("left").loading).toBe(true);
  expect(entriesOf(view.result("left"))).toEqual([]);
  await vi.waitFor(() => expect(search.requests).toHaveLength(3));

  inB.resolve(payload(["needle-b.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.result("right"))).toEqual(["needle-b.ts"]));
  expect(view.result("right").loading).toBe(false);

  await act(async () => {
    firstA.resolve(payload(["stale-a.ts"]));
  });
  expect(entriesOf(view.result("left"))).toEqual([]);
  expect(view.result("left").loading).toBe(true);

  freshA.resolve(payload(["fresh-a.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.result("left"))).toEqual(["fresh-a.ts"]));
  expect(view.result("left").loading).toBe(false);
});

it("refreshes once for two observers when the connection and epoch change together", async () => {
  const oldSearch = createSearchConnection();
  oldSearch.respondWith(async () => payload(["old-needle.ts"]));
  const newSearch = createSearchConnection();
  const fresh = deferred<SearchPayload>();
  newSearch.respondWith(async () => fresh.promise);
  const oldScope = { ...baseScope, connection: oldSearch.connection };
  const view = renderSearchObservers([
    { id: "left", enabled: true, query: "needle", scope: oldScope },
    { id: "right", enabled: true, query: "needle", scope: oldScope },
  ]);
  await vi.waitFor(() => {
    expect(entriesOf(view.result("left"))).toEqual(["old-needle.ts"]);
    expect(entriesOf(view.result("right"))).toEqual(["old-needle.ts"]);
  });

  const newScope = {
    ...baseScope,
    connection: newSearch.connection,
    epoch: baseScope.epoch + 1,
  };
  view.render([
    { id: "left", enabled: true, query: "needle", scope: newScope },
    { id: "right", enabled: true, query: "needle", scope: newScope },
  ]);
  for (const observer of ["left", "right"]) {
    expect(view.result(observer).loading).toBe(true);
    expect(view.result(observer).failed).toBe(false);
    expect(entriesOf(view.result(observer))).toEqual([]);
  }

  await vi.waitFor(() => expect(newSearch.requests).toHaveLength(1));
  expect(newSearch.requests).toHaveLength(1);
  expect(oldSearch.requests).toHaveLength(1);

  fresh.resolve(payload(["fresh-needle.ts"]));
  await vi.waitFor(() => {
    expect(entriesOf(view.result("left"))).toEqual(["fresh-needle.ts"]);
    expect(entriesOf(view.result("right"))).toEqual(["fresh-needle.ts"]);
  });
  for (const observer of ["left", "right"]) {
    expect(view.result(observer).loading).toBe(false);
    expect(view.result(observer).failed).toBe(false);
  }
});

it("abandons an in-flight search when its last observer unmounts and ignores the late result on remount", async () => {
  const abandoned = deferred<SearchPayload>();
  const fresh = deferred<SearchPayload>();
  const search = createSearchConnection();
  search.respondWith(async (_options, call) => (call === 1 ? abandoned.promise : fresh.promise));
  const scope = { ...baseScope, connection: search.connection };
  const view = renderSearchObservers([{ id: "first", enabled: true, query: "needle", scope }]);
  await vi.waitFor(() => expect(search.requests).toHaveLength(1));
  expect(view.result("first").loading).toBe(true);

  view.render([]);

  const remount = renderSearchObservers([{ id: "second", enabled: true, query: "needle", scope }]);
  await vi.waitFor(() => expect(search.requests).toHaveLength(2));
  await act(async () => {
    abandoned.resolve(payload(["stale-abandoned.ts"]));
  });
  expect(entriesOf(remount.result("second"))).toEqual([]);
  expect(remount.result("second").loading).toBe(true);

  fresh.resolve(payload(["fresh-remount.ts"]));
  await vi.waitFor(() => expect(entriesOf(remount.result("second"))).toEqual(["fresh-remount.ts"]));
  expect(remount.result("second").loading).toBe(false);
  expect(remount.result("second").failed).toBe(false);
});

it("shares a failure between observers and retries once when the epoch advances", async () => {
  const recovered = deferred<SearchPayload>();
  const search = createSearchConnection();
  search.respondWith(async (_options, call) => {
    if (call === 1) throw new Error("directory search unavailable");
    return recovered.promise;
  });
  const scope = { ...baseScope, connection: search.connection };
  const left = { id: "left", enabled: true, query: "needle", scope };
  const right = { id: "right", enabled: true, query: "needle", scope };
  const view = renderSearchObservers([left, right]);

  await vi.waitFor(() => {
    expect(view.result("left").failed).toBe(true);
    expect(view.result("right").failed).toBe(true);
  });
  expect(view.result("left").loading).toBe(false);
  expect(view.result("right").loading).toBe(false);
  expect(entriesOf(view.result("left"))).toEqual([]);
  expect(entriesOf(view.result("right"))).toEqual([]);
  expect(search.requests).toHaveLength(1);

  view.render([left, right]);
  expect(search.requests).toHaveLength(1);
  expect(view.result("left").failed).toBe(true);
  expect(view.result("right").failed).toBe(true);

  const retryScope = { ...scope, epoch: 2 };
  view.render([
    { ...left, scope: retryScope },
    { ...right, scope: retryScope },
  ]);
  for (const observer of ["left", "right"]) {
    expect(view.result(observer).loading).toBe(true);
    expect(view.result(observer).failed).toBe(false);
    expect(entriesOf(view.result(observer))).toEqual([]);
  }
  await vi.waitFor(() => expect(search.requests).toHaveLength(2));
  expect(search.requests).toHaveLength(2);

  recovered.resolve(payload(["recovered-needle.ts"]));
  await vi.waitFor(() => {
    expect(entriesOf(view.result("left"))).toEqual(["recovered-needle.ts"]);
    expect(entriesOf(view.result("right"))).toEqual(["recovered-needle.ts"]);
  });
  for (const observer of ["left", "right"]) {
    expect(view.result(observer).loading).toBe(false);
    expect(view.result(observer).failed).toBe(false);
  }
});

it.each([
  ["a reconnect", { epoch: baseScope.epoch + 1, replaceConnection: false }],
  ["a same-epoch connection replacement", { epoch: baseScope.epoch, replaceConnection: true }],
] as const)(
  "never exposes the previous connection's result to either observer when two observers remount together after %s",
  async (_label, change) => {
    const oldSearch = createSearchConnection();
    oldSearch.respondWith(async () => payload(["old-needle.ts"]));
    const oldScope = { ...baseScope, connection: oldSearch.connection };
    const oldView = renderSearchObservers([
      { id: "left", enabled: true, query: "needle", scope: oldScope },
      { id: "right", enabled: true, query: "needle", scope: oldScope },
    ]);
    await vi.waitFor(() => {
      expect(entriesOf(oldView.result("left"))).toEqual(["old-needle.ts"]);
      expect(entriesOf(oldView.result("right"))).toEqual(["old-needle.ts"]);
    });
    oldView.unmount();

    const fresh = deferred<SearchPayload>();
    oldSearch.respondWith(async (_options, call) =>
      call === 1 ? payload(["old-needle.ts"]) : fresh.promise,
    );
    const newSearch = createSearchConnection();
    newSearch.respondWith(async () => fresh.promise);
    const freshSearch = change.replaceConnection ? newSearch : oldSearch;
    const scope = { ...baseScope, connection: freshSearch.connection, epoch: change.epoch };
    const remounted = renderSearchObservers([
      { id: "left", enabled: true, query: "needle", scope },
      { id: "right", enabled: true, query: "needle", scope },
    ]);

    for (const observer of ["left", "right"]) {
      const firstRender = remounted.renders(observer)[0];
      expect(firstRender).toEqual({ loading: true, failed: false, entries: [] });
    }

    const expectedFreshRequestCount = change.replaceConnection ? 1 : 2;
    await vi.waitFor(() => expect(freshSearch.requests).toHaveLength(expectedFreshRequestCount));
    expect(oldSearch.requests).toHaveLength(change.replaceConnection ? 1 : 2);
    for (const observer of ["left", "right"]) {
      for (const snapshot of remounted.renders(observer)) {
        expect(entriesOf(snapshot)).toEqual([]);
      }
    }

    fresh.resolve(payload(["new-needle.ts"]));
    await vi.waitFor(() => {
      expect(entriesOf(remounted.result("left"))).toEqual(["new-needle.ts"]);
      expect(entriesOf(remounted.result("right"))).toEqual(["new-needle.ts"]);
    });
    for (const observer of ["left", "right"]) {
      expect(remounted.result(observer).loading).toBe(false);
      expect(remounted.result(observer).failed).toBe(false);
    }
  },
);

it("hides the old directory result from both observers when the replacement connection fails", async () => {
  const oldSearch = createSearchConnection();
  oldSearch.respondWith(async () => payload(["old-needle.ts"]));
  const oldScope = { ...baseScope, connection: oldSearch.connection };
  const oldView = renderSearchObservers([
    { id: "left", enabled: true, query: "needle", scope: oldScope },
    { id: "right", enabled: true, query: "needle", scope: oldScope },
  ]);
  await vi.waitFor(() => {
    expect(entriesOf(oldView.result("left"))).toEqual(["old-needle.ts"]);
    expect(entriesOf(oldView.result("right"))).toEqual(["old-needle.ts"]);
  });
  oldView.unmount();

  const fresh = deferred<SearchPayload>();
  const newSearch = createSearchConnection();
  newSearch.respondWith(async () => fresh.promise);
  const scope = { ...baseScope, connection: newSearch.connection };
  const remounted = renderSearchObservers([
    { id: "left", enabled: true, query: "needle", scope },
    { id: "right", enabled: true, query: "needle", scope },
  ]);
  await vi.waitFor(() => expect(newSearch.requests).toHaveLength(1));

  await act(async () => {
    fresh.reject(new Error("replacement unavailable"));
  });
  await vi.waitFor(() => {
    expect(remounted.result("left").failed).toBe(true);
    expect(remounted.result("right").failed).toBe(true);
  });
  for (const observer of ["left", "right"]) {
    expect(remounted.result(observer).loading).toBe(false);
    expect(entriesOf(remounted.result(observer))).toEqual([]);
    for (const snapshot of remounted.renders(observer)) {
      expect(entriesOf(snapshot)).toEqual([]);
    }
  }
  expect(newSearch.requests).toHaveLength(1);
});

it("does not refresh after every observer is disabled before the deferred refresh runs", async () => {
  const search = createSearchConnection();
  search.respondWith(async (_options, call) =>
    call === 1 ? payload(["old-needle.ts"]) : payload(["fresh-needle.ts"]),
  );
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: search.connection },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["old-needle.ts"]));

  const reconnectedScope = { ...baseScope, connection: search.connection, epoch: 2 };
  await act(async () => {
    view.render({ enabled: true, query: "needle", scope: reconnectedScope });
    view.render({ enabled: false, query: "needle", scope: reconnectedScope });
  });
  expect(search.requests).toHaveLength(1);
  expect(entriesOf(view.current)).toEqual([]);
  expect(view.current.loading).toBe(false);

  view.render({ enabled: true, query: "needle", scope: reconnectedScope });
  await vi.waitFor(() => expect(search.requests).toHaveLength(2));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["fresh-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});

it("replaces a failed connection's cached error with the replacement result", async () => {
  const oldSearch = createSearchConnection();
  oldSearch.respondWith(async () => {
    throw new Error("old connection failed");
  });
  const oldView = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: oldSearch.connection },
  });
  await vi.waitFor(() => expect(oldView.current.failed).toBe(true));
  oldView.unmount();

  const fresh = deferred<SearchPayload>();
  const newSearch = createSearchConnection();
  newSearch.respondWith(async () => fresh.promise);
  const remounted = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: newSearch.connection, epoch: baseScope.epoch + 1 },
  });
  expect(remounted.current.loading).toBe(true);
  expect(remounted.current.failed).toBe(false);
  expect(entriesOf(remounted.current)).toEqual([]);
  await vi.waitFor(() => expect(newSearch.requests).toHaveLength(1));
  fresh.resolve(payload(["fresh-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(remounted.current)).toEqual(["fresh-needle.ts"]));
  expect(remounted.current.loading).toBe(false);
  expect(remounted.current.failed).toBe(false);
});

it("refreshes a different connection after a cancelled same-key refetch instead of showing the previous connection's results", async () => {
  const oldSearch = createSearchConnection();
  const refetched = deferred<SearchPayload>();
  oldSearch.respondWith(async (_options, call) =>
    call === 1 ? payload(["old-needle.ts"]) : refetched.promise,
  );
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: oldSearch.connection },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["old-needle.ts"]));
  const queryKey = workspaceFileSearchQueryKey(baseScope.serverId, baseScope.cwd, "needle");
  const refetchPromise = queryClient.refetchQueries({ queryKey, exact: true });
  await vi.waitFor(() => expect(oldSearch.requests).toHaveLength(2));
  await act(async () => {
    await queryClient.cancelQueries({ queryKey, exact: true });
    await refetchPromise;
  });

  const fresh = deferred<SearchPayload>();
  const newSearch = createSearchConnection();
  newSearch.respondWith(async () => fresh.promise);
  const nextScope = { ...baseScope, connection: newSearch.connection, epoch: 2 };
  view.render({ enabled: false, query: "needle", scope: nextScope });
  view.render({ enabled: true, query: "needle", scope: nextScope });
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);
  await vi.waitFor(() => expect(newSearch.requests).toHaveLength(1));
  fresh.resolve(payload(["new-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["new-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});

it("does not start a superseded connection refresh when scopes change synchronously before the refresh runs", async () => {
  const firstSearch = createSearchConnection();
  firstSearch.respondWith(async () => payload(["first-needle.ts"]));
  const view = renderSearch({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: firstSearch.connection },
  });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["first-needle.ts"]));

  const secondPending = deferred<SearchPayload>();
  const secondSearch = createSearchConnection();
  secondSearch.respondWith(async () => secondPending.promise);
  const thirdPending = deferred<SearchPayload>();
  const thirdSearch = createSearchConnection();
  thirdSearch.respondWith(async () => thirdPending.promise);
  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: secondSearch.connection, epoch: 2 },
  });
  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: thirdSearch.connection, epoch: 3 },
  });
  await vi.waitFor(() => expect(thirdSearch.requests).toHaveLength(1));
  expect(secondSearch.requests).toEqual([]);
  expect(view.current.loading).toBe(true);
  expect(entriesOf(view.current)).toEqual([]);
  thirdPending.resolve(payload(["third-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["third-needle.ts"]));
  expect(secondSearch.requests).toEqual([]);
});

it("does not start a superseded connection refresh when scopes return synchronously to the current scope", async () => {
  const firstSearch = createSearchConnection();
  firstSearch.respondWith(async (_options, call) =>
    call === 1 ? payload(["first-needle.ts"]) : payload(["refreshed-first.ts"]),
  );
  const firstScope = { ...baseScope, connection: firstSearch.connection };
  const view = renderSearch({ enabled: true, query: "needle", scope: firstScope });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["first-needle.ts"]));

  const secondPending = deferred<SearchPayload>();
  const secondSearch = createSearchConnection();
  secondSearch.respondWith(async () => secondPending.promise);
  view.render({
    enabled: true,
    query: "needle",
    scope: { ...baseScope, connection: secondSearch.connection, epoch: 2 },
  });
  view.render({ enabled: true, query: "needle", scope: firstScope });
  expect(entriesOf(view.current)).toEqual(["first-needle.ts"]);

  const queryKey = workspaceFileSearchQueryKey(baseScope.serverId, baseScope.cwd, "needle");
  await queryClient.refetchQueries({ queryKey, exact: true });
  expect(secondSearch.requests).toEqual([]);
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["refreshed-first.ts"]));
});

it("keeps a failed scope's outcome when a manual refetch is cancelled so returning to the older scope refreshes", async () => {
  const oldSearch = createSearchConnection();
  oldSearch.respondWith(async (_options, call) =>
    call === 1 ? payload(["old-needle.ts"]) : payload(["recovered-old-needle.ts"]),
  );
  const oldScope = { ...baseScope, connection: oldSearch.connection };
  const view = renderSearch({ enabled: true, query: "needle", scope: oldScope });
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["old-needle.ts"]));

  const newSearch = createSearchConnection();
  const failed = deferred<SearchPayload>();
  newSearch.respondWith(async () => failed.promise);
  const nextScope = { ...baseScope, connection: newSearch.connection, epoch: 2 };
  view.render({ enabled: true, query: "needle", scope: nextScope });
  expect(entriesOf(view.current)).toEqual([]);
  await vi.waitFor(() => expect(newSearch.requests).toHaveLength(1));
  await act(async () => {
    failed.reject(new Error("replacement unavailable"));
  });
  await vi.waitFor(() => expect(view.current.failed).toBe(true));
  expect(view.current.loading).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  const refetchPending = deferred<SearchPayload>();
  newSearch.respondWith(async () => refetchPending.promise);
  const queryKey = workspaceFileSearchQueryKey(baseScope.serverId, baseScope.cwd, "needle");
  const refetchPromise = queryClient.refetchQueries({ queryKey, exact: true });
  await vi.waitFor(() => expect(newSearch.requests).toHaveLength(2));
  await vi.waitFor(() => expect(view.current.loading).toBe(true));
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);
  await act(async () => {
    await queryClient.cancelQueries({ queryKey, exact: true });
    await refetchPromise;
  });
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(true);
  expect(entriesOf(view.current)).toEqual([]);
  expect(newSearch.requests).toHaveLength(2);

  view.render({ enabled: true, query: "needle", scope: oldScope });
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);
  await vi.waitFor(() => expect(oldSearch.requests).toHaveLength(2));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["recovered-old-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});
