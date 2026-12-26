import { seedSessionHosts } from "@/test/seed-session";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import type { DaemonConnection, WorkspaceGitClient } from "@/daemon/daemon-connection";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  clearWorkspaceArchivePending,
  isWorkspaceArchivePending,
} from "@/contexts/session-workspace-upserts";
import { useSessionStore, type WorkspaceDescriptor } from "@/stores/session-store";
import {
  releaseWorkspaceArchive,
  beginOptimisticWorkspaceArchive,
  undoWorkspaceArchiveOptimistically,
  type WorkspaceArchiveTarget,
} from "@/workspace/workspace-archive";

import { workspaceArchiveUndo } from "./archive-undo";
import type { ToastApi, ToastShowOptions } from "@/widgets/toast-host";

const SERVER_ID = "workspace-archive-test";
const SECOND_SERVER_ID = "workspace-archive-test-2";

type ArchiveWorkspacePayload = Awaited<ReturnType<WorkspaceGitClient["archiveWorkspace"]>>;

function archivePayload(input: {
  workspaceId: string;
  error?: string | null;
  directoryLeftBehind?: { path: string; reason: string };
}): ArchiveWorkspacePayload {
  return {
    requestId: "request",
    workspaceId: input.workspaceId,
    archivedAt: null,
    error: input.error ?? null,
    requiresConfirmation: false,
    directoryLeftBehind: input.directoryLeftBehind ?? null,
  };
}

function workspace(input?: Partial<WorkspaceDescriptor>): WorkspaceDescriptor {
  return {
    id: "workspace-1",
    projectId: "project-1",
    projectDisplayName: "Project",
    projectRootPath: "/repo/project",
    workspaceDirectory: "/repo/project/workspace-1",
    projectKind: "git",
    workspaceKind: "worktree",
    name: "workspace-1",
    status: "done",
    archivingAt: null,
    statusEnteredAt: null,
    diffStat: null,
    scripts: [],
    ...input,
  };
}

function target(input?: Partial<WorkspaceArchiveTarget>): WorkspaceArchiveTarget {
  const base = workspace();
  return {
    serverId: SERVER_ID,
    workspaceId: base.id,
    ...input,
  };
}

function createConnection(
  archiveWorkspace: WorkspaceGitClient["archiveWorkspace"],
): Pick<WorkspaceGitClient, "archiveWorkspace"> {
  return { archiveWorkspace };
}

function deferred<T>(): {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (error: unknown) => void;
} {
  let resolve: (value: T) => void = () => {};
  let reject: (error: unknown) => void = () => {};
  const promise = new Promise<T>((promiseResolve, promiseReject) => {
    resolve = promiseResolve;
    reject = promiseReject;
  });
  return { promise, resolve, reject };
}

function storedWorkspaceOn(serverId: string, id: string): WorkspaceDescriptor | undefined {
  return useSessionStore.getState().sessions[serverId]?.workspaces.get(id);
}

function storedWorkspace(id: string): WorkspaceDescriptor | undefined {
  return storedWorkspaceOn(SERVER_ID, id);
}

beforeEach(() => {
  seedSessionHosts([SERVER_ID, SECOND_SERVER_ID]);
  useSessionStore.getState().initializeSession(SERVER_ID, {} as DaemonConnection);
});

afterEach(() => {
  seedSessionHosts([]);
  clearWorkspaceArchivePending({ serverId: SERVER_ID, workspaceId: "workspace-1" });
  clearWorkspaceArchivePending({ serverId: SERVER_ID, workspaceId: "workspace-2" });
  clearWorkspaceArchivePending({ serverId: SECOND_SERVER_ID, workspaceId: "workspace-1" });
  clearWorkspaceArchivePending({ serverId: SECOND_SERVER_ID, workspaceId: "workspace-2" });
  useSessionStore.setState((state) => ({ ...state, sessions: {} }));
});

async function archiveOne(input: Parameters<typeof beginOptimisticWorkspaceArchive>[0]) {
  const started = beginOptimisticWorkspaceArchive(input);
  try {
    return await started.done;
  } finally {
    releaseWorkspaceArchive(input.workspace, started.snapshot);
  }
}

describe("beginOptimisticWorkspaceArchive", () => {
  it("restores immediately on Undo and ignores the superseded archive result", async () => {
    const archived = workspace();
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [archived]);
    const archiveReply = deferred<ArchiveWorkspacePayload>();
    const undoReply = deferred<{ accepted: boolean; error: string | null }>();
    const connection = {
      archiveWorkspace: vi.fn(() => archiveReply.promise),
      undoWorkspaceArchive: vi.fn(() => undoReply.promise),
    };
    const started = beginOptimisticWorkspaceArchive({ connection, workspace: target() });
    expect(storedWorkspace(archived.id)).toBeUndefined();
    const undo = undoWorkspaceArchiveOptimistically({
      connection,
      workspace: target(),
      snapshot: started.snapshot,
    });
    expect(storedWorkspace(archived.id)).toEqual(archived);
    expect(connection.archiveWorkspace).toHaveBeenCalledWith(
      archived.id,
      started.snapshot.archiveRequestId,
      expect.anything(),
    );
    expect(connection.undoWorkspaceArchive).toHaveBeenCalledWith(
      archived.id,
      started.snapshot.archiveRequestId,
    );
    archiveReply.resolve(archivePayload({ workspaceId: archived.id, error: "old rejection" }));
    await expect(started.done).resolves.toEqual({ status: "canceled" });
    undoReply.resolve({ accepted: true, error: null });
    await undo;
    expect(storedWorkspace(archived.id)).toEqual(archived);
  });

  it("suppresses a failed old Undo after a newer archive owns the workspace", async () => {
    const archived = workspace();
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [archived]);
    const undoReply = deferred<{ accepted: boolean; error: string | null }>();
    const connection = {
      archiveWorkspace: async () => archivePayload({ workspaceId: archived.id }),
      undoWorkspaceArchive: () => undoReply.promise,
    };
    const first = beginOptimisticWorkspaceArchive({ connection, workspace: target() });
    await first.done;
    const undo = undoWorkspaceArchiveOptimistically({
      connection,
      workspace: target(),
      snapshot: first.snapshot,
    });
    const second = beginOptimisticWorkspaceArchive({ connection, workspace: target() });
    await second.done;
    undoReply.resolve({ accepted: false, error: "old Undo failed" });
    await expect(undo).resolves.toBeUndefined();
    expect(storedWorkspace(archived.id)).toBeUndefined();
  });

  it("restores a row when another client cancels the in-flight archive", async () => {
    const archived = workspace();
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [archived]);
    const connection = {
      archiveWorkspace: async () => ({
        ...archivePayload({ workspaceId: archived.id }),
        canceled: true,
      }),
    };
    const started = beginOptimisticWorkspaceArchive({ connection, workspace: target() });
    await expect(started.done).resolves.toEqual({ status: "canceled" });
    expect(storedWorkspace(archived.id)).toEqual(archived);
  });

  it("hides an optimistic Undo again if the daemon rejects it", async () => {
    const archived = workspace();
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [archived]);
    const connection = {
      archiveWorkspace: async () => archivePayload({ workspaceId: archived.id }),
      undoWorkspaceArchive: async () => ({ accepted: false, error: "Cannot restore" }),
    };
    const started = beginOptimisticWorkspaceArchive({ connection, workspace: target() });
    await started.done;
    await expect(
      undoWorkspaceArchiveOptimistically({
        connection,
        workspace: target(),
        snapshot: started.snapshot,
      }),
    ).rejects.toThrow("Cannot restore");
    expect(storedWorkspace(archived.id)).toBeUndefined();
  });

  it("hides the workspace and marks the archive pending while the daemon call runs", async () => {
    const archived = workspace();
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [archived]);
    const releaseArchive = deferred<ArchiveWorkspacePayload>();
    const connection = createConnection(vi.fn(async () => releaseArchive.promise));

    const archive = archiveOne({
      connection,
      workspace: target(),
    });

    expect(storedWorkspace(archived.id)).toBeUndefined();
    expect(
      isWorkspaceArchivePending({
        serverId: SERVER_ID,
        workspaceId: archived.id,
      }),
    ).toBe(true);

    releaseArchive.resolve(archivePayload({ workspaceId: archived.id }));
    await archive;

    expect(storedWorkspace(archived.id)).toBeUndefined();
  });

  it("restores the workspace and clears pending state when the daemon rejects the archive", async () => {
    const archived = workspace();
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [archived]);
    const connection = createConnection(
      vi.fn(async () => archivePayload({ workspaceId: archived.id, error: "nope" })),
    );

    await expect(
      archiveOne({
        connection,
        workspace: target(),
      }),
    ).rejects.toThrow("nope");

    expect(storedWorkspace(archived.id)).toEqual(archived);
    expect(
      isWorkspaceArchivePending({
        serverId: SERVER_ID,
        workspaceId: archived.id,
      }),
    ).toBe(false);
  });

  it("does not force a new risk without confirmation", async () => {
    const archived = workspace();
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [archived]);
    const request = vi.fn<WorkspaceGitClient["archiveWorkspace"]>(
      async (workspaceId, _id, options) =>
        options?.force
          ? archivePayload({ workspaceId })
          : { ...archivePayload({ workspaceId, error: "changed" }), requiresConfirmation: true },
    );
    const connection = createConnection(request);
    await expect(archiveOne({ connection, workspace: target() })).rejects.toMatchObject({
      requiresConfirmation: true,
    });
    expect(storedWorkspace(archived.id)).toEqual(archived);
    expect(request).toHaveBeenCalledTimes(1);
    await archiveOne({ connection, workspace: target(), force: true });
    expect(storedWorkspace(archived.id)).toBeUndefined();
  });

  it("keeps the workspace hidden when the archive outcome is unknown", async () => {
    const archived = workspace();
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [archived]);
    const connection = createConnection(
      vi.fn(async () => {
        throw new Error("Timeout waiting for message (300000ms)");
      }),
    );

    await expect(
      archiveOne({
        connection,
        workspace: target(),
      }),
    ).resolves.toEqual({ status: "unknown" });

    // A timeout is not a refusal: the daemon may have archived the workspace
    // after the app stopped waiting, so the sidebar must not put it back.
    expect(storedWorkspace(archived.id)).toBeUndefined();
    expect(
      isWorkspaceArchivePending({
        serverId: SERVER_ID,
        workspaceId: archived.id,
      }),
    ).toBe(false);
  });

  it("keeps the workspace hidden when the archive succeeded but the directory removal failed", async () => {
    const archived = workspace();
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [archived]);
    const connection = createConnection(
      vi.fn(async (workspaceId) =>
        archivePayload({
          workspaceId,
          directoryLeftBehind: { path: "C:/repo/worktrees/x", reason: "directory locked" },
        }),
      ),
    );
    await expect(archiveOne({ connection, workspace: target() })).resolves.toEqual({
      status: "archived",
      directoryLeftBehind: { path: "C:/repo/worktrees/x", reason: "directory locked" },
    });
    expect(storedWorkspace(archived.id)).toBeUndefined();
  });
});

async function archiveBatch(input: {
  getDaemonConnection: (id: string) => Pick<WorkspaceGitClient, "archiveWorkspace">;
  workspaces: WorkspaceArchiveTarget[];
}) {
  let current: ToastShowOptions | undefined;
  const toast: ToastApi = {
    show: (_content, options) => {
      current = options;
    },
    dismiss: () => current?.onDismiss?.("dismissed"),
    whenIdle: ({ callback }) => callback(),
    copied: vi.fn(),
    error: vi.fn(),
  };
  const result = await workspaceArchiveUndo.archive({
    toast,
    entries: input.workspaces.map((item) => ({
      workspace: item,
      connection: { ...input.getDaemonConnection(item.serverId), undoWorkspaceArchive: vi.fn() },
      onArchiveCommitted: vi.fn(),
    })),
  });
  current?.onDismiss?.("dismissed");
  return result.failures;
}

describe("workspaceArchiveUndo.archive", () => {
  it("returns failures and restores only the workspaces whose archive failed", async () => {
    const first = workspace({ id: "workspace-1" });
    const second = workspace({
      id: "workspace-2",
      workspaceDirectory: "/repo/project/workspace-2",
      name: "workspace-2",
    });
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [first, second]);
    const connection = createConnection(
      vi.fn(async (workspaceId) =>
        archivePayload({
          workspaceId,
          error: workspaceId === second.id ? "failed" : null,
        }),
      ),
    );

    const failures = await archiveBatch({
      getDaemonConnection: () => connection,
      workspaces: [target({ workspaceId: first.id }), target({ workspaceId: second.id })],
    });

    expect(failures).toHaveLength(1);
    expect(failures[0]?.workspace.workspaceId).toBe(second.id);
    expect(storedWorkspace(first.id)).toBeUndefined();
    expect(storedWorkspace(second.id)).toEqual(second);
  });

  it("archives each workspace through its own server connection", async () => {
    const first = workspace({ id: "workspace-1" });
    const second = workspace({
      id: "workspace-2",
      workspaceDirectory: "/repo/project/workspace-2",
      name: "workspace-2",
    });
    useSessionStore.getState().initializeSession(SECOND_SERVER_ID, {} as DaemonConnection);
    getHostRuntimeStore().acceptWorkspaceSnapshots(SERVER_ID, [first]);
    getHostRuntimeStore().acceptWorkspaceSnapshots(SECOND_SERVER_ID, [second]);

    const archivedByServer = new Map<string, string[]>();
    const connectionFor = (serverId: string) =>
      createConnection(async (workspaceId) => {
        archivedByServer.set(serverId, [...(archivedByServer.get(serverId) ?? []), workspaceId]);
        return archivePayload({ workspaceId });
      });

    const failures = await archiveBatch({
      getDaemonConnection: (serverId) => connectionFor(serverId),
      workspaces: [
        target({
          serverId: SERVER_ID,
          workspaceId: first.id,
        }),
        target({
          serverId: SECOND_SERVER_ID,
          workspaceId: second.id,
        }),
      ],
    });

    expect(failures).toEqual([]);
    expect(archivedByServer).toEqual(
      new Map([
        [SERVER_ID, [first.id]],
        [SECOND_SERVER_ID, [second.id]],
      ]),
    );
    expect(storedWorkspaceOn(SERVER_ID, first.id)).toBeUndefined();
    expect(storedWorkspaceOn(SECOND_SERVER_ID, second.id)).toBeUndefined();
  });
});
