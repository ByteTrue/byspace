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

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function createBranchConnection(
  branches: (cwd: string, call: number) => string[],
): BranchSwitcherConnection & { calls: string[] } {
  const calls: string[] = [];
  return {
    calls,
    getBranchSuggestions: async ({ cwd }) => {
      calls.push(cwd);
      return branchPayload(branches(cwd, calls.length));
    },
    stashList: async (cwd) => ({ cwd, entries: [], error: null, requestId: "stash-list" }),
    stashSave: async (cwd) => ({ cwd, success: true, error: null, requestId: "stash-save" }),
    stashPop: async (cwd) => ({ cwd, success: true, error: null, requestId: "stash-pop" }),
    checkoutSwitchBranch: async (cwd, branch) => ({
      cwd,
      success: true,
      branch,
      error: null,
      requestId: "branch-switch",
    }),
  };
}

function connectionWithSuggestions(
  getBranchSuggestions: BranchSwitcherConnection["getBranchSuggestions"],
): BranchSwitcherConnection {
  return {
    getBranchSuggestions,
    stashList: async (cwd) => ({ cwd, entries: [], error: null, requestId: "stash-list" }),
    stashSave: async (cwd) => ({ cwd, success: true, error: null, requestId: "stash-save" }),
    stashPop: async (cwd) => ({ cwd, success: true, error: null, requestId: "stash-pop" }),
    checkoutSwitchBranch: async (cwd, branch) => ({
      cwd,
      success: true,
      branch,
      error: null,
      requestId: "branch-switch",
    }),
  };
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

interface StashFixture {
  currentBranchByCwd?: Record<string, string>;
  uncommittedByCwd?: Record<string, boolean>;
  stashesByCwd?: Record<string, Array<{ branch: string | null; message?: string }>>;
}

function createStashConnection(fixture: StashFixture) {
  const calls: Array<{
    op: "suggestions" | "stashList" | "stashSave" | "stashPop" | "switchBranch";
    cwd: string;
    branch?: string | null;
    index?: number;
    byspaceOnly?: boolean;
  }> = [];
  const currentBranch = new Map(Object.entries(fixture.currentBranchByCwd ?? {}));
  const uncommitted = new Map(Object.entries(fixture.uncommittedByCwd ?? {}));
  const stashes = new Map<string, Array<{ branch: string | null; message: string }>>();
  for (const [cwd, entries] of Object.entries(fixture.stashesByCwd ?? {})) {
    stashes.set(
      cwd,
      entries.map((entry) => ({ branch: entry.branch, message: entry.message ?? "byspace stash" })),
    );
  }
  const connection: BranchSwitcherConnection = {
    getBranchSuggestions: async ({ cwd }) => {
      calls.push({ op: "suggestions", cwd });
      return branchPayload([]);
    },
    stashList: async (cwd, options) => {
      calls.push({ op: "stashList", cwd, byspaceOnly: options?.byspaceOnly });
      const entries = (stashes.get(cwd) ?? []).map((entry, index) => ({
        index,
        message: entry.message,
        branch: entry.branch,
        isBySpace: true,
      }));
      return { cwd, entries, error: null, requestId: "stash-list" };
    },
    stashSave: async (cwd, options) => {
      calls.push({ op: "stashSave", cwd, branch: options?.branch });
      const entries = stashes.get(cwd) ?? [];
      entries.unshift({ branch: options?.branch ?? null, message: "byspace stash" });
      stashes.set(cwd, entries);
      uncommitted.set(cwd, false);
      return { cwd, success: true, error: null, requestId: "stash-save" };
    },
    stashPop: async (cwd, stashIndex) => {
      calls.push({ op: "stashPop", cwd, index: stashIndex });
      stashes.get(cwd)?.splice(stashIndex, 1);
      return { cwd, success: true, error: null, requestId: "stash-pop" };
    },
    checkoutSwitchBranch: async (cwd, branch) => {
      calls.push({ op: "switchBranch", cwd, branch });
      if (uncommitted.get(cwd)) {
        return {
          cwd,
          success: false,
          branch,
          error: { code: "UNKNOWN", message: "Cannot switch with uncommitted changes" },
          requestId: "branch-switch",
        };
      }
      currentBranch.set(cwd, branch);
      return { cwd, success: true, branch, error: null, requestId: "branch-switch" };
    },
  };
  return { connection, calls, stashes };
}

async function answerConfirm(confirmed: boolean) {
  await vi.waitFor(() => expect(getPendingConfirmDialog()).not.toBeNull());
  const pending = getPendingConfirmDialog()!;
  pending.settle(confirmed);
  return pending.input;
}

interface HarnessInput {
  connection: BranchSwitcherConnection | null;
  normalizedServerId: string;
  workspaceDirectory: string | null;
  currentBranchName: string | null;
  isGitCheckout: boolean;
  isConnected: boolean;
  connectionEpoch: number;
  toast: ToastApi;
  queryClient: QueryClient;
}

function Harness({
  input,
  capture,
}: {
  input: HarnessInput;
  capture: (result: ReturnType<typeof useBranchSwitcher>) => void;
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
  getPendingConfirmDialog()?.settle(false);
  if (root) {
    flushSync(() => root!.unmount());
    root = undefined;
  }
  queryClient.clear();
  document.body.replaceChildren();
});

function renderSwitcher(
  input: Omit<HarnessInput, "toast" | "queryClient">,
  toastOverride: ToastApi = toast,
) {
  let result!: ReturnType<typeof useBranchSwitcher>;
  const container = document.createElement("div");
  document.body.append(container);
  root ??= createRoot(container);
  const render = (nextInput: Omit<HarnessInput, "toast" | "queryClient">) => {
    flushSync(() => {
      root!.render(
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

const baseInput = {
  normalizedServerId: "server-1",
  currentBranchName: "main",
  isGitCheckout: true,
  isConnected: true,
  connectionEpoch: 1,
};

it("shares branch suggestions for the same directory across workspaces and separates servers and directories", async () => {
  const connection = createBranchConnection((cwd) =>
    cwd === "/repo-a" ? ["repo-a-main", "repo-a-next"] : ["repo-b-main"],
  );
  const serverTwoConnection = createBranchConnection(() => ["server-2-main"]);
  const view = renderSwitcher({
    ...baseInput,
    connection,
    workspaceDirectory: "/repo-a",
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(connection.calls).toEqual(["/repo-a"]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual([
      "repo-a-main",
      "repo-a-next",
    ]),
  );

  // A second workspace view on the same server and directory reuses the directory-backed cache.
  view.render({
    ...baseInput,
    connection,
    workspaceDirectory: "/repo-a",
  });
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(connection.calls).toEqual(["/repo-a"]);
  expect(view.current.branchOptions.map((option) => option.id)).toEqual([
    "repo-a-main",
    "repo-a-next",
  ]);

  // The same server pointing at a different directory must not reuse the old cache.
  view.render({
    ...baseInput,
    connection,
    workspaceDirectory: "/repo-b",
  });
  await vi.waitFor(() => expect(connection.calls).toEqual(["/repo-a", "/repo-b"]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["repo-b-main"]),
  );

  // The same directory on another server stays isolated.
  view.render({
    ...baseInput,
    connection: serverTwoConnection,
    normalizedServerId: "server-2",
    workspaceDirectory: "/repo-a",
  });
  await vi.waitFor(() => expect(serverTwoConnection.calls).toEqual(["/repo-a"]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["server-2-main"]),
  );
  expect(connection.calls).toEqual(["/repo-a", "/repo-b"]);
});

it("hides old-epoch branch suggestions on same-path reconnect and accepts only the refreshed epoch", async () => {
  const serverId = baseInput.normalizedServerId;
  const cwd = "/repo-a";
  const oldConnectionCalls: string[] = [];
  const oldResponse = deferred<BranchPayload>();
  const oldConnection: BranchSwitcherConnection = {
    getBranchSuggestions: async ({ cwd: requestedCwd }) => {
      oldConnectionCalls.push(requestedCwd);
      if (oldConnectionCalls.length === 1) return branchPayload(["main", "epoch-1"]);
      return oldResponse.promise;
    },
    stashList: async (requestedCwd) => ({
      cwd: requestedCwd,
      entries: [],
      error: null,
      requestId: "stash-list",
    }),
    stashSave: async (requestedCwd) => ({
      cwd: requestedCwd,
      success: true,
      error: null,
      requestId: "stash-save",
    }),
    stashPop: async (requestedCwd) => ({
      cwd: requestedCwd,
      success: true,
      error: null,
      requestId: "stash-pop",
    }),
    checkoutSwitchBranch: async (requestedCwd, branch) => ({
      cwd: requestedCwd,
      success: true,
      branch,
      error: null,
      requestId: "branch-switch",
    }),
  };
  const freshConnectionCalls: string[] = [];
  const freshResponse = deferred<BranchPayload>();
  const freshConnection: BranchSwitcherConnection = {
    ...oldConnection,
    getBranchSuggestions: async ({ cwd: requestedCwd }) => {
      freshConnectionCalls.push(requestedCwd);
      return freshResponse.promise;
    },
  };
  const view = renderSwitcher({
    ...baseInput,
    connection: oldConnection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(oldConnectionCalls).toEqual([cwd]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["main", "epoch-1"]),
  );
  expect(
    queryClient
      .getQueryCache()
      .getAll()
      .map((query) => query.queryKey),
  ).toEqual([checkoutBranchSuggestionsQueryKey(serverId, cwd)]);

  // Host runtime marks directory-backed caches stale before the new connection epoch renders.
  void invalidateCheckoutGitQueriesForServer(queryClient, serverId);
  await vi.waitFor(() => expect(oldConnectionCalls).toEqual([cwd, cwd]));
  view.render({
    ...baseInput,
    connection: freshConnection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshConnectionCalls).toEqual([cwd]));
  expect(view.current.branchOptions).toEqual([]);

  // A late reply from the old connection epoch must not repopulate options.
  oldResponse.resolve(branchPayload(["main", "stale-epoch-1"]));
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(view.current.branchOptions).toEqual([]);

  freshResponse.resolve(branchPayload(["main", "epoch-2"]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["main", "epoch-2"]),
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
  const connectionA = createBranchConnection((_cwd, call) =>
    call === 1 ? ["main", "a-epoch-1"] : ["main", "a-epoch-2"],
  );
  const connectionB = createBranchConnection(() => ["main", "b-epoch-2"]);
  const view = renderSwitcher({
    ...baseInput,
    connection: connectionA,
    normalizedServerId: serverA,
    workspaceDirectory: cwd,
    connectionEpoch: 1,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(connectionA.calls).toEqual([cwd]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["main", "a-epoch-1"]),
  );

  // The other host's request at epoch 2 must not suppress host A's refresh when
  // host A returns at the same epoch number with its older epoch-1 cache still fresh.
  view.render({
    ...baseInput,
    connection: connectionB,
    normalizedServerId: serverB,
    workspaceDirectory: cwd,
    connectionEpoch: 2,
  });
  await vi.waitFor(() => expect(connectionB.calls).toEqual([cwd]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["main", "b-epoch-2"]),
  );

  view.render({
    ...baseInput,
    connection: connectionA,
    normalizedServerId: serverA,
    workspaceDirectory: cwd,
    connectionEpoch: 2,
  });
  await vi.waitFor(() => expect(connectionA.calls).toEqual([cwd, cwd]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["main", "a-epoch-2"]),
  );
});

it("replaces an in-flight initial fetch when the connection epoch changes", async () => {
  const cwd = "/repo-a";
  const oldCalls: string[] = [];
  const oldResponse = deferred<BranchPayload>();
  const oldConnection = connectionWithSuggestions(({ cwd: requestedCwd }) => {
    oldCalls.push(requestedCwd);
    return oldResponse.promise;
  });
  const freshCalls: string[] = [];
  const freshResponse = deferred<BranchPayload>();
  const freshConnection = connectionWithSuggestions(({ cwd: requestedCwd }) => {
    freshCalls.push(requestedCwd);
    return freshResponse.promise;
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldConnection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(oldCalls).toEqual([cwd]));

  // With no cached data TanStack dedupes a same-key fetch onto the old promise.
  // The epoch change must cancel that request and issue the new-epoch request now.
  view.render({
    ...baseInput,
    connection: freshConnection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshCalls).toEqual([cwd]));

  oldResponse.resolve(branchPayload(["main", "stale-epoch-1"]));
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(view.current.branchOptions).toEqual([]);

  freshResponse.resolve(branchPayload(["main", "epoch-2"]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["main", "epoch-2"]),
  );
});

it("keeps the refreshed epoch when a superseded initial request rejects late", async () => {
  const cwd = "/repo-a";
  const oldCalls: string[] = [];
  const oldResponse = deferred<BranchPayload>();
  const oldConnection = connectionWithSuggestions(({ cwd: requestedCwd }) => {
    oldCalls.push(requestedCwd);
    return oldResponse.promise;
  });
  const freshCalls: string[] = [];
  const freshResponse = deferred<BranchPayload>();
  const freshConnection = connectionWithSuggestions(({ cwd: requestedCwd }) => {
    freshCalls.push(requestedCwd);
    return freshResponse.promise;
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: oldConnection,
    workspaceDirectory: cwd,
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(oldCalls).toEqual([cwd]));

  view.render({
    ...baseInput,
    connection: freshConnection,
    connectionEpoch: 2,
    workspaceDirectory: cwd,
  });
  await vi.waitFor(() => expect(freshCalls).toEqual([cwd]));

  oldResponse.reject(new Error("old connection closed"));
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(view.current.branchOptions).toEqual([]);
  expect(freshCalls).toEqual([cwd]);

  freshResponse.resolve(branchPayload(["main", "epoch-2"]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["main", "epoch-2"]),
  );
});

it("does not loop retries after the current connection request fails", async () => {
  let calls = 0;
  const connection = connectionWithSuggestions(async ({ cwd }) => {
    calls += 1;
    return { ...branchPayload([]), cwd, error: "suggestions unavailable" };
  });
  const view = renderSwitcher({
    ...baseInput,
    connection,
    workspaceDirectory: "/repo-a",
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(calls).toBe(1));
  await new Promise((resolve) => setTimeout(resolve, 40));
  expect(calls).toBe(1);
  expect(view.current.branchOptions).toEqual([]);

  flushSync(() => view.current.setIsOpen(false));
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(calls).toBe(2));
});

it("writes a stash with the active directory and restores it on the next switch to its branch", async () => {
  const serverId = baseInput.normalizedServerId;
  const currentCwd = "/repo-a";
  const otherCwd = "/repo-b";
  const otherServer = "server-2";
  const { connection, calls } = createStashConnection({
    currentBranchByCwd: { [currentCwd]: "main" },
    uncommittedByCwd: { [currentCwd]: true },
  });
  const recorder = createToastRecorder();
  queryClient.setQueryData(checkoutStatusQueryKey(serverId, currentCwd), { isGit: true });
  queryClient.setQueryData(checkoutStatusQueryKey(serverId, otherCwd), { isGit: true });
  queryClient.setQueryData(checkoutStatusQueryKey(otherServer, currentCwd), { isGit: true });

  const view = renderSwitcher(
    {
      ...baseInput,
      connection,
      workspaceDirectory: currentCwd,
    },
    recorder.toast,
  );

  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(calls.filter(({ op }) => op === "suggestions")).toHaveLength(1));

  view.current.handleBranchSelect("feature");
  expect((await answerConfirm(true)).title).toBe("Uncommitted changes");
  await vi.waitFor(() =>
    expect(calls.map(({ op, cwd, branch }) => ({ op, cwd, branch }))).toEqual([
      { op: "suggestions", cwd: currentCwd, branch: undefined },
      { op: "switchBranch", cwd: currentCwd, branch: "feature" },
      { op: "stashSave", cwd: currentCwd, branch: "main" },
      // Writing the stash refreshes the real branch-suggestions query for its directory.
      { op: "suggestions", cwd: currentCwd, branch: undefined },
      { op: "switchBranch", cwd: currentCwd, branch: "feature" },
      { op: "suggestions", cwd: currentCwd, branch: undefined },
    ]),
  );

  expect(
    queryClient.getQueryState(checkoutStatusQueryKey(serverId, currentCwd))?.isInvalidated,
  ).toBe(true);
  expect(queryClient.getQueryState(checkoutStatusQueryKey(serverId, otherCwd))?.isInvalidated).toBe(
    false,
  );
  expect(
    queryClient.getQueryState(checkoutStatusQueryKey(otherServer, currentCwd))?.isInvalidated,
  ).toBe(false);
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
    connection,
    workspaceDirectory: currentCwd,
    currentBranchName: "feature",
  });
  view.current.handleBranchSelect("main");
  await vi.waitFor(() => expect(calls.filter(({ op }) => op === "stashList")).toHaveLength(1));
  expect((await answerConfirm(true)).title).toBe("Restore stashed changes?");
  await vi.waitFor(() => expect(calls.filter(({ op }) => op === "stashPop")).toHaveLength(1));
  expect(recorder.shown).toEqual(["Stashed changes restored"]);

  expect(
    calls.map(({ op, cwd, branch, index, byspaceOnly }) => ({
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
  const first = createStashConnection({
    currentBranchByCwd: { [stashedCwd]: "main", [unstashedCwd]: "main" },
    stashesByCwd: { [stashedCwd]: [{ branch: "feature" }] },
  });
  const second = createStashConnection({
    currentBranchByCwd: { [stashedCwd]: "main" },
  });
  const view = renderSwitcher({
    ...baseInput,
    connection: first.connection,
    workspaceDirectory: unstashedCwd,
  });

  view.current.handleBranchSelect("feature");
  await vi.waitFor(() =>
    expect(first.calls.map(({ op, cwd }) => ({ op, cwd }))).toEqual([
      { op: "switchBranch", cwd: unstashedCwd },
      { op: "stashList", cwd: unstashedCwd },
    ]),
  );
  await new Promise((resolve) => setTimeout(resolve, 20));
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
  view.current.handleBranchSelect("feature");
  await vi.waitFor(() =>
    expect(second.calls.map(({ op, cwd }) => ({ op, cwd }))).toEqual([
      { op: "switchBranch", cwd: stashedCwd },
      { op: "stashList", cwd: stashedCwd },
    ]),
  );
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(getPendingConfirmDialog()).toBeNull();
  expect(second.calls.some(({ op }) => op === "stashPop")).toBe(false);
});
