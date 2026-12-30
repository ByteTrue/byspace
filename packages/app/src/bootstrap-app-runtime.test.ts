import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { createAppRuntime } from "./bootstrap-app-runtime";
import { buildDraftStoreKey } from "./stores/draft-keys";
import { useDraftStore } from "./stores/draft-store";
import { useWorkspaceLayoutStore } from "./stores/workspace-layout-store";
import { buildWorkspaceTabPersistenceKey } from "./workspace-tabs/model";
import { sweepOrphanedWorkspaceDrafts } from "./workspace-tabs/sweep-orphaned-drafts";
import { clearAsyncStorageStub } from "../test-stubs/async-storage";

const SERVER_ID = "srv-bootstrap-test";
const WORKSPACE_ID = "ws-bootstrap-test";

beforeEach(() => {
  clearAsyncStorageStub();
  useDraftStore.setState({ drafts: {} });
  useWorkspaceLayoutStore.setState({ layoutByWorkspace: {} });
});

afterEach(() => {
  clearAsyncStorageStub();
  useDraftStore.setState({ drafts: {} });
  useWorkspaceLayoutStore.setState({ layoutByWorkspace: {} });
});

it("discards only orphaned drafts, and hydrates workspace selection idempotently", async () => {
  const workspaceKey = buildWorkspaceTabPersistenceKey({
    serverId: SERVER_ID,
    workspaceId: WORKSPACE_ID,
  });
  if (!workspaceKey) {
    throw new Error("Expected workspace persistence key");
  }
  useWorkspaceLayoutStore.getState().openTab({
    workspaceKey,
    target: { kind: "draft", draftId: "open-1" },
    intent: "new",
    asTab: true,
  });

  const openDraftKey = buildDraftStoreKey({
    serverId: SERVER_ID,
    agentId: "",
    draftId: "open-1",
  });
  const orphanDraftKey = buildDraftStoreKey({
    serverId: SERVER_ID,
    agentId: "",
    draftId: "orphan-1",
  });
  useDraftStore.setState({
    drafts: {
      [openDraftKey]: {
        input: { text: "keep me", attachments: [] },
        lifecycle: "active",
        updatedAt: 100,
        version: 1,
      },
      [orphanDraftKey]: {
        input: { text: "drop me", attachments: [] },
        lifecycle: "active",
        updatedAt: 100,
        version: 1,
      },
    },
  });

  let hydrateCalls = 0;
  let prefetchCalls = 0;
  let prefetchDisposals = 0;
  let hostBootstrapCalls = 0;
  const events: string[] = [];
  const runtime = createAppRuntime({
    prefetchStartupStorage: () => {
      prefetchCalls += 1;
      events.push("prefetch");
      return () => {
        prefetchDisposals += 1;
      };
    },
    startHostRuntimeBootstrap: async () => {
      hostBootstrapCalls += 1;
      events.push("host-bootstrap");
    },
    sweepOrphanedWorkspaceDrafts,
    hydrateLastWorkspaceSelection: async () => {
      hydrateCalls += 1;
      events.push("hydrate-workspace");
    },
  });

  const stop = runtime.start();
  let restartedStop: (() => void) | null = null;
  try {
    // Repeat start while active must not re-run startup services.
    runtime.start();
    expect(prefetchCalls).toBe(1);
    expect(hostBootstrapCalls).toBe(1);
    expect(hydrateCalls).toBe(1);
    expect(events[0]).toBe("prefetch");

    await vi.waitFor(() => {
      expect(prefetchDisposals).toBe(1);
      expect(useDraftStore.getState().drafts[orphanDraftKey]).toMatchObject({
        lifecycle: "abandoned",
        input: { text: "", attachments: [] },
      });
    });
    expect(useDraftStore.getState().drafts[openDraftKey]).toMatchObject({
      lifecycle: "active",
      input: { text: "keep me", attachments: [] },
    });

    // Stopping twice invokes the underlying disposer exactly once.
    stop();
    stop();

    restartedStop = runtime.start();
    expect(prefetchCalls).toBe(2);
    expect(hostBootstrapCalls).toBe(2);
    expect(hydrateCalls).toBe(2);

    // Calling the stale handle while the restarted runtime is active must not tear it down.
    stop();
    runtime.start();
    expect(hydrateCalls).toBe(2);

    restartedStop();
    restartedStop();
  } finally {
    stop();
    restartedStop?.();
  }
});
