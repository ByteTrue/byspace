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

async function flushMicrotasks(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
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

let root: Root | undefined;
let queryClient: QueryClient;

beforeEach(() => {
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
});

afterEach(() => {
  if (root) {
    flushSync(() => root!.unmount());
    root = undefined;
  }
  queryClient.clear();
  document.body.replaceChildren();
});

function renderSearch(input: {
  enabled: boolean;
  query: string;
  scope: WorkspaceFileSearchQueryScope;
}) {
  let result!: ReturnType<typeof useWorkspaceFileSearchQuery>;
  const container = document.createElement("div");
  document.body.append(container);
  root ??= createRoot(container);
  const render = (next: typeof input) => {
    flushSync(() => {
      root!.render(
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
  expect(
    queryClient
      .getQueryCache()
      .getAll()
      .map((query) => query.queryKey),
  ).toEqual([workspaceFileSearchQueryKey("server-1", "/repo-a", "needle")]);
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  refreshed.resolve(payload(["new-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["new-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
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
  expect(
    queryClient
      .getQueryCache()
      .getAll()
      .map((query) => query.queryKey),
  ).toEqual([workspaceFileSearchQueryKey("server-1", "/repo-a", "needle")]);
  expect(view.current.loading).toBe(true);
  expect(view.current.failed).toBe(false);
  expect(entriesOf(view.current)).toEqual([]);

  refreshed.resolve(payload(["new-needle.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["new-needle.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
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
  await flushMicrotasks();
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

  firstA.resolve(payload(["stale-a.ts"]));
  await flushMicrotasks();
  expect(entriesOf(view.current)).toEqual([]);
  expect(view.current.loading).toBe(true);

  inB.resolve(payload(["stale-b.ts"]));
  await flushMicrotasks();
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

  oldRequest.reject(new Error("old connection closed"));
  await flushMicrotasks();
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
  await flushMicrotasks();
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

  oldRequest.resolve(payload(["stale-old-needle.ts"]));
  await flushMicrotasks();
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

  firstA.resolve(payload(["stale-server-a.ts"]));
  await flushMicrotasks();
  expect(entriesOf(view.current)).toEqual([]);
  expect(view.current.loading).toBe(true);

  inB.resolve(payload(["stale-server-b.ts"]));
  await flushMicrotasks();
  expect(entriesOf(view.current)).toEqual([]);
  expect(view.current.loading).toBe(true);

  freshA.resolve(payload(["fresh-server-a.ts"]));
  await vi.waitFor(() => expect(entriesOf(view.current)).toEqual(["fresh-server-a.ts"]));
  expect(view.current.loading).toBe(false);
  expect(view.current.failed).toBe(false);
});
