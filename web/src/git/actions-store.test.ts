import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DaemonConnection, type WorkspaceGitClient } from "@/daemon/daemon-connection";
import { queryClient as appQueryClient } from "@/data/query-client";
import { checkoutPrStatusQueryKey } from "@/git/query-keys";
import { useSessionStore } from "@/stores/session-store";
import {
  __resetCheckoutGitActionsStoreForTests,
  useCheckoutGitActionsStore,
} from "@/git/actions-store";

class FakeWorkspaceGitConnection extends DaemonConnection {
  constructor(private readonly workspaceGitOverrides: Partial<WorkspaceGitClient>) {
    super({ url: "ws://127.0.0.1:1", connectionId: "actions-store-test" });
  }

  override get workspaceGit(): WorkspaceGitClient {
    return { ...super.workspaceGit, ...this.workspaceGitOverrides };
  }
}

function checkoutResult(
  cwd: string,
  input: { error?: { message: string } } = {},
): {
  cwd: string;
  success: boolean;
  error: {
    code: "MERGE_CONFLICT" | "NOT_ALLOWED" | "NOT_GIT_REPO" | "UNKNOWN";
    message: string;
  } | null;
  requestId: string;
} {
  return {
    cwd,
    success: input.error === undefined,
    error: input.error ? { code: "UNKNOWN", ...input.error } : null,
    requestId: "checkout-action-test",
  };
}

function createDeferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe("checkout-git-actions-store", () => {
  const serverId = "server-1";
  const cwd = "/tmp/repo/worktrees/feature";

  beforeEach(() => {
    vi.useFakeTimers();
    __resetCheckoutGitActionsStoreForTests();
    appQueryClient.clear();
    useSessionStore.setState((state) => ({ ...state, sessions: {} }));
  });

  afterEach(() => {
    vi.useRealTimers();
    __resetCheckoutGitActionsStoreForTests();
    appQueryClient.clear();
    useSessionStore.setState((state) => ({ ...state, sessions: {} }));
  });

  it("sends the selected base to Create PR", async () => {
    const checkoutPrCreate = vi.fn<WorkspaceGitClient["checkoutPrCreate"]>();
    checkoutPrCreate.mockResolvedValue({
      cwd,
      url: "https://github.com/example/repo/pull/12",
      number: 12,
      requestId: "create-pr",
      error: null,
    });
    const connection = new FakeWorkspaceGitConnection({ checkoutPrCreate });
    useSessionStore.getState().initializeSession(serverId, connection);
    const request = {
      serverId,
      cwd,
      baseRef: "refs/remotes/origin/release/next",
    };
    await useCheckoutGitActionsStore.getState().createPr(request);
    expect(checkoutPrCreate).toHaveBeenCalledWith(cwd, {
      baseRef: request.baseRef,
    });
  });

  it.each([
    { method: "mergeBranch", rpc: "checkoutMerge", actionId: "merge-branch" },
    { method: "mergeFromBase", rpc: "checkoutMergeFromBase", actionId: "merge-from-base" },
  ] as const)(
    "uses $rpc for $method and requires confirmed success",
    async ({ method, rpc, actionId }) => {
      const reply = vi.fn<WorkspaceGitClient[typeof rpc]>();
      const connection = new FakeWorkspaceGitConnection({ [rpc]: reply });
      useSessionStore.getState().initializeSession(serverId, connection);
      const store = useCheckoutGitActionsStore.getState();
      const baseRef = "origin/main";
      reply.mockResolvedValueOnce({ ...checkoutResult(cwd), success: false });
      await expect(store[method]({ serverId, cwd, baseRef })).rejects.toThrow();
      expect(store.getStatus({ serverId, cwd, actionId })).toBe("idle");
      reply.mockResolvedValueOnce(checkoutResult(cwd));
      await store[method]({ serverId, cwd, baseRef });
      expect(reply).toHaveBeenLastCalledWith(
        cwd,
        expect.objectContaining({ baseRef, requireCleanTarget: true }),
      );
      expect(store.getStatus({ serverId, cwd, actionId })).toBe("success");
    },
  );

  it("shares pending state per checkout and de-dupes in-flight calls", async () => {
    const deferred = createDeferred<Awaited<ReturnType<WorkspaceGitClient["checkoutCommit"]>>>();
    const connection = new FakeWorkspaceGitConnection({
      checkoutCommit: vi.fn(() => deferred.promise),
    });
    useSessionStore.getState().initializeSession(serverId, connection);

    const store = useCheckoutGitActionsStore.getState();

    const first = store.commit({ serverId, cwd });
    const second = store.commit({ serverId, cwd });

    expect(store.getStatus({ serverId, cwd, actionId: "commit" })).toBe("pending");

    deferred.resolve(checkoutResult(cwd));
    await Promise.all([first, second]);

    expect(store.getStatus({ serverId, cwd, actionId: "commit" })).toBe("success");

    vi.advanceTimersByTime(1000);
    expect(store.getStatus({ serverId, cwd, actionId: "commit" })).toBe("idle");
  });

  it("runs pull then push sequentially for pull-and-push", async () => {
    const order: string[] = [];
    const connection = new FakeWorkspaceGitConnection({
      checkoutPull: vi.fn(async () => {
        order.push("pull");
        return checkoutResult(cwd);
      }),
      checkoutPush: vi.fn(async () => {
        order.push("push");
        return checkoutResult(cwd);
      }),
    });
    useSessionStore.getState().initializeSession(serverId, connection);

    await useCheckoutGitActionsStore.getState().pullAndPush({ serverId, cwd });

    expect(order).toEqual(["pull", "push"]);
    expect(
      useCheckoutGitActionsStore.getState().getStatus({ serverId, cwd, actionId: "pull-and-push" }),
    ).toBe("success");
  });

  it("does not push when pull fails for pull-and-push", async () => {
    const connection = new FakeWorkspaceGitConnection({
      checkoutPull: vi.fn(async () => checkoutResult(cwd, { error: { message: "pull conflict" } })),
      checkoutPush: vi.fn(async () => checkoutResult(cwd)),
    });
    useSessionStore.getState().initializeSession(serverId, connection);

    await expect(
      useCheckoutGitActionsStore.getState().pullAndPush({ serverId, cwd }),
    ).rejects.toThrow("pull conflict");
    expect(
      useCheckoutGitActionsStore.getState().getStatus({ serverId, cwd, actionId: "pull-and-push" }),
    ).toBe("idle");
  });

  it("surfaces push errors from pull-and-push after a successful pull", async () => {
    const connection = new FakeWorkspaceGitConnection({
      checkoutPull: vi.fn(async () => checkoutResult(cwd)),
      checkoutPush: vi.fn(async () => checkoutResult(cwd, { error: { message: "push rejected" } })),
    });
    useSessionStore.getState().initializeSession(serverId, connection);

    await expect(
      useCheckoutGitActionsStore.getState().pullAndPush({ serverId, cwd }),
    ).rejects.toThrow("push rejected");
    expect(
      useCheckoutGitActionsStore.getState().getStatus({ serverId, cwd, actionId: "pull-and-push" }),
    ).toBe("idle");
  });

  it("refreshes git and GitHub state and reports success", async () => {
    const checkoutRefresh = vi.fn<WorkspaceGitClient["checkoutRefresh"]>(async () =>
      checkoutResult(cwd),
    );
    const connection = new FakeWorkspaceGitConnection({ checkoutRefresh });
    useSessionStore.getState().initializeSession(serverId, connection);

    await useCheckoutGitActionsStore.getState().refresh({ serverId, cwd });

    expect(checkoutRefresh).toHaveBeenCalledWith(cwd);
    expect(
      useCheckoutGitActionsStore.getState().getStatus({ serverId, cwd, actionId: "refresh" }),
    ).toBe("success");
  });

  it("surfaces a refresh error and returns to idle", async () => {
    const connection = new FakeWorkspaceGitConnection({
      checkoutRefresh: vi.fn(async () =>
        checkoutResult(cwd, { error: { message: "not a git repository" } }),
      ),
    });
    useSessionStore.getState().initializeSession(serverId, connection);

    await expect(useCheckoutGitActionsStore.getState().refresh({ serverId, cwd })).rejects.toThrow(
      "not a git repository",
    );
    expect(
      useCheckoutGitActionsStore.getState().getStatus({ serverId, cwd, actionId: "refresh" }),
    ).toBe("idle");
  });

  it("discards selected paths through the shared checkout action workflow", async () => {
    const checkoutDiscardChanges = vi.fn<WorkspaceGitClient["checkoutDiscardChanges"]>(async () =>
      checkoutResult(cwd),
    );
    const connection = new FakeWorkspaceGitConnection({ checkoutDiscardChanges });
    useSessionStore.getState().initializeSession(serverId, connection);

    await useCheckoutGitActionsStore
      .getState()
      .discardChanges({ serverId, cwd, paths: ["renamed.ts", "original.ts"] });

    expect(checkoutDiscardChanges).toHaveBeenCalledWith(cwd, {
      paths: ["renamed.ts", "original.ts"],
    });
    expect(
      useCheckoutGitActionsStore
        .getState()
        .getStatus({ serverId, cwd, actionId: "discard-changes" }),
    ).toBe("success");
  });

  it("refreshes checkout state when an auto-merge response is lost", async () => {
    const connection = new FakeWorkspaceGitConnection({
      checkoutForgeSetAutoMerge: async () => {
        throw new Error("lost response");
      },
    });
    useSessionStore.getState().initializeSession(serverId, connection);
    const status = checkoutPrStatusQueryKey(serverId, cwd);
    appQueryClient.setQueryData(status, { mergeWhenPipelineSucceeds: true });
    await expect(
      useCheckoutGitActionsStore.getState().disablePrAutoMerge({ serverId, cwd }),
    ).rejects.toThrow("lost response");
    expect(appQueryClient.getQueryState(status)?.isInvalidated).toBe(true);
  });

  // The daemon ships with the app, so auto-merge is one unconditional forge RPC. The legacy GitHub
  // RPC and the feature-flag gate were removed with the version-drift compat layer.
  for (const method of ["squash", "merge"] as const) {
    it(`enables PR auto-merge with the ${method} method`, async () => {
      const setAutoMerge = vi.fn<WorkspaceGitClient["checkoutForgeSetAutoMerge"]>(
        async (directory, input) => ({
          cwd: directory,
          enabled: input.enabled,
          success: true,
          error: null,
          requestId: "auto-merge-test",
        }),
      );
      const connection = new FakeWorkspaceGitConnection({
        checkoutForgeSetAutoMerge: setAutoMerge,
      });
      useSessionStore.getState().initializeSession(serverId, connection);
      useSessionStore.getState().updateSessionServerInfo(serverId, {
        serverId,
        hostname: null,
        version: null,
        features: {},
      });

      await useCheckoutGitActionsStore.getState().enablePrAutoMerge({ serverId, cwd, method });

      expect(setAutoMerge).toHaveBeenCalledWith(cwd, { enabled: true, method });
      expect(
        useCheckoutGitActionsStore
          .getState()
          .getStatus({ serverId, cwd, actionId: `enable-pr-auto-merge-${method}` }),
      ).toBe("success");
    });
  }

  it("disables PR auto-merge through the forge RPC", async () => {
    const setAutoMerge = vi.fn<WorkspaceGitClient["checkoutForgeSetAutoMerge"]>(
      async (directory) => ({
        cwd: directory,
        enabled: false,
        success: true,
        error: null,
        requestId: "auto-merge-test",
      }),
    );
    const connection = new FakeWorkspaceGitConnection({
      checkoutForgeSetAutoMerge: setAutoMerge,
    });
    useSessionStore.getState().initializeSession(serverId, connection);
    useSessionStore.getState().updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: null,
      features: {},
    });

    await useCheckoutGitActionsStore.getState().disablePrAutoMerge({ serverId, cwd });

    expect(setAutoMerge).toHaveBeenCalledWith(cwd, { enabled: false });
    expect(
      useCheckoutGitActionsStore
        .getState()
        .getStatus({ serverId, cwd, actionId: "disable-pr-auto-merge" }),
    ).toBe("success");
  });
});
