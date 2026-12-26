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

function createSearchConnection() {
  const requests: Array<{ cwd?: string; query: string }> = [];
  let respond: (options: { cwd?: string; query: string }) => Promise<SearchPayload> = async () =>
    payload([]);
  const connection: WorkspaceFileSearchConnection = {
    getDirectorySuggestions: async (options) => {
      requests.push({ cwd: options.cwd, query: options.query });
      return respond(options);
    },
  };
  return {
    connection,
    requests,
    respondWith(next: (options: { cwd?: string; query: string }) => Promise<SearchPayload>) {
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
