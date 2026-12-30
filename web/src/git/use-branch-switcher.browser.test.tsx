import { act } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { i18n } from "@/i18n/i18next";
import {
  checkoutBranchSuggestionsQueryKey,
  checkoutStatusQueryKey,
  invalidateCheckoutGitQueriesForServer,
} from "@/git/query-keys";
import type { BranchSwitcherConnection } from "@/git/branch-switcher-operations";
import { useBranchSwitcher } from "@/git/use-branch-switcher";
import { getPendingConfirmDialog } from "@/utils/confirm-dialog";
import type { ToastApi } from "@/widgets/toast-host";

type BranchPayload = Awaited<ReturnType<BranchSwitcherConnection["getBranchSuggestions"]>>;
type BranchSwitcherResult = ReturnType<typeof useBranchSwitcher>;
type BranchSuggestionsRequest = Parameters<BranchSwitcherConnection["getBranchSuggestions"]>[0];

function branchPayload(names: string[]): BranchPayload {
  return {
    branches: names,
    branchDetails: names.map((name, index) => ({
      name,
      committerDate: index + 1,
      hasLocal: true,
    })),
    occupiedBranches: [],
    error: null,
    requestId: "branch-suggestions",
  };
}

function trackedRequest<T>() {
  return Promise.withResolvers<T>();
}

type BranchSwitcherOperation =
  | "suggestions"
  | "stashList"
  | "stashSave"
  | "stashPop"
  | "switchBranch";

interface BranchSwitcherCall {
  op: BranchSwitcherOperation;
  cwd: string;
  branch?: string | null;
  index?: number;
  byspaceOnly?: boolean;
}

interface StashSeed {
  branch: string | null;
  message?: string;
}

interface StashEntry {
  branch: string | null;
  message: string;
}

interface BranchSwitcherFixtureOptions {
  branches?: (cwd: string, call: number) => string[];
  getBranchSuggestions?: (
    request: BranchSuggestionsRequest,
    context: { call: number },
  ) => Promise<BranchPayload>;
  uncommittedByCwd?: Record<string, boolean>;
  retryFailure?: boolean;
  stashesByCwd?: Record<string, StashSeed[]>;
}

interface BranchSwitcherFixture {
  connection: BranchSwitcherConnection;
  calls: BranchSwitcherCall[];
  suggestionCalls: string[];
  stashes: Map<string, StashEntry[]>;
}

function createBranchSwitcherFixture(
  options: BranchSwitcherFixtureOptions = {},
): BranchSwitcherFixture {
  const calls: BranchSwitcherCall[] = [];
  const suggestionCalls: string[] = [];
  const uncommitted = new Map(Object.entries(options.uncommittedByCwd ?? {}));
  const stashes = new Map<string, StashEntry[]>();
  for (const [cwd, entries] of Object.entries(options.stashesByCwd ?? {})) {
    stashes.set(
      cwd,
      entries.map((entry) => ({ branch: entry.branch, message: entry.message ?? "byspace stash" })),
    );
  }
  const connection: BranchSwitcherConnection = {
    getBranchSuggestions: async (request) => {
      const call = suggestionCalls.length + 1;
      suggestionCalls.push(request.cwd);
      calls.push({ op: "suggestions", cwd: request.cwd });
      if (options.getBranchSuggestions) {
        return options.getBranchSuggestions(request, { call });
      }
      return branchPayload(options.branches ? options.branches(request.cwd, call) : []);
    },
    stashList: async (cwd, requestOptions = {}) => {
      calls.push({ op: "stashList", cwd, byspaceOnly: requestOptions.byspaceOnly });
      const entries = (stashes.get(cwd) ?? []).map((entry, index) => ({
        index,
        message: entry.message,
        branch: entry.branch,
        isBySpace: true,
      }));
      return { cwd, entries, error: null, requestId: "stash-list" };
    },
    stashSave: async (cwd, requestOptions = {}) => {
      calls.push({ op: "stashSave", cwd, branch: requestOptions.branch });
      const entries = stashes.get(cwd) ?? [];
      entries.unshift({ branch: requestOptions.branch ?? null, message: "byspace stash" });
      stashes.set(cwd, entries);
      uncommitted.set(cwd, false);
      return { cwd, success: true, error: null, requestId: "stash-save" };
    },
    stashPop: async (cwd, stashIndex) => {
      calls.push({ op: "stashPop", cwd, index: stashIndex });
      const entries = stashes.get(cwd);
      if (entries) entries.splice(stashIndex, 1);
      return { cwd, success: true, error: null, requestId: "stash-pop" };
    },
    checkoutSwitchBranch: async (cwd, branch) => {
      calls.push({ op: "switchBranch", cwd, branch });
      if (uncommitted.get(cwd)) {
        return {
          cwd,
          success: false,
          branch,
          dirty: true,
          error: { code: "UNKNOWN", message: "Cannot switch with uncommitted changes" },
          requestId: "branch-switch",
        };
      }
      if (options.retryFailure) {
        return {
          cwd,
          success: false,
          branch,
          error: { code: "NOT_ALLOWED", message: "Branch disappeared" },
          requestId: "branch-switch",
        };
      }
      return { cwd, success: true, branch, error: null, requestId: "branch-switch" };
    },
  };
  return { connection, calls, suggestionCalls, stashes };
}

const toast: ToastApi = {
  show: () => undefined,
  copied: () => undefined,
  error: () => undefined,
  dismiss: () => undefined,
  whenIdle: () => undefined,
};

function createToastRecorder() {
  const shown: string[] = [];
  const errors: string[] = [];
  return {
    shown,
    errors,
    toast: {
      show: (content) => {
        shown.push(String(content));
      },
      copied: () => undefined,
      error: (message) => {
        errors.push(message);
      },
      dismiss: () => undefined,
      whenIdle: () => undefined,
    } satisfies ToastApi,
  };
}

async function answerConfirm(confirmed: boolean) {
  await vi.waitFor(() => expect(getPendingConfirmDialog()).not.toBeNull());
  const pending = getPendingConfirmDialog();
  if (!pending) throw new Error("Expected a pending confirmation dialog");
  pending.settle(confirmed);
  return pending.input;
}

interface SwitcherInput {
  connection: BranchSwitcherConnection | null;
  normalizedServerId: string;
  workspaceDirectory: string | null;
  currentBranchName: string | null;
  isGitCheckout: boolean;
  isConnected: boolean;
  connectionEpoch: number;
}

interface HarnessInput extends SwitcherInput {
  toast: ToastApi;
  queryClient: QueryClient;
}

function Harness({
  input,
  capture,
}: {
  input: HarnessInput;
  capture: (result: BranchSwitcherResult) => void;
}) {
  const result = useBranchSwitcher(input);
  capture(result);
  return null;
}

let root: Root | undefined;
let queryClient: QueryClient;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
});

afterEach(() => {
  const pendingDialog = getPendingConfirmDialog();
  if (pendingDialog) pendingDialog.settle(false);
  unmountSwitcher();
  queryClient.clear();
  document.body.replaceChildren();
});

function unmountSwitcher() {
  if (!root) return;
  const mountedRoot = root;
  root = undefined;
  flushSync(() => mountedRoot.unmount());
}

function renderSwitcher(input: SwitcherInput, toastOverride: ToastApi = toast) {
  let result!: BranchSwitcherResult;
  const container = document.createElement("div");
  document.body.append(container);
  root ??= createRoot(container);
  const mountedRoot = root;
  const render = (nextInput: SwitcherInput) => {
    flushSync(() => {
      mountedRoot.render(
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <Harness
              input={{ ...nextInput, toast: toastOverride, queryClient }}
              capture={(nextResult) => {
                result = nextResult;
              }}
            />
          </I18nextProvider>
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

function renderSwitcherPair(firstInput: SwitcherInput, secondInput: SwitcherInput) {
  const results: BranchSwitcherResult[] = [];
  const renderHistory: BranchSwitcherResult[][] = [[], []];
  const container = document.createElement("div");
  document.body.append(container);
  root ??= createRoot(container);
  const mountedRoot = root;
  const render = (next: { first: SwitcherInput; second: SwitcherInput | null }) => {
    flushSync(() => {
      mountedRoot.render(
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <Harness
              input={{ ...next.first, toast, queryClient }}
              capture={(nextResult) => {
                results[0] = nextResult;
                renderHistory[0]!.push(nextResult);
              }}
            />
            {next.second ? (
              <Harness
                input={{ ...next.second, toast, queryClient }}
                capture={(nextResult) => {
                  results[1] = nextResult;
                  renderHistory[1]!.push(nextResult);
                }}
              />
            ) : null}
          </I18nextProvider>
        </QueryClientProvider>,
      );
    });
  };
  render({ first: firstInput, second: secondInput });
  return {
    first: () => results[0]!,
    second: () => results[1]!,
    firstRenders: () => renderHistory[0]!,
    secondRenders: () => renderHistory[1]!,
    render,
  };
}

function queryState(queryKey: readonly unknown[]) {
  const state = queryClient.getQueryState(queryKey);
  if (!state) throw new Error(`Expected query state for ${JSON.stringify(queryKey)}`);
  return state;
}

function optionIds(result: BranchSwitcherResult): string[] {
  return result.branchOptions.map((option) => option.id);
}

const baseInput = {
  normalizedServerId: "server-1",
  currentBranchName: "main",
  isGitCheckout: true,
  isConnected: true,
  connectionEpoch: 1,
};

it("shares branch suggestions for the same directory across workspaces and separates servers and directories", async () => {
  const fixture = createBranchSwitcherFixture({
    branches: (cwd) => (cwd === "/repo-a" ? ["repo-a-main", "repo-a-next"] : ["repo-b-main"]),
  });
  const serverTwoFixture = createBranchSwitcherFixture({
    branches: () => ["server-2-main"],
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: fixture.connection,
    workspaceDirectory: "/repo-a",
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(fixture.suggestionCalls).toEqual(["/repo-a"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["repo-a-main", "repo-a-next"]));

  // A second workspace view on the same server and directory reuses the directory-backed cache.
  const cachedPayload = queryClient.getQueryData(
    checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, "/repo-a"),
  );
  view.render({
    ...baseInput,
    connection: fixture.connection,
    workspaceDirectory: "/repo-a",
  });
  expect(fixture.suggestionCalls).toEqual(["/repo-a"]);
  expect(
    queryState(checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, "/repo-a"))
      .fetchStatus,
  ).toBe("idle");
  expect(
    queryClient.getQueryData(
      checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, "/repo-a"),
    ),
  ).toBe(cachedPayload);
  expect(optionIds(view.current)).toEqual(["repo-a-main", "repo-a-next"]);

  // The same server pointing at a different directory must not reuse the old cache.
  view.render({
    ...baseInput,
    connection: fixture.connection,
    workspaceDirectory: "/repo-b",
  });
  await vi.waitFor(() => expect(fixture.suggestionCalls).toEqual(["/repo-a", "/repo-b"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["repo-b-main"]));

  // The same directory on another server stays isolated.
  view.render({
    ...baseInput,
    connection: serverTwoFixture.connection,
    normalizedServerId: "server-2",
    workspaceDirectory: "/repo-a",
  });
  await vi.waitFor(() => expect(serverTwoFixture.suggestionCalls).toEqual(["/repo-a"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["server-2-main"]));
  expect(fixture.suggestionCalls).toEqual(["/repo-a", "/repo-b"]);
});

it("hides stale suggestions on same-path reconnect and accepts only the refreshed payload", async () => {
  const serverId = baseInput.normalizedServerId;
  const cwd = "/repo-a";
  const oldResponse = trackedRequest<BranchPayload>();
  const oldFixture = createBranchSwitcherFixture({
    getBranchSuggestions: (_request, { call }) => {
      if (call === 1) return Promise.resolve(branchPayload(["main", "epoch-1"]));
      return oldResponse.promise;
    },
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: ({ cwd: requestedCwd }) => {
      expect(requestedCwd).toBe(cwd);
      return freshResponse.promise;
    },
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "epoch-1"]));
  expect(
    queryClient
      .getQueryCache()
      .getAll()
      .map((query) => query.queryKey),
  ).toEqual([checkoutBranchSuggestionsQueryKey(serverId, cwd)]);
  expect(queryClient.getQueryData(checkoutBranchSuggestionsQueryKey(serverId, cwd))).toEqual(
    branchPayload(["main", "epoch-1"]),
  );

  // Host runtime marks directory-backed caches stale before the new connection epoch renders.
  void invalidateCheckoutGitQueriesForServer(queryClient, serverId);
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd, cwd]));
  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));
  expect(view.current.branchOptions).toEqual([]);

  // A late reply from the old connection epoch must not repopulate options or cache.
  await act(async () => {
    oldResponse.resolve(branchPayload(["main", "stale-epoch-1"]));
  });
  expect(view.current.branchOptions).toEqual([]);
  expect(queryClient.getQueryData(checkoutBranchSuggestionsQueryKey(serverId, cwd))).toEqual(
    branchPayload(["main", "epoch-1"]),
  );

  freshResponse.resolve(branchPayload(["main", "epoch-2"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "epoch-2"]));
  expect(queryClient.getQueryData(checkoutBranchSuggestionsQueryKey(serverId, cwd))).toEqual(
    branchPayload(["main", "epoch-2"]),
  );
  expect(
    queryClient
      .getQueryCache()
      .getAll()
      .map((query) => query.queryKey),
  ).toEqual([checkoutBranchSuggestionsQueryKey(serverId, cwd)]);
});

it("refreshes a returning host when another host requested the same connection epoch number", async () => {
  const cwd = "/repo-a";
  const serverA = "server-a";
  const serverB = "server-b";
  const fixtureA = createBranchSwitcherFixture({
    branches: (_cwd, call) => (call === 1 ? ["main", "a-epoch-1"] : ["main", "a-epoch-2"]),
  });
  const fixtureB = createBranchSwitcherFixture({
    branches: () => ["main", "b-epoch-2"],
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: fixtureA.connection,
    normalizedServerId: serverA,
    workspaceDirectory: cwd,
    connectionEpoch: 1,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(fixtureA.suggestionCalls).toEqual([cwd]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "a-epoch-1"]));

  // The other host's request at epoch 2 must not suppress host A's refresh when
  // host A returns at the same epoch number with its older epoch-1 cache still fresh.
  view.render({
    ...baseInput,
    connection: fixtureB.connection,
    normalizedServerId: serverB,
    workspaceDirectory: cwd,
    connectionEpoch: 2,
  });
  await vi.waitFor(() => expect(fixtureB.suggestionCalls).toEqual([cwd]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "b-epoch-2"]));

  view.render({
    ...baseInput,
    connection: fixtureA.connection,
    normalizedServerId: serverA,
    workspaceDirectory: cwd,
    connectionEpoch: 2,
  });
  await vi.waitFor(() => expect(fixtureA.suggestionCalls).toEqual([cwd, cwd]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "a-epoch-2"]));
});

it("refreshes a previously visited directory after a same-epoch connection replacement", async () => {
  const original = createBranchSwitcherFixture({ branches: () => ["original"] });
  const replacement = createBranchSwitcherFixture({ branches: (cwd) => [`new-${cwd.slice(1)}`] });
  const view = renderSwitcher({
    ...baseInput,
    connection: original.connection,
    workspaceDirectory: "/repo-a",
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["original"]));

  view.render({ ...baseInput, connection: replacement.connection, workspaceDirectory: "/repo-b" });
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["new-repo-b"]));
  view.render({ ...baseInput, connection: replacement.connection, workspaceDirectory: "/repo-a" });
  expect(optionIds(view.current)).toEqual([]);
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["new-repo-a"]));
  expect(replacement.suggestionCalls).toEqual(["/repo-b", "/repo-a"]);
});

it.each([
  ["a reconnect", { epoch: baseInput.connectionEpoch + 1, replaceConnection: false }],
  [
    "a same-epoch connection replacement",
    { epoch: baseInput.connectionEpoch, replaceConnection: true },
  ],
] as const)(
  "requests fresh suggestions when a directory remounts after %s",
  async (_label, change) => {
    const cwd = "/repo-a";
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, refetchOnMount: false } },
    });
    const freshResponse = trackedRequest<BranchPayload>();
    const initial = createBranchSwitcherFixture({
      getBranchSuggestions: (_request, { call }) =>
        call === 1 ? Promise.resolve(branchPayload(["main", "cached-old"])) : freshResponse.promise,
    });
    const view = renderSwitcher({
      ...baseInput,
      connection: initial.connection,
      workspaceDirectory: cwd,
    });
    flushSync(() => view.current.setIsOpen(true));
    await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "cached-old"]));
    expect(initial.suggestionCalls).toEqual([cwd]);
    unmountSwitcher();

    const freshFixture = createBranchSwitcherFixture({
      getBranchSuggestions: () => freshResponse.promise,
    });
    const remounted = renderSwitcher({
      ...baseInput,
      connection: change.replaceConnection ? freshFixture.connection : initial.connection,
      connectionEpoch: change.epoch,
      workspaceDirectory: cwd,
    });
    flushSync(() => remounted.current.setIsOpen(true));
    expect(remounted.current.branchOptions).toEqual([]);

    const initialCalls = change.replaceConnection ? [cwd] : [cwd, cwd];
    const replacementCalls = change.replaceConnection ? [cwd] : [];
    await vi.waitFor(() => {
      expect(initial.suggestionCalls).toEqual(initialCalls);
      expect(freshFixture.suggestionCalls).toEqual(replacementCalls);
    });
    freshResponse.resolve(branchPayload(["main", "fresh"]));
    await vi.waitFor(() => expect(optionIds(remounted.current)).toEqual(["main", "fresh"]));
  },
);

it("requests a remounted directory once when the fresh connection answers immediately", async () => {
  const cwd = "/repo-a";
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, refetchOnMount: false } },
  });
  const initial = createBranchSwitcherFixture({ branches: () => ["main", "cached-old"] });
  const view = renderSwitcher({
    ...baseInput,
    connection: initial.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "cached-old"]));
  unmountSwitcher();

  const freshFixture = createBranchSwitcherFixture({ branches: () => ["main", "fresh"] });
  const remounted = renderSwitcher({
    ...baseInput,
    connection: freshFixture.connection,
    connectionEpoch: baseInput.connectionEpoch + 1,
    workspaceDirectory: cwd,
  });
  flushSync(() => remounted.current.setIsOpen(true));
  await vi.waitFor(() => expect(optionIds(remounted.current)).toEqual(["main", "fresh"]));
  expect(freshFixture.suggestionCalls).toEqual([cwd]);
  expect(initial.suggestionCalls).toEqual([cwd]);
});

it("reuses cached suggestions when a new observer mounts on the same live connection", async () => {
  const cwd = "/repo-a";
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, refetchOnMount: false } },
  });
  const fixture = createBranchSwitcherFixture({ branches: () => ["main", "shared"] });
  const input = {
    ...baseInput,
    connection: fixture.connection,
    workspaceDirectory: cwd,
  };
  const view = renderSwitcher(input);
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "shared"]));
  unmountSwitcher();

  const remounted = renderSwitcher(input);
  flushSync(() => remounted.current.setIsOpen(true));
  expect(optionIds(remounted.current)).toEqual(["main", "shared"]);
  expect(fixture.suggestionCalls).toEqual([cwd]);
});

it("refreshes cached suggestions when the connection is replaced at the same epoch", async () => {
  const cwd = "/repo-a";
  const oldFixture = createBranchSwitcherFixture({
    branches: () => ["main", "cached"],
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => freshResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "cached"]));

  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));
  expect(view.current.branchOptions).toEqual([]);
  freshResponse.resolve(branchPayload(["main", "fresh"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "fresh"]));
});

it("replaces an in-flight initial fetch when the connection is replaced at the same epoch", async () => {
  const cwd = "/repo-a";
  const oldResponse = trackedRequest<BranchPayload>();
  const oldFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => oldResponse.promise,
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => freshResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd]));

  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));

  await act(async () => {
    oldResponse.resolve(branchPayload(["main", "stale-same-epoch"]));
  });
  expect(view.current.branchOptions).toEqual([]);
  expect(
    queryClient.getQueryData(checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd)),
  ).toBeUndefined();

  freshResponse.resolve(branchPayload(["main", "fresh-same-epoch"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "fresh-same-epoch"]));
});

it("replaces an in-flight initial fetch when the connection epoch changes", async () => {
  const cwd = "/repo-a";
  const oldResponse = trackedRequest<BranchPayload>();
  const oldFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => oldResponse.promise,
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => freshResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd]));

  // With no cached data TanStack dedupes a same-key fetch onto the old promise.
  // The epoch change must cancel that request and issue the new-epoch request now.
  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));

  await act(async () => {
    oldResponse.resolve(branchPayload(["main", "stale-epoch-1"]));
  });
  expect(view.current.branchOptions).toEqual([]);
  expect(
    queryClient.getQueryData(checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd)),
  ).toBeUndefined();

  freshResponse.resolve(branchPayload(["main", "epoch-2"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "epoch-2"]));
});

it("keeps the refreshed epoch when a superseded initial request rejects late", async () => {
  const cwd = "/repo-a";
  const oldResponse = trackedRequest<BranchPayload>();
  const oldFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => oldResponse.promise,
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => freshResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd]));

  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));

  await act(async () => {
    oldResponse.reject(new Error("old connection closed"));
  });
  expect(view.current.branchOptions).toEqual([]);
  expect(
    queryState(checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd)).error,
  ).toBeNull();
  expect(freshFixture.suggestionCalls).toEqual([cwd]);

  freshResponse.resolve(branchPayload(["main", "epoch-2"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "epoch-2"]));
});

it("hides old cached branches when a same-epoch replacement fails while an old success is still in flight", async () => {
  const cwd = "/repo-a";
  const oldResponse = trackedRequest<BranchPayload>();
  const oldFixture = createBranchSwitcherFixture({
    getBranchSuggestions: (_request, { call }) =>
      call === 1 ? Promise.resolve(branchPayload(["main", "cached-old"])) : oldResponse.promise,
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => freshResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "cached-old"]));

  void invalidateCheckoutGitQueriesForServer(queryClient, baseInput.normalizedServerId);
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd, cwd]));

  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));
  expect(view.current.branchOptions).toEqual([]);

  await act(async () => {
    oldResponse.resolve(branchPayload(["main", "stale-old-success"]));
  });
  expect(view.current.branchOptions).toEqual([]);

  await act(async () => {
    freshResponse.reject(new Error("fresh connection failed"));
  });
  await vi.waitFor(() =>
    expect(
      queryState(checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd)).error,
    ).not.toBeNull(),
  );
  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    workspaceDirectory: cwd,
  });
  expect(view.current.branchOptions).toEqual([]);
  expect(freshFixture.suggestionCalls).toEqual([cwd]);
});

it("ignores a late old-connection failure while a same-epoch replacement is pending", async () => {
  const cwd = "/repo-a";
  const oldResponse = trackedRequest<BranchPayload>();
  const oldFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => oldResponse.promise,
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => freshResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd]));

  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));

  await act(async () => {
    oldResponse.reject(new Error("old connection closed"));
  });
  expect(view.current.branchOptions).toEqual([]);
  expect(
    queryState(checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd)).error,
  ).toBeNull();
  expect(freshFixture.suggestionCalls).toEqual([cwd]);

  freshResponse.resolve(branchPayload(["main", "fresh-same-epoch"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "fresh-same-epoch"]));
});

it("does not show old cached branches when a reconnected connection fails its first request", async () => {
  const cwd = "/repo-a";
  const oldFixture = createBranchSwitcherFixture({
    branches: () => ["main", "cached-old"],
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const recoveredResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: (_request, { call }) =>
      call === 1 ? freshResponse.promise : recoveredResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "cached-old"]));

  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));
  expect(view.current.branchOptions).toEqual([]);

  await act(async () => {
    freshResponse.reject(new Error("fresh connection unavailable"));
  });
  await vi.waitFor(() =>
    expect(
      queryState(checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd)).status,
    ).toBe("error"),
  );
  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  expect(view.current.branchOptions).toEqual([]);
  expect(freshFixture.suggestionCalls).toEqual([cwd]);

  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    connectionEpoch: 3,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd, cwd]));
  expect(view.current.branchOptions).toEqual([]);
  recoveredResponse.resolve(branchPayload(["main", "recovered"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "recovered"]));
});

it("does not loop retries after the current connection request fails", async () => {
  let calls = 0;
  const fixture = createBranchSwitcherFixture({
    getBranchSuggestions: async () => {
      calls += 1;
      return { ...branchPayload([]), error: "suggestions unavailable" };
    },
  });
  const cwd = "/repo-a";
  const view = renderSwitcher({
    ...baseInput,
    connection: fixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(calls).toBe(1));
  await vi.waitFor(() =>
    expect(
      queryState(checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd)).status,
    ).toBe("error"),
  );
  expect(calls).toBe(1);
  expect(view.current.branchOptions).toEqual([]);

  flushSync(() => view.current.setIsOpen(false));
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(calls).toBe(2));
});

it("ignores an earlier host's old request after A to B to A navigation", async () => {
  const cwd = "/repo-a";
  const serverA = "server-a";
  const serverB = "server-b";
  const firstAResponse = trackedRequest<BranchPayload>();
  const secondAResponse = trackedRequest<BranchPayload>();
  const bResponse = trackedRequest<BranchPayload>();
  const firstA = createBranchSwitcherFixture({
    getBranchSuggestions: () => firstAResponse.promise,
  });
  const secondA = createBranchSwitcherFixture({
    getBranchSuggestions: () => secondAResponse.promise,
  });
  const b = createBranchSwitcherFixture({
    getBranchSuggestions: () => bResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: firstA.connection,
    normalizedServerId: serverA,
    workspaceDirectory: cwd,
    connectionEpoch: 1,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(firstA.suggestionCalls).toEqual([cwd]));

  view.render({
    ...baseInput,
    connection: b.connection,
    normalizedServerId: serverB,
    workspaceDirectory: cwd,
    connectionEpoch: 2,
  });
  await vi.waitFor(() => expect(b.suggestionCalls).toEqual([cwd]));
  bResponse.resolve(branchPayload(["main", "b-epoch-2"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "b-epoch-2"]));

  view.render({
    ...baseInput,
    connection: secondA.connection,
    normalizedServerId: serverA,
    workspaceDirectory: cwd,
    connectionEpoch: 2,
  });
  await vi.waitFor(() => expect(secondA.suggestionCalls).toEqual([cwd]));
  expect(view.current.branchOptions).toEqual([]);

  await act(async () => {
    firstAResponse.resolve(branchPayload(["main", "stale-a-epoch-1"]));
  });
  expect(view.current.branchOptions).toEqual([]);
  expect(secondA.suggestionCalls).toEqual([cwd]);

  secondAResponse.resolve(branchPayload(["main", "a-epoch-2"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "a-epoch-2"]));
});

it("dedupes shared suggestions and refreshes once for multiple observers", async () => {
  const cwd = "/repo-a";
  const response = trackedRequest<BranchPayload>();
  const fixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => response.promise,
  });
  const input = {
    ...baseInput,
    connection: fixture.connection,
    workspaceDirectory: cwd,
  };
  const pair = renderSwitcherPair(input, input);
  flushSync(() => {
    pair.first().setIsOpen(true);
    pair.second().setIsOpen(true);
  });
  await vi.waitFor(() => expect(fixture.suggestionCalls).toEqual([cwd]));

  pair.render({ first: input, second: null });
  response.resolve(branchPayload(["main", "shared"]));
  await vi.waitFor(() => expect(optionIds(pair.first())).toEqual(["main", "shared"]));
  expect(fixture.suggestionCalls).toEqual([cwd]);

  pair.render({ first: input, second: input });
  expect(optionIds(pair.first())).toEqual(["main", "shared"]);
  expect(optionIds(pair.second())).toEqual(["main", "shared"]);
  expect(fixture.suggestionCalls).toEqual([cwd]);

  const freshFixture = createBranchSwitcherFixture({
    branches: () => ["main", "refreshed"],
  });
  const freshInput = { ...input, connection: freshFixture.connection };
  pair.render({ first: freshInput, second: freshInput });
  await vi.waitFor(() => expect(optionIds(pair.first())).toEqual(["main", "refreshed"]));
  await vi.waitFor(() => expect(optionIds(pair.second())).toEqual(["main", "refreshed"]));
  expect(freshFixture.suggestionCalls).toEqual([cwd]);
});

it("does not let an offline observer cancel a live observer's pending suggestions", async () => {
  const cwd = "/repo-a";
  const response = trackedRequest<BranchPayload>();
  const fixture = createBranchSwitcherFixture({ getBranchSuggestions: () => response.promise });
  const live = { ...baseInput, connection: fixture.connection, workspaceDirectory: cwd };
  const pair = renderSwitcherPair(live, live);
  flushSync(() => pair.first().setIsOpen(true));
  await vi.waitFor(() => expect(fixture.suggestionCalls).toEqual([cwd]));

  await act(async () => {
    pair.render({ first: live, second: { ...live, connection: null, isConnected: false } });
  });
  response.resolve(branchPayload(["main", "live-branch"]));
  await vi.waitFor(() => expect(optionIds(pair.first())).toEqual(["main", "live-branch"]));
  expect(optionIds(pair.second())).toEqual([]);
  expect(fixture.suggestionCalls).toEqual([cwd]);
});

it("keeps an open observer refreshing when another observer is disabled during the same connection refresh", async () => {
  const cwd = "/repo-a";
  const oldResponse = trackedRequest<BranchPayload>();
  const oldFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => oldResponse.promise,
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => freshResponse.promise,
  });
  const oldInput = {
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  };
  const pair = renderSwitcherPair(oldInput, oldInput);
  flushSync(() => {
    pair.first().setIsOpen(true);
    pair.second().setIsOpen(true);
  });
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd]));

  const freshInput = {
    ...baseInput,
    connection: freshFixture.connection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  };
  pair.render({
    first: freshInput,
    second: { ...freshInput, isGitCheckout: false },
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));
  expect(pair.first().branchOptions).toEqual([]);

  await act(async () => {
    oldResponse.resolve(branchPayload(["main", "stale-old"]));
  });
  expect(pair.first().branchOptions).toEqual([]);
  expect(freshFixture.suggestionCalls).toEqual([cwd]);

  freshResponse.resolve(branchPayload(["main", "fresh-shared"]));
  await vi.waitFor(() => expect(optionIds(pair.first())).toEqual(["main", "fresh-shared"]));
  expect(freshFixture.suggestionCalls).toEqual([cwd]);
});

it("writes a stash with the active directory and restores it on the next switch to its branch", async () => {
  const serverId = baseInput.normalizedServerId;
  const currentCwd = "/repo-a";
  const otherCwd = "/repo-b";
  const otherServer = "server-2";
  const fixture = createBranchSwitcherFixture({
    uncommittedByCwd: { [currentCwd]: true },
  });
  const recorder = createToastRecorder();
  queryClient.setQueryData(checkoutStatusQueryKey(serverId, currentCwd), { isGit: true });
  queryClient.setQueryData(checkoutStatusQueryKey(serverId, otherCwd), { isGit: true });
  queryClient.setQueryData(checkoutStatusQueryKey(otherServer, currentCwd), { isGit: true });

  const view = renderSwitcher(
    {
      ...baseInput,
      connection: fixture.connection,
      workspaceDirectory: currentCwd,
    },
    recorder.toast,
  );

  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() =>
    expect(fixture.calls.filter(({ op }) => op === "suggestions")).toHaveLength(1),
  );

  view.current.handleBranchSelect("feature");
  expect((await answerConfirm(true)).title).toBe("Uncommitted changes");
  await vi.waitFor(() =>
    expect(fixture.calls.map(({ op, cwd, branch }) => ({ op, cwd, branch }))).toEqual([
      { op: "suggestions", cwd: currentCwd, branch: undefined },
      { op: "switchBranch", cwd: currentCwd, branch: "feature" },
      { op: "stashSave", cwd: currentCwd, branch: "main" },
      // Writing the stash refreshes the real branch-suggestions query for its directory.
      { op: "suggestions", cwd: currentCwd, branch: undefined },
      { op: "switchBranch", cwd: currentCwd, branch: "feature" },
      { op: "suggestions", cwd: currentCwd, branch: undefined },
    ]),
  );

  expect(queryState(checkoutStatusQueryKey(serverId, currentCwd)).isInvalidated).toBe(true);
  expect(queryState(checkoutStatusQueryKey(serverId, otherCwd)).isInvalidated).toBe(false);
  expect(queryState(checkoutStatusQueryKey(otherServer, currentCwd)).isInvalidated).toBe(false);
  expect(
    queryClient
      .getQueryCache()
      .getAll()
      .some((query) => query.queryKey[0] === "stashList"),
  ).toBe(false);

  // Switching back later reads the stash written above instead of an invalidation-only cache key.
  flushSync(() => view.current.setIsOpen(false));
  view.render({
    ...baseInput,
    connection: fixture.connection,
    workspaceDirectory: currentCwd,
    currentBranchName: "feature",
  });
  view.current.handleBranchSelect("main");
  await vi.waitFor(() =>
    expect(fixture.calls.filter(({ op }) => op === "stashList")).toHaveLength(1),
  );
  expect((await answerConfirm(true)).title).toBe("Restore stashed changes?");
  await vi.waitFor(() =>
    expect(fixture.calls.filter(({ op }) => op === "stashPop")).toHaveLength(1),
  );
  expect(recorder.shown).toEqual(["Stashed changes restored"]);

  expect(
    fixture.calls.map(({ op, cwd, branch, index, byspaceOnly }) => ({
      op,
      cwd,
      branch,
      index,
      byspaceOnly,
    })),
  ).toEqual([
    {
      op: "suggestions",
      cwd: currentCwd,
      branch: undefined,
      index: undefined,
      byspaceOnly: undefined,
    },
    {
      op: "switchBranch",
      cwd: currentCwd,
      branch: "feature",
      index: undefined,
      byspaceOnly: undefined,
    },
    { op: "stashSave", cwd: currentCwd, branch: "main", index: undefined, byspaceOnly: undefined },
    {
      op: "suggestions",
      cwd: currentCwd,
      branch: undefined,
      index: undefined,
      byspaceOnly: undefined,
    },
    {
      op: "switchBranch",
      cwd: currentCwd,
      branch: "feature",
      index: undefined,
      byspaceOnly: undefined,
    },
    {
      op: "suggestions",
      cwd: currentCwd,
      branch: undefined,
      index: undefined,
      byspaceOnly: undefined,
    },
    {
      op: "switchBranch",
      cwd: currentCwd,
      branch: "main",
      index: undefined,
      byspaceOnly: undefined,
    },
    {
      op: "stashList",
      cwd: currentCwd,
      branch: undefined,
      index: undefined,
      byspaceOnly: true,
    },
    { op: "stashPop", cwd: currentCwd, branch: undefined, index: 0, byspaceOnly: undefined },
  ]);
});

it("never offers stashes from another directory or server", async () => {
  const serverTwo = "server-2";
  const stashedCwd = "/repo-a";
  const unstashedCwd = "/repo-b";
  const first = createBranchSwitcherFixture({
    stashesByCwd: { [stashedCwd]: [{ branch: "feature" }] },
  });
  const second = createBranchSwitcherFixture({});
  const view = renderSwitcher({
    ...baseInput,
    connection: first.connection,
    workspaceDirectory: unstashedCwd,
  });

  await act(async () => {
    view.current.handleBranchSelect("feature");
  });
  await vi.waitFor(() =>
    expect(first.calls.map(({ op, cwd }) => ({ op, cwd }))).toEqual([
      { op: "switchBranch", cwd: unstashedCwd },
      { op: "stashList", cwd: unstashedCwd },
    ]),
  );
  expect(getPendingConfirmDialog()).toBeNull();
  expect(first.calls.some(({ op }) => op === "stashPop")).toBe(false);

  view.render({
    ...baseInput,
    connection: first.connection,
    workspaceDirectory: stashedCwd,
  });
  view.current.handleBranchSelect("feature");
  await vi.waitFor(() =>
    expect(first.calls.filter(({ op }) => op === "stashList")).toHaveLength(2),
  );
  expect((await answerConfirm(true)).title).toBe("Restore stashed changes?");
  await vi.waitFor(() =>
    expect(first.calls.filter(({ op }) => op === "stashPop")).toEqual([
      { op: "stashPop", cwd: stashedCwd, index: 0 },
    ]),
  );

  view.render({
    ...baseInput,
    connection: second.connection,
    normalizedServerId: serverTwo,
    workspaceDirectory: stashedCwd,
  });
  await act(async () => {
    view.current.handleBranchSelect("feature");
  });
  await vi.waitFor(() =>
    expect(second.calls.map(({ op, cwd }) => ({ op, cwd }))).toEqual([
      { op: "switchBranch", cwd: stashedCwd },
      { op: "stashList", cwd: stashedCwd },
    ]),
  );
  expect(getPendingConfirmDialog()).toBeNull();
  expect(second.calls.some(({ op }) => op === "stashPop")).toBe(false);
});

it.each([
  ["a reconnect", { epoch: baseInput.connectionEpoch + 1, replaceConnection: false }],
  [
    "a same-epoch connection replacement",
    { epoch: baseInput.connectionEpoch, replaceConnection: true },
  ],
] as const)(
  "never exposes the previous connection's suggestions to either observer when two observers remount together after %s",
  async (_label, change) => {
    const cwd = "/repo-a";
    const freshResponse = trackedRequest<BranchPayload>();
    const oldFixture = createBranchSwitcherFixture({
      getBranchSuggestions: (_request, { call }) =>
        call === 1 ? Promise.resolve(branchPayload(["main", "old-branch"])) : freshResponse.promise,
    });
    const oldInput = {
      ...baseInput,
      connection: oldFixture.connection,
      workspaceDirectory: cwd,
    };
    const oldView = renderSwitcherPair(oldInput, oldInput);
    flushSync(() => {
      oldView.first().setIsOpen(true);
      oldView.second().setIsOpen(true);
    });
    await vi.waitFor(() => {
      expect(optionIds(oldView.first())).toEqual(["main", "old-branch"]);
      expect(optionIds(oldView.second())).toEqual(["main", "old-branch"]);
    });
    unmountSwitcher();

    const freshFixture = createBranchSwitcherFixture({
      getBranchSuggestions: () => freshResponse.promise,
    });
    const remountedInput = {
      ...baseInput,
      connection: change.replaceConnection ? freshFixture.connection : oldFixture.connection,
      connectionEpoch: change.epoch,
      workspaceDirectory: cwd,
    };
    const remounted = renderSwitcherPair(remountedInput, remountedInput);
    for (const snapshot of [...remounted.firstRenders(), ...remounted.secondRenders()]) {
      expect(optionIds(snapshot)).toEqual([]);
    }
    flushSync(() => {
      remounted.first().setIsOpen(true);
      remounted.second().setIsOpen(true);
    });
    for (const snapshot of [...remounted.firstRenders(), ...remounted.secondRenders()]) {
      expect(optionIds(snapshot)).toEqual([]);
    }

    const initialCalls = change.replaceConnection ? [cwd] : [cwd, cwd];
    const replacementCalls = change.replaceConnection ? [cwd] : [];
    await vi.waitFor(() => {
      expect(oldFixture.suggestionCalls).toEqual(initialCalls);
      expect(freshFixture.suggestionCalls).toEqual(replacementCalls);
    });

    freshResponse.resolve(branchPayload(["main", "fresh-branch"]));
    await vi.waitFor(() => {
      expect(optionIds(remounted.first())).toEqual(["main", "fresh-branch"]);
      expect(optionIds(remounted.second())).toEqual(["main", "fresh-branch"]);
    });
    expect(oldFixture.suggestionCalls).toEqual(initialCalls);
    expect(freshFixture.suggestionCalls).toEqual(replacementCalls);
  },
);

it("hides old cached suggestions from both observers when the replacement connection fails", async () => {
  const cwd = "/repo-a";
  const oldFixture = createBranchSwitcherFixture({
    branches: () => ["main", "old-branch"],
  });
  const oldInput = {
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  };
  const oldView = renderSwitcherPair(oldInput, oldInput);
  flushSync(() => {
    oldView.first().setIsOpen(true);
    oldView.second().setIsOpen(true);
  });
  await vi.waitFor(() => {
    expect(optionIds(oldView.first())).toEqual(["main", "old-branch"]);
    expect(optionIds(oldView.second())).toEqual(["main", "old-branch"]);
  });
  unmountSwitcher();

  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => freshResponse.promise,
  });
  const remountedInput = {
    ...baseInput,
    connection: freshFixture.connection,
    workspaceDirectory: cwd,
  };
  const remounted = renderSwitcherPair(remountedInput, remountedInput);
  flushSync(() => {
    remounted.first().setIsOpen(true);
    remounted.second().setIsOpen(true);
  });
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));
  await act(async () => {
    freshResponse.reject(new Error("replacement unavailable"));
  });
  await vi.waitFor(() =>
    expect(
      queryState(checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd)).status,
    ).toBe("error"),
  );
  expect(optionIds(remounted.first())).toEqual([]);
  expect(optionIds(remounted.second())).toEqual([]);
  for (const snapshot of [...remounted.firstRenders(), ...remounted.secondRenders()]) {
    expect(optionIds(snapshot)).toEqual([]);
  }
  remounted.render({ first: remountedInput, second: remountedInput });
  expect(optionIds(remounted.first())).toEqual([]);
  expect(optionIds(remounted.second())).toEqual([]);
  expect(freshFixture.suggestionCalls).toEqual([cwd]);
});

it("refreshes a different connection after a cancelled same-key refetch instead of showing the previous connection's fresh cache", async () => {
  const cwd = "/repo-a";
  const refetched = trackedRequest<BranchPayload>();
  const oldFixture = createBranchSwitcherFixture({
    getBranchSuggestions: (_request, { call }) =>
      call === 1 ? Promise.resolve(branchPayload(["main", "old-branch"])) : refetched.promise,
  });
  const freshResponse = trackedRequest<BranchPayload>();
  const freshFixture = createBranchSwitcherFixture({
    getBranchSuggestions: () => freshResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldFixture.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "old-branch"]));
  const queryKey = checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd);
  const refetchPromise = queryClient.refetchQueries({ queryKey, exact: true });
  await vi.waitFor(() => expect(oldFixture.suggestionCalls).toEqual([cwd, cwd]));
  await act(async () => {
    await queryClient.cancelQueries({ queryKey, exact: true });
    await refetchPromise;
  });

  flushSync(() => view.current.setIsOpen(false));
  view.render({
    ...baseInput,
    connection: freshFixture.connection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  expect(view.current.branchOptions).toEqual([]);
  await vi.waitFor(() => expect(freshFixture.suggestionCalls).toEqual([cwd]));
  freshResponse.resolve(branchPayload(["main", "fresh-branch"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "fresh-branch"]));
});

it("does not start a superseded connection refresh when scopes change synchronously before the refresh runs", async () => {
  const cwd = "/repo-a";
  const first = createBranchSwitcherFixture({ branches: () => ["main", "first-branch"] });
  const secondResponse = trackedRequest<BranchPayload>();
  const second = createBranchSwitcherFixture({
    getBranchSuggestions: () => secondResponse.promise,
  });
  const thirdResponse = trackedRequest<BranchPayload>();
  const third = createBranchSwitcherFixture({
    getBranchSuggestions: () => thirdResponse.promise,
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: first.connection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "first-branch"]));

  view.render({
    ...baseInput,
    connection: second.connection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  view.render({
    ...baseInput,
    connection: third.connection,
    connectionEpoch: 3,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(third.suggestionCalls).toEqual([cwd]));
  expect(second.suggestionCalls).toEqual([]);
  expect(view.current.branchOptions).toEqual([]);
  thirdResponse.resolve(branchPayload(["main", "third-branch"]));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "third-branch"]));
  expect(second.suggestionCalls).toEqual([]);
});

it("does not start a superseded connection refresh when scopes return synchronously to the current scope", async () => {
  const cwd = "/repo-a";
  const first = createBranchSwitcherFixture({
    branches: (_cwd, call) => (call === 1 ? ["main", "first-branch"] : ["main", "first-refreshed"]),
  });
  const firstInput = { ...baseInput, connection: first.connection, workspaceDirectory: cwd };
  const view = renderSwitcher(firstInput);
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "first-branch"]));

  const secondResponse = trackedRequest<BranchPayload>();
  const second = createBranchSwitcherFixture({
    getBranchSuggestions: () => secondResponse.promise,
  });
  view.render({
    ...baseInput,
    connection: second.connection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  view.render(firstInput);
  expect(optionIds(view.current)).toEqual(["main", "first-branch"]);

  const queryKey = checkoutBranchSuggestionsQueryKey(baseInput.normalizedServerId, cwd);
  await queryClient.refetchQueries({ queryKey, exact: true });
  expect(second.suggestionCalls).toEqual([]);
  await vi.waitFor(() => expect(optionIds(view.current)).toEqual(["main", "first-refreshed"]));
});

it("keeps a stash recoverable if the chosen branch disappears after confirmation", async () => {
  const cwd = "/repo-a";
  const fixture = createBranchSwitcherFixture({
    uncommittedByCwd: { [cwd]: true },
    retryFailure: true,
  });
  const recorder = createToastRecorder();
  const view = renderSwitcher(
    { ...baseInput, connection: fixture.connection, workspaceDirectory: cwd },
    recorder.toast,
  );
  view.current.handleBranchSelect("feature");
  await answerConfirm(false);
  expect(fixture.stashes.size).toBe(0);
  view.current.handleBranchSelect("feature");
  await answerConfirm(true);
  await vi.waitFor(() => expect(recorder.errors[0]).toMatch(/stash/i));
  expect(recorder.errors[0]).toContain("Branch disappeared");
  expect(fixture.stashes.get(cwd)).toEqual([{ branch: "main", message: "byspace stash" }]);
});

it("ignores stash confirmation after the workspace changes", async () => {
  const fixture = createBranchSwitcherFixture({ uncommittedByCwd: { "/repo-a": true } });
  const input = { ...baseInput, connection: fixture.connection, workspaceDirectory: "/repo-a" };
  const view = renderSwitcher(input);
  view.current.handleBranchSelect("feature");
  await vi.waitFor(() => expect(getPendingConfirmDialog()).not.toBeNull());
  view.render({ ...input, workspaceDirectory: "/repo-b" });
  await act(async () => {
    await answerConfirm(true);
  });
  expect(fixture.calls).toEqual([{ op: "switchBranch", cwd: "/repo-a", branch: "feature" }]);
});
