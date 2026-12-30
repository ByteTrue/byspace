import { describe, expect, it } from "vitest";
import { HOME_PROJECT_VIEW_KEY } from "@/chief/home-workspace";
import type {
  SidebarProjectEntry,
  SidebarWorkspaceEntry,
  SidebarWorkspacePlacement,
} from "@/sidebar/use-sidebar-workspaces-list";
import { buildSidebarProjection } from "./sidebar-projection";

function makeWorkspace(
  id: string,
  options?: {
    serverId?: string;
    statusBucket?: SidebarWorkspaceEntry["statusBucket"];
    statusEnteredAt?: Date | null;
    workspaceKind?: SidebarWorkspaceEntry["workspaceKind"];
    labels?: string[];
    projectViewKey?: string;
    projectName?: string;
  },
) {
  const serverId = options?.serverId ?? "srv";
  const projectViewKey = options?.projectViewKey ?? "project";
  const projectName = options?.projectName ?? "Project";
  const workspaceKind = options?.workspaceKind ?? "worktree";
  const placement: SidebarWorkspacePlacement = {
    workspaceKey: `${serverId}:${id}`,
    serverId,
    workspaceId: id,
    projectViewKey,
    projectName,
    projectKind: "git",
    workspaceKind,
    name: id,
  };
  const entry: SidebarWorkspaceEntry = {
    ...placement,
    workspaceDirectory: "",
    workspaceDirectoryLabel: "",
    currentBranch: null,
    statusBucket: options?.statusBucket ?? "done",
    statusEnteredAt: options?.statusEnteredAt ?? null,
    archivingAt: null,
    diffStat: null,
    prHint: null,
    archiveHasUncommittedChanges: null,
    archiveUnpushedCommitCount: null,
    scripts: [],
    hasRunningScripts: false,
    labels: options?.labels ?? [],
  };
  return { placement, entry };
}

function makeProject(
  workspaces: SidebarWorkspacePlacement[],
  viewKey = "project",
  projectName = "Project",
): SidebarProjectEntry {
  return {
    viewKey,
    projectName,
    projectKind: "git",
    iconWorkingDir: `/repo/${viewKey}`,
    hosts: [
      {
        serverId: "srv",
        projectId: viewKey,
        iconWorkingDir: `/repo/${viewKey}`,
        iconRevision: `rev-${viewKey}`,
        worktreeSupport: "supported" as const,
      },
    ],
    workspaces,
  };
}

describe("buildSidebarProjection", () => {
  it("anchors Chief at top without a project block and never moves active Chief into status buckets", () => {
    const chief = makeWorkspace("Chief", {
      serverId: "srv",
      statusBucket: "running",
      projectViewKey: HOME_PROJECT_VIEW_KEY,
      projectName: "BySpace-WorkSpace",
      workspaceKind: "directory",
    });
    const active = makeWorkspace("feat/auth", {
      statusBucket: "running",
      projectViewKey: "project-a",
      projectName: "Alpha",
    });
    const chiefProject = makeProject([chief.placement], HOME_PROJECT_VIEW_KEY, "BySpace-WorkSpace");
    const alphaProject = makeProject([active.placement], "project-a", "Alpha");

    const projection = buildSidebarProjection({
      projects: [chiefProject, alphaProject],
      allProjects: [chiefProject, alphaProject],
      pinnedKeys: { pinnedWorkspaceKeys: [], pinnedAtByKey: {} },
      pinnedWorkspaceOrder: [],
      workspaceEntriesByKey: new Map([
        [chief.entry.workspaceKey, chief.entry],
        [active.entry.workspaceKey, active.entry],
      ]),
      projectNamesByViewKey: new Map([
        [HOME_PROJECT_VIEW_KEY, "BySpace-WorkSpace"],
        ["project-a", "Alpha"],
      ]),
    });

    expect(projection.chiefWorkspaces.map((w) => w.workspaceId)).toEqual(["Chief"]);
    expect(projection.activeStatusGroups.map((g) => g.bucket)).toEqual(["running"]);
    expect(projection.activeStatusGroups[0]?.rows.map((r) => r.workspaceId)).toEqual(["feat/auth"]);
    expect(projection.doneProjects).toEqual([]);
  });

  it("supports multi-host Chief rows anchored above pinned, active, and done sections", () => {
    const chiefA = makeWorkspace("Chief", {
      serverId: "host-a",
      projectViewKey: HOME_PROJECT_VIEW_KEY,
      projectName: "BySpace-WorkSpace",
      workspaceKind: "directory",
    });
    const chiefB = makeWorkspace("Chief", {
      serverId: "host-b",
      statusBucket: "needs_input",
      projectViewKey: HOME_PROJECT_VIEW_KEY,
      projectName: "BySpace-WorkSpace",
      workspaceKind: "directory",
    });
    const chiefProject = makeProject(
      [chiefA.placement, chiefB.placement],
      HOME_PROJECT_VIEW_KEY,
      "BySpace-WorkSpace",
    );

    const projection = buildSidebarProjection({
      projects: [],
      allProjects: [chiefProject],
      pinnedKeys: { pinnedWorkspaceKeys: ["host-a:Chief"], pinnedAtByKey: { "host-a:Chief": "1" } },
      pinnedWorkspaceOrder: [],
      workspaceEntriesByKey: new Map([
        [chiefA.entry.workspaceKey, chiefA.entry],
        [chiefB.entry.workspaceKey, chiefB.entry],
      ]),
      projectNamesByViewKey: new Map([[HOME_PROJECT_VIEW_KEY, "BySpace-WorkSpace"]]),
    });

    expect(projection.chiefWorkspaces.map((w) => w.serverId)).toEqual(["host-a", "host-b"]);
    expect(projection.pinnedWorkspaces).toEqual([]);
    expect(projection.activeStatusGroups).toEqual([]);
    expect(projection.doneProjects).toEqual([]);
  });

  it("keeps pinned above active status and done sections without duplicating rows", () => {
    const pinnedActive = makeWorkspace("pinned-active", {
      statusBucket: "running",
      projectViewKey: "project-a",
    });
    const pinnedDone = makeWorkspace("pinned-done", {
      statusBucket: "done",
      projectViewKey: "project-a",
    });
    const unpinnedActive = makeWorkspace("unpinned-active", {
      statusBucket: "needs_input",
      projectViewKey: "project-a",
    });
    const unpinnedDone = makeWorkspace("unpinned-done", {
      statusBucket: "done",
      projectViewKey: "project-a",
    });
    const projectA = makeProject(
      [
        pinnedActive.placement,
        pinnedDone.placement,
        unpinnedActive.placement,
        unpinnedDone.placement,
      ],
      "project-a",
      "Alpha",
    );

    const projection = buildSidebarProjection({
      projects: [projectA],
      allProjects: [projectA],
      pinnedKeys: {
        pinnedWorkspaceKeys: [
          pinnedActive.placement.workspaceKey,
          pinnedDone.placement.workspaceKey,
        ],
        pinnedAtByKey: {
          [pinnedActive.placement.workspaceKey]: "2026-07-12T10:00:00.000Z",
          [pinnedDone.placement.workspaceKey]: "2026-07-12T12:00:00.000Z",
        },
      },
      pinnedWorkspaceOrder: [],
      workspaceEntriesByKey: new Map([
        [pinnedActive.entry.workspaceKey, pinnedActive.entry],
        [pinnedDone.entry.workspaceKey, pinnedDone.entry],
        [unpinnedActive.entry.workspaceKey, unpinnedActive.entry],
        [unpinnedDone.entry.workspaceKey, unpinnedDone.entry],
      ]),
      projectNamesByViewKey: new Map([["project-a", "Alpha"]]),
    });

    expect(projection.pinnedWorkspaces.map((w) => w.workspaceId)).toEqual([
      "pinned-done",
      "pinned-active",
    ]);
    expect(projection.activeStatusGroups.map((g) => g.bucket)).toEqual(["needs_input"]);
    expect(projection.activeStatusGroups[0]?.rows.map((w) => w.workspaceId)).toEqual([
      "unpinned-active",
    ]);
    expect(projection.doneProjects).toHaveLength(1);
    expect(projection.doneProjects[0]?.workspaces.map((w) => w.workspaceId)).toEqual([
      "unpinned-done",
    ]);
  });

  it("orders active buckets by urgency and statusEnteredAt desc, covers all rendered project icons, and orders Done rows local-first then worktrees by recency", () => {
    const needsInput = makeWorkspace("ws-input", {
      statusBucket: "needs_input",
      statusEnteredAt: new Date("2026-01-01T00:00:00Z"),
      projectViewKey: "project-a",
      projectName: "Alpha",
    });
    const failed = makeWorkspace("ws-failed", {
      statusBucket: "failed",
      statusEnteredAt: new Date("2026-02-01T00:00:00Z"),
      projectViewKey: "project-b",
      projectName: "Beta",
    });
    const attention = makeWorkspace("ws-attn", {
      statusBucket: "attention",
      statusEnteredAt: new Date("2026-03-01T00:00:00Z"),
      projectViewKey: "project-a",
      projectName: "Alpha",
    });
    const workingOld = makeWorkspace("ws-work-old", {
      statusBucket: "running",
      statusEnteredAt: new Date("2026-04-01T00:00:00Z"),
      projectViewKey: "project-a",
      projectName: "Alpha",
    });
    const workingNew = makeWorkspace("ws-work-new", {
      statusBucket: "running",
      statusEnteredAt: new Date("2026-05-01T00:00:00Z"),
      projectViewKey: "project-b",
      projectName: "Beta",
    });

    const idleWorktreeOlder = makeWorkspace("wt-older", {
      statusBucket: "done",
      statusEnteredAt: new Date("2026-01-01T00:00:00Z"),
      workspaceKind: "worktree",
      projectViewKey: "project-c",
      projectName: "Gamma",
    });
    const idleLocal = makeWorkspace("main", {
      statusBucket: "done",
      statusEnteredAt: new Date("2025-01-01T00:00:00Z"),
      workspaceKind: "local_checkout",
      projectViewKey: "project-c",
      projectName: "Gamma",
    });
    const idleWorktreeNewer = makeWorkspace("wt-newer", {
      statusBucket: "done",
      statusEnteredAt: new Date("2026-06-01T00:00:00Z"),
      workspaceKind: "worktree",
      projectViewKey: "project-c",
      projectName: "Gamma",
    });

    const emptyProject = makeProject([], "project-empty", "Empty");
    const onlyActiveProject = makeProject(
      [failed.placement, workingNew.placement],
      "project-b",
      "Beta",
    );
    const mixedProject = makeProject(
      [needsInput.placement, attention.placement, workingOld.placement],
      "project-a",
      "Alpha",
    );
    const doneProject = makeProject(
      [idleWorktreeOlder.placement, idleLocal.placement, idleWorktreeNewer.placement],
      "project-c",
      "Gamma",
    );

    const allEntries = [
      needsInput,
      failed,
      attention,
      workingOld,
      workingNew,
      idleWorktreeOlder,
      idleLocal,
      idleWorktreeNewer,
    ];

    const projection = buildSidebarProjection({
      projects: [emptyProject, onlyActiveProject, mixedProject, doneProject],
      allProjects: [emptyProject, onlyActiveProject, mixedProject, doneProject],
      pinnedKeys: { pinnedWorkspaceKeys: [], pinnedAtByKey: {} },
      pinnedWorkspaceOrder: [],
      workspaceEntriesByKey: new Map(allEntries.map((x) => [x.entry.workspaceKey, x.entry])),
      projectNamesByViewKey: new Map([
        ["project-a", "Alpha"],
        ["project-b", "Beta"],
        ["project-c", "Gamma"],
        ["project-empty", "Empty"],
      ]),
    });

    expect(projection.activeStatusGroups.map((g) => g.bucket)).toEqual([
      "needs_input",
      "failed",
      "attention",
      "running",
    ]);
    expect(projection.activeStatusGroups[3]?.rows.map((r) => r.workspaceId)).toEqual([
      "ws-work-new",
      "ws-work-old",
    ]);

    // Empty and active-only projects are omitted from the bottom Done list.
    expect(projection.doneProjects.map((p) => p.viewKey)).toEqual(["project-c"]);
    // Within Done project: local_checkout first, then worktrees sorted by recency desc.
    expect(projection.doneProjects[0]?.workspaces.map((w) => w.workspaceId)).toEqual([
      "main",
      "wt-newer",
      "wt-older",
    ]);

    const coveredIcons = new Set(projection.projectIconTargets.map((t) => t.projectViewKey));
    expect([...coveredIcons].sort()).toEqual(["project-a", "project-b", "project-c"]);

    expect(projection.shortcutModel.shortcutTargets.map((t) => t.workspaceId)).toEqual([
      "ws-input",
      "ws-failed",
      "ws-attn",
      "ws-work-new",
      "ws-work-old",
      "main",
      "wt-newer",
      "wt-older",
    ]);
  });
});

describe("ordinary sidebar grouping", () => {
  const working = makeWorkspace("active", {
    statusBucket: "running",
    statusEnteredAt: new Date(2000),
  });
  const done = makeWorkspace("done", { statusEnteredAt: new Date(1000) });
  const project = makeProject([done.placement, working.placement]);
  const input = {
    projects: [project],
    allProjects: [project],
    pinnedKeys: { pinnedWorkspaceKeys: [], pinnedAtByKey: {} },
    pinnedWorkspaceOrder: [],
    workspaceEntriesByKey: new Map([working, done].map(({ entry }) => [entry.workspaceKey, entry])),
    projectNamesByViewKey: new Map([["project", "Project"]]),
  };
  it("keeps every placement in project mode", () => {
    const view = buildSidebarProjection({ ...input, groupMode: "project" });
    expect(view.doneProjects).toEqual([project]);
    expect(view.activeStatusGroups).toEqual([]);
  });
  it("includes completed workspaces in status mode", () => {
    const view = buildSidebarProjection({ ...input, groupMode: "status" });
    expect(view.doneProjects).toEqual([]);
    expect(view.activeStatusGroups.map((group) => group.bucket)).toEqual(["running", "done"]);
  });
  it("orders ungrouped workspaces by activity without headers", () => {
    const view = buildSidebarProjection({ ...input, groupMode: "none" });
    expect(view.doneProjects).toEqual([]);
    expect(view.activeStatusGroups.map((group) => group.label)).toEqual([""]);
    expect(view.activeStatusGroups[0]?.rows.map((row) => row.workspaceId)).toEqual([
      "active",
      "done",
    ]);
  });
});
