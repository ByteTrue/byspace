import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { i18n } from "@/i18n/i18next";
import {
  checkoutBranchSuggestionsQueryKey,
  checkoutStatusQueryKey,
  checkoutStashListQueryKey,
  invalidateCheckoutGitQueriesForServer,
} from "@/git/query-keys";
import type { BranchSwitcherConnection } from "@/git/branch-switcher-operations";
import { useBranchSwitcher } from "@/git/use-branch-switcher";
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

const toast: ToastApi = {
  show: () => undefined,
  copied: () => undefined,
  error: () => undefined,
  dismiss: () => undefined,
  whenIdle: () => undefined,
};

interface HarnessInput {
  connection: BranchSwitcherConnection | null;
  normalizedServerId: string;
  normalizedWorkspaceId?: string;
  workspaceDirectory: string | null;
  currentBranchName: string | null;
  isGitCheckout: boolean;
  isConnected: boolean;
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
  if (root) {
    flushSync(() => root!.unmount());
    root = undefined;
  }
  queryClient.clear();
  document.body.replaceChildren();
});

function renderSwitcher(input: Omit<HarnessInput, "toast" | "queryClient">) {
  let result!: ReturnType<typeof useBranchSwitcher>;
  const container = document.createElement("div");
  document.body.append(container);
  root ??= createRoot(container);
  const fullInput: HarnessInput = { ...input, toast, queryClient };
  const render = (nextInput: HarnessInput) => {
    flushSync(() => {
      root!.render(
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <Harness
              input={nextInput}
              capture={(nextResult) => {
                result = nextResult;
              }}
            />
          </I18nextProvider>
        </QueryClientProvider>,
      );
    });
  };
  render(fullInput);
  return {
    get current() {
      return result;
    },
    render: (next: Omit<HarnessInput, "toast" | "queryClient">) =>
      render({ ...next, toast, queryClient }),
  };
}

const baseInput = {
  normalizedServerId: "server-1",
  currentBranchName: "main",
  isGitCheckout: true,
  isConnected: true,
};

it("shares branch suggestions for the same directory across workspaces and separates servers and directories", async () => {
  const connection = createBranchConnection((cwd) =>
    cwd === "/repo-a" ? ["repo-a-main", "repo-a-next"] : ["repo-b-main"],
  );
  const serverTwoConnection = createBranchConnection(() => ["server-2-main"]);
  const view = renderSwitcher({
    ...baseInput,
    connection,
    normalizedWorkspaceId: "workspace-a",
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

  // Another workspace on the same directory reuses the same directory-backed cache.
  view.render({
    ...baseInput,
    connection,
    normalizedWorkspaceId: "workspace-b",
    workspaceDirectory: "/repo-a",
  });
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(connection.calls).toEqual(["/repo-a"]);
  expect(view.current.branchOptions.map((option) => option.id)).toEqual([
    "repo-a-main",
    "repo-a-next",
  ]);

  // The same workspace id pointing at a different directory must not reuse the old cache.
  view.render({
    ...baseInput,
    connection,
    normalizedWorkspaceId: "workspace-a",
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
    normalizedWorkspaceId: "workspace-a",
    workspaceDirectory: "/repo-a",
  });
  await vi.waitFor(() => expect(serverTwoConnection.calls).toEqual(["/repo-a"]));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["server-2-main"]),
  );
  expect(connection.calls).toEqual(["/repo-a", "/repo-b"]);
});

it("refreshes branch suggestions on reconnect and invalidates stash state only for its directory", async () => {
  let calls = 0;
  const connection: BranchSwitcherConnection = {
    getBranchSuggestions: async () => {
      calls += 1;
      return branchPayload(calls === 1 ? ["main"] : ["main", "after-reconnect"]);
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
  const view = renderSwitcher({
    ...baseInput,
    connection,
    normalizedWorkspaceId: "workspace-a",
    workspaceDirectory: "/repo-a",
  });
  flushSync(() => view.current.setIsOpen(true));
  await vi.waitFor(() => expect(calls).toBe(1));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual(["main"]),
  );

  // Host runtime invalidates directory-backed checkout caches when the host comes back online.
  await invalidateCheckoutGitQueriesForServer(queryClient, "server-1");
  await vi.waitFor(() => expect(calls).toBe(2));
  await vi.waitFor(() =>
    expect(view.current.branchOptions.map((option) => option.id)).toEqual([
      "main",
      "after-reconnect",
    ]),
  );

  flushSync(() => view.current.setIsOpen(false));
  const otherCwd = "/repo-b";
  const otherServer = "server-2";
  queryClient.setQueryData(checkoutStashListQueryKey("server-1", "/repo-a"), { entries: [] });
  queryClient.setQueryData(checkoutStashListQueryKey("server-1", otherCwd), { entries: [] });
  queryClient.setQueryData(checkoutStashListQueryKey(otherServer, "/repo-a"), { entries: [] });
  queryClient.setQueryData(checkoutBranchSuggestionsQueryKey("server-1", "/repo-a"), {
    branches: [],
  });
  queryClient.setQueryData(checkoutBranchSuggestionsQueryKey("server-1", otherCwd), {
    branches: [],
  });
  queryClient.setQueryData(checkoutBranchSuggestionsQueryKey(otherServer, "/repo-a"), {
    branches: [],
  });
  queryClient.setQueryData(checkoutStatusQueryKey("server-1", "/repo-a"), { isGit: true });
  queryClient.setQueryData(checkoutStatusQueryKey("server-1", otherCwd), { isGit: true });
  queryClient.setQueryData(checkoutStatusQueryKey(otherServer, "/repo-a"), { isGit: true });

  await view.current.invalidateStashAndCheckout();

  expect(
    queryClient.getQueryState(checkoutStashListQueryKey("server-1", "/repo-a"))?.isInvalidated,
  ).toBe(true);
  expect(
    queryClient.getQueryState(checkoutStashListQueryKey("server-1", otherCwd))?.isInvalidated,
  ).toBe(false);
  expect(
    queryClient.getQueryState(checkoutStashListQueryKey(otherServer, "/repo-a"))?.isInvalidated,
  ).toBe(false);
  expect(
    queryClient.getQueryState(checkoutBranchSuggestionsQueryKey("server-1", "/repo-a"))
      ?.isInvalidated,
  ).toBe(true);
  expect(
    queryClient.getQueryState(checkoutBranchSuggestionsQueryKey("server-1", otherCwd))
      ?.isInvalidated,
  ).toBe(false);
  expect(
    queryClient.getQueryState(checkoutStatusQueryKey("server-1", "/repo-a"))?.isInvalidated,
  ).toBe(true);
  expect(
    queryClient.getQueryState(checkoutStatusQueryKey("server-1", otherCwd))?.isInvalidated,
  ).toBe(false);
  expect(
    queryClient.getQueryState(checkoutStatusQueryKey(otherServer, "/repo-a"))?.isInvalidated,
  ).toBe(false);
});
