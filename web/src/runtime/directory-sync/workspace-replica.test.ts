import { expect, it } from "vitest";
import type { WorkspaceDescriptorPayload } from "@/protocol/messages";
import {
  normalizeProjectDescriptor,
  normalizeWorkspaceDescriptor,
  useSessionStore,
} from "@/stores/session-store";
import {
  clearWorkspaceArchivePending,
  confirmWorkspaceArchiveUndo,
  isWorkspaceArchiveUndoPending,
  markWorkspaceArchivePending,
  markWorkspaceArchiveUndoPending,
  settleWorkspaceArchiveIntent,
  shouldSuppressWorkspaceForLocalArchive,
} from "@/contexts/session-workspace-upserts";
import { WorkspaceDirectoryReplica } from "./workspace-replica";
import { createInertDirectorySyncPorts } from "./ports";

function archivePorts() {
  return {
    ...createInertDirectorySyncPorts(),
    archive: {
      ...createInertDirectorySyncPorts().archive,
      shouldSuppressWorkspace: (
        serverId: string,
        workspaceTarget: Parameters<typeof shouldSuppressWorkspaceForLocalArchive>[0]["workspace"],
      ) => shouldSuppressWorkspaceForLocalArchive({ serverId, workspace: workspaceTarget }),
      isWorkspaceUndoPending: (serverId: string, workspaceId: string) =>
        isWorkspaceArchiveUndoPending({ serverId, workspaceId }),
      confirmWorkspaceUndo: (serverId: string, workspaceId: string) =>
        confirmWorkspaceArchiveUndo({ serverId, workspaceId }),
      clearWorkspacePending: (serverId: string, workspaceId: string) =>
        clearWorkspaceArchivePending({ serverId, workspaceId }),
    },
  };
}

function workspace(id: string, projectId = "project"): WorkspaceDescriptorPayload {
  return {
    id,
    projectId,
    projectDisplayName: projectId,
    projectRootPath: `/repo/${projectId}`,
    workspaceDirectory: `/repo/${projectId}/${id}`,
    projectKind: "git",
    workspaceKind: "worktree",
    name: id,
    status: "done",
    activityAt: null,
    statusEnteredAt: null,
    archivingAt: null,
    diffStat: null,
    scripts: [],
  };
}

it("commits workspace and project-parent state with filtered removals", () => {
  const serverId = "workspace-replica";
  const store = useSessionStore.getState();
  store.initializeSession(serverId, null);
  const replica = new WorkspaceDirectoryReplica(serverId);
  const empty = normalizeProjectDescriptor({
    projectId: "empty",
    projectDisplayName: "Empty",
    projectRootPath: "/repo/empty",
    projectKind: "git",
  });
  replica.commitSnapshot(
    {
      workspaces: new Map([
        ["kept", normalizeWorkspaceDescriptor(workspace("kept"))],
        ["filtered", normalizeWorkspaceDescriptor(workspace("filtered", "filtered-project"))],
      ]),
      projects: new Map([[empty.projectId, empty]]),
    },
    [{ kind: "remove", id: "filtered", removedProjectId: "filtered-project" }],
  );

  const session = useSessionStore.getState().sessions[serverId];
  expect(Array.from(session?.workspaces.keys() ?? [])).toEqual(["kept"]);
  expect(Array.from(session?.projects.keys() ?? [])).toEqual(["empty"]);
  store.clearSession(serverId);
});

it("commits the authoritative snapshot before buffered project updates", () => {
  const serverId = "project-update-replica";
  const store = useSessionStore.getState();
  store.initializeSession(serverId, null);
  const replica = new WorkspaceDirectoryReplica(serverId);
  const attachedMain = normalizeWorkspaceDescriptor(workspace("attached-main", "attached"));
  const attachedFeature = normalizeWorkspaceDescriptor(workspace("attached-feature", "attached"));
  const removed = normalizeWorkspaceDescriptor(workspace("removed", "removed"));
  const unrelated = normalizeWorkspaceDescriptor(workspace("unrelated", "unrelated"));
  const staleAttachedProject = normalizeProjectDescriptor({
    projectId: "attached",
    projectDisplayName: "Stale attached project",
    projectRootPath: "/repo/attached",
    projectKind: "git",
  });
  const removedProject = normalizeProjectDescriptor({
    projectId: "removed",
    projectDisplayName: "Removed project",
    projectRootPath: "/repo/removed",
    projectKind: "git",
  });
  const unchangedEmptyProject = normalizeProjectDescriptor({
    projectId: "unchanged-empty",
    projectDisplayName: "Unchanged empty project",
    projectRootPath: "/repo/unchanged-empty",
    projectKind: "git",
  });

  replica.commitSnapshot(
    {
      workspaces: new Map([
        [attachedMain.id, attachedMain],
        [attachedFeature.id, attachedFeature],
        [removed.id, removed],
        [unrelated.id, unrelated],
      ]),
      projects: new Map([
        [staleAttachedProject.projectId, staleAttachedProject],
        [removedProject.projectId, removedProject],
        [unchangedEmptyProject.projectId, unchangedEmptyProject],
      ]),
    },
    [
      {
        kind: "upsert",
        project: {
          projectId: "attached",
          projectKey: "remote:github.com/acme/attached",
          projectDisplayName: "Renamed attached project",
          projectCustomName: "Personal name",
          projectRootPath: "/moved/attached",
          projectKind: "directory",
        },
      },
      {
        kind: "upsert",
        project: {
          projectId: "new-empty",
          projectDisplayName: "New empty project",
          projectRootPath: "/repo/new-empty",
          projectKind: "directory",
        },
      },
      { kind: "remove", projectId: "removed" },
    ],
  );

  const session = useSessionStore.getState().sessions[serverId];
  expect(session?.workspaces.get(attachedMain.id)).toMatchObject({
    projectDisplayName: "Renamed attached project",
    projectCustomName: "Personal name",
    projectRootPath: "/moved/attached",
    projectKind: "directory",
  });
  expect(session?.workspaces.get(attachedFeature.id)).toMatchObject({
    projectDisplayName: "Renamed attached project",
    projectRootPath: "/moved/attached",
  });
  expect(session?.workspaces.has(removed.id)).toBe(false);
  expect(session?.workspaces.get(unrelated.id)).toBe(unrelated);
  expect(Array.from(session?.projects.keys() ?? [])).toEqual([
    "attached",
    "unchanged-empty",
    "new-empty",
  ]);
  expect(session?.projects.get("unchanged-empty")).toBe(unchangedEmptyProject);
  expect(session?.projects.get("new-empty")).toMatchObject({
    projectDisplayName: "New empty project",
    projectRootPath: "/repo/new-empty",
  });
  store.clearSession(serverId);
});

it("preserves unchanged project identity when another project changes", () => {
  const serverId = "project-identity";
  const store = useSessionStore.getState();
  store.initializeSession(serverId, null);
  const replica = new WorkspaceDirectoryReplica(serverId);
  const first = normalizeProjectDescriptor({
    projectId: "first",
    projectDisplayName: "First",
    projectRootPath: "/repo/first",
    projectKind: "git",
  });
  const second = normalizeProjectDescriptor({
    projectId: "second",
    projectDisplayName: "Second",
    projectRootPath: "/repo/second",
    projectKind: "git",
  });
  replica.commitSnapshot(
    {
      workspaces: new Map(),
      projects: new Map([
        ["first", first],
        ["second", second],
      ]),
    },
    [],
  );
  const previousSecond = useSessionStore.getState().sessions[serverId]?.projects.get("second");

  replica.commitSnapshot(
    {
      workspaces: new Map(),
      projects: new Map([
        ["first", { ...first, projectDisplayName: "Updated" }],
        ["second", { ...second }],
      ]),
    },
    [],
  );

  expect(useSessionStore.getState().sessions[serverId]?.projects.get("second")).toBe(
    previousSecond,
  );
  store.clearSession(serverId);
});

it("does not invent a null-key project from a workspace update", () => {
  const serverId = "workspace-before-project-update";
  const store = useSessionStore.getState();
  store.initializeSession(serverId, null);
  const replica = new WorkspaceDirectoryReplica(serverId);

  replica.applyDelta({ kind: "upsert", workspace: workspace("main", "fresh-project") });

  const session = useSessionStore.getState().sessions[serverId];
  expect(session?.workspaces.has("main")).toBe(true);
  expect(session?.projects.has("fresh-project")).toBe(false);
  store.clearSession(serverId);
});

it("does not restore a targeted cached workspace while its archive is pending", () => {
  const serverId = "cached-workspace-during-archive";
  const workspaceId = "archived-workspace";
  const store = useSessionStore.getState();
  store.initializeSession(serverId, null);
  const replica = new WorkspaceDirectoryReplica(serverId, archivePorts());
  markWorkspaceArchivePending({ serverId, workspaceId });

  try {
    replica.commitCachedWorkspace(normalizeWorkspaceDescriptor(workspace(workspaceId)), undefined);

    expect(useSessionStore.getState().sessions[serverId]?.workspaces.has(workspaceId)).toBe(false);
  } finally {
    clearWorkspaceArchivePending({ serverId, workspaceId });
    store.clearSession(serverId);
  }
});

it("keeps an optimistically undone row across stale removals and directory snapshots", () => {
  const serverId = "undo-workspace-replica";
  const store = useSessionStore.getState();
  store.initializeSession(serverId, null);
  const replica = new WorkspaceDirectoryReplica(serverId, archivePorts());
  const restored = normalizeWorkspaceDescriptor(workspace("restored"));
  replica.acceptWorkspaces([restored]);
  const intent = markWorkspaceArchiveUndoPending({ serverId, workspaceId: restored.id });
  expect(replica.applyDelta({ kind: "remove", id: restored.id })).toEqual([]);
  replica.commitSnapshot({ workspaces: new Map(), projects: new Map() }, []);
  expect(useSessionStore.getState().sessions[serverId]?.workspaces.get(restored.id)).toEqual(
    restored,
  );
  settleWorkspaceArchiveIntent(intent);
  replica.applyDelta({ kind: "remove", id: restored.id });
  expect(useSessionStore.getState().sessions[serverId]?.workspaces.has(restored.id)).toBe(false);
  store.clearSession(serverId);
});

it("commits a project removal and each attached workspace in one session projection", () => {
  const serverId = "project-remove-atomic";
  const store = useSessionStore.getState();
  store.initializeSession(serverId, null);
  const replica = new WorkspaceDirectoryReplica(serverId);
  const firstProject = normalizeProjectDescriptor({
    projectId: "first",
    projectDisplayName: "First",
    projectRootPath: "/repo/first",
    projectKind: "git",
  });
  const secondProject = normalizeProjectDescriptor({
    projectId: "second",
    projectDisplayName: "Second",
    projectRootPath: "/repo/second",
    projectKind: "git",
  });
  replica.commitSnapshot(
    {
      workspaces: new Map([
        ["one", normalizeWorkspaceDescriptor(workspace("one", "first"))],
        ["two", normalizeWorkspaceDescriptor(workspace("two", "first"))],
        ["three", normalizeWorkspaceDescriptor(workspace("three", "second"))],
      ]),
      projects: new Map([
        [firstProject.projectId, firstProject],
        [secondProject.projectId, secondProject],
      ]),
    },
    [],
  );
  const projections: Array<{ projects: string[]; workspaces: string[] }> = [];
  const unsubscribe = useSessionStore.subscribe((state) => {
    const session = state.sessions[serverId];
    projections.push({
      projects: [...(session?.projects.keys() ?? [])],
      workspaces: [...(session?.workspaces.keys() ?? [])],
    });
  });

  try {
    replica.applyDelta({ kind: "remove", projectId: "first" });

    expect(projections).toEqual([{ projects: ["second"], workspaces: ["three"] }]);
    const session = useSessionStore.getState().sessions[serverId];
    expect([...(session?.projects.keys() ?? [])]).toEqual(["second"]);
    expect([...(session?.workspaces.keys() ?? [])]).toEqual(["three"]);
  } finally {
    unsubscribe();
    store.clearSession(serverId);
  }
});

it("commits a hydrated snapshot with its buffered deltas in one session projection", () => {
  const serverId = "snapshot-deltas-atomic";
  const store = useSessionStore.getState();
  store.initializeSession(serverId, null);
  const replica = new WorkspaceDirectoryReplica(serverId);
  const firstProject = normalizeProjectDescriptor({
    projectId: "first",
    projectDisplayName: "First",
    projectRootPath: "/repo/first",
    projectKind: "git",
  });
  const secondProject = normalizeProjectDescriptor({
    projectId: "second",
    projectDisplayName: "Second",
    projectRootPath: "/repo/second",
    projectKind: "git",
  });
  const projections: Array<{
    projects: string[];
    workspaces: string[];
    hydrated: boolean;
    firstProjectName: string | null | undefined;
    firstWorkspaceProjectName: string | null | undefined;
  }> = [];
  const unsubscribe = useSessionStore.subscribe((state) => {
    const session = state.sessions[serverId];
    projections.push({
      projects: [...(session?.projects.keys() ?? [])],
      workspaces: [...(session?.workspaces.keys() ?? [])],
      hydrated: session?.hasHydratedWorkspaces ?? false,
      firstProjectName: session?.projects.get("first")?.projectDisplayName,
      firstWorkspaceProjectName: session?.workspaces.get("one")?.projectDisplayName,
    });
  });

  try {
    replica.commitSnapshot(
      {
        workspaces: new Map([
          ["one", normalizeWorkspaceDescriptor(workspace("one", "first"))],
          ["two", normalizeWorkspaceDescriptor(workspace("two", "second"))],
        ]),
        projects: new Map([
          [firstProject.projectId, firstProject],
          [secondProject.projectId, secondProject],
        ]),
      },
      [
        {
          kind: "upsert",
          project: {
            projectId: "first",
            projectDisplayName: "First renamed",
            projectRootPath: "/moved/first",
            projectKind: "directory",
          },
        },
        { kind: "remove", id: "two" },
        {
          kind: "upsert",
          workspace: workspace("three", "second"),
        },
      ],
    );

    expect(projections).toEqual([
      {
        projects: ["first", "second"],
        workspaces: ["one", "three"],
        hydrated: true,
        firstProjectName: "First renamed",
        firstWorkspaceProjectName: "First renamed",
      },
    ]);
  } finally {
    unsubscribe();
    store.clearSession(serverId);
  }
});
