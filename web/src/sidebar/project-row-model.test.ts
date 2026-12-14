import { describe, expect, it } from "vitest";
import type { HostRuntimeConnectionStatus } from "@/runtime/host-runtime";
import { HOME_PROJECT_VIEW_KEY } from "@/chief/home-workspace";
import type {
  SidebarProjectEntry,
  SidebarWorkspaceEntry,
} from "@/sidebar/use-sidebar-workspaces-list";
import {
  buildPreferredServerIdsByProjectViewKey,
  buildSidebarProjectRowModel,
  recentProjectTargets,
  isSamePreferredServerIds,
  resolveSidebarProjectIconTarget,
  resolveSidebarProjectIconTargets,
  resolveSidebarProjectLocalPath,
} from "./project-row-model";

function workspace(overrides: Partial<SidebarWorkspaceEntry> = {}): SidebarWorkspaceEntry {
  return {
    workspaceKey: "srv:ws-root",
    serverId: "srv",
    workspaceId: "ws-root",
    projectViewKey: "project-1",
    projectName: "byspace",
    workspaceDirectory: "/repo",
    workspaceDirectoryLabel: "/repo",
    projectKind: "git",
    workspaceKind: "local_checkout",
    name: "byspace",
    currentBranch: null,
    statusBucket: "done",
    diffStat: null,
    prHint: null,
    archiveHasUncommittedChanges: null,
    archiveUnpushedCommitCount: null,
    scripts: [],
    hasRunningScripts: false,
    statusEnteredAt: null,
    ...overrides,
    archivingAt: overrides.archivingAt ?? null,
  };
}

type ProjectOverrides = Omit<Partial<SidebarProjectEntry>, "hosts"> & {
  hosts?: Array<Omit<SidebarProjectEntry["hosts"][number], "projectId"> & { projectId?: string }>;
};

function project(overrides: ProjectOverrides = {}): SidebarProjectEntry {
  const projectKind = overrides.projectKind ?? "git";
  const hosts = Array.from(
    overrides.hosts ?? [
      {
        serverId: "srv",
        iconWorkingDir: "/repo",
        worktreeSupport: projectKind === "git" ? "supported" : "unsupported",
      },
    ],
    (host) => Object.assign({}, host, { projectId: host.projectId ?? `project-${host.serverId}` }),
  );
  return {
    viewKey: "project-1",
    projectName: "byspace",
    projectKind,
    iconWorkingDir: "/repo",
    workspaces: [workspace()],
    ...overrides,
    hosts,
  };
}

it("offers three distinct Host/Project pairs by latest activity, including grouped projects", () => {
  const entries = ["a", "b", "c", "d", "a"].map((serverId, index) =>
    workspace({
      serverId,
      workspaceKey: serverId + ":" + index,
      workspaceId: String(index),
      statusEnteredAt: new Date(index + 1),
    }),
  );
  const targets = recentProjectTargets({
    projects: [
      project({
        hosts: ["a", "b", "c", "d"].map((serverId) => ({
          serverId,
          projectId: "shared",
          iconWorkingDir: "/repo",
          worktreeSupport: "supported",
        })),
        workspaces: entries,
      }),
    ],
    workspaceEntriesByKey: new Map(entries.map((entry) => [entry.workspaceKey, entry])),
    onlineHosts: new Map([
      ["a", "Desk"],
      ["b", "Laptop"],
      ["c", "Server"],
      ["d", "Lab"],
    ]),
  });
  expect(targets.map((target) => [target.serverId, target.projectId])).toEqual([
    ["a", "shared"],
    ["d", "shared"],
    ["c", "shared"],
  ]);
});

it("distinguishes same-name recent Projects in different home directories on one Host", () => {
  const entry = workspace();
  const projects = ["alice", "bob"].map((owner) =>
    project({
      viewKey: owner,
      projectName: "repo",
      hosts: [
        {
          serverId: entry.serverId,
          projectId: owner,
          iconWorkingDir: "/home/" + owner + "/repo",
          worktreeSupport: "supported",
        },
      ],
    }),
  );
  const targets = recentProjectTargets({
    projects,
    workspaceEntriesByKey: new Map([[entry.workspaceKey, entry]]),
    onlineHosts: new Map([[entry.serverId, "Desk"]]),
  });
  expect(targets.map((target) => target.pathLabel)).toEqual(["/home/alice/repo", "/home/bob/repo"]);
});

it("excludes Chief, busy directories, archiving workspaces and disconnected hosts", () => {
  const entries = ["home", "busy", "archiving", "offline"].map((serverId) =>
    workspace({
      serverId,
      workspaceKey: serverId + ":ws",
      archivingAt: serverId === "archiving" ? "2026-01-01" : null,
    }),
  );
  const projects = entries.map((entry) =>
    project({
      viewKey: entry.serverId === "home" ? HOME_PROJECT_VIEW_KEY : entry.serverId,
      hosts: [
        {
          serverId: entry.serverId,
          iconWorkingDir: "/repo",
          worktreeSupport: entry.serverId === "busy" ? "unsupported" : "supported",
          activeWorkspaceCount: 1,
        },
      ],
      workspaces: [entry],
    }),
  );
  expect(
    recentProjectTargets({
      projects,
      workspaceEntriesByKey: new Map(entries.map((entry) => [entry.workspaceKey, entry])),
      onlineHosts: new Map([
        ["home", "Desk"],
        ["busy", "Laptop"],
        ["archiving", "Lab"],
      ]),
    }),
  ).toEqual([]);
});

describe("buildSidebarProjectRowModel", () => {
  it("hides the new workspace action when a non-git project already has an active workspace", () => {
    const result = buildSidebarProjectRowModel({
      project: project({
        projectKind: "directory",
        hosts: [{ serverId: "srv", iconWorkingDir: "/repo", worktreeSupport: "unsupported" }],
        workspaces: [workspace({ workspaceId: "ws-non-git", workspaceKind: "directory" })],
      }),
    });

    expect(result).toEqual({
      kind: "project_section",
      trailingAction: { kind: "none" },
    });
  });

  it("renders a single-workspace git project section with the new workspace action", () => {
    const result = buildSidebarProjectRowModel({
      project: project({
        projectKind: "git",
        workspaces: [workspace({ workspaceId: "ws-main", workspaceKind: "local_checkout" })],
      }),
    });

    expect(result).toEqual({
      kind: "project_section",
      trailingAction: {
        kind: "new_workspace",
        target: { serverId: "srv", projectId: "project-srv", iconWorkingDir: "/repo" },
      },
    });
  });

  it("shows the new workspace action for a non-git project", () => {
    const result = buildSidebarProjectRowModel({
      project: project({ projectKind: "directory", workspaces: [] }),
    });

    expect(result.trailingAction).toEqual({
      kind: "new_workspace",
      target: { serverId: "srv", projectId: "project-srv", iconWorkingDir: "/repo" },
    });
  });

  it("shows the new workspace action for a git project", () => {
    const result = buildSidebarProjectRowModel({
      project: project({ projectKind: "git" }),
    });

    expect(result.trailingAction).toEqual({
      kind: "new_workspace",
      target: { serverId: "srv", projectId: "project-srv", iconWorkingDir: "/repo" },
    });
  });

  it("targets the first project host, not route state, for new workspace actions", () => {
    const result = buildSidebarProjectRowModel({
      project: project({
        hosts: [
          {
            serverId: "host-a",
            iconWorkingDir: "/repo/a",
            worktreeSupport: "unsupported" as const,
          },
          { serverId: "host-b", iconWorkingDir: "/repo/b", worktreeSupport: "supported" as const },
        ],
      }),
    });

    expect(result).toMatchObject({
      trailingAction: {
        kind: "new_workspace",
        target: { serverId: "host-a", iconWorkingDir: "/repo/a" },
      },
    });
  });

  it("targets the first project host for a non-git project", () => {
    const result = buildSidebarProjectRowModel({
      project: project({
        projectKind: "directory",
        hosts: [
          {
            serverId: "host-a",
            iconWorkingDir: "/repo/a",
            worktreeSupport: "unsupported" as const,
          },
          {
            serverId: "host-b",
            iconWorkingDir: "/repo/b",
            worktreeSupport: "unsupported" as const,
          },
        ],
      }),
    });

    expect(result).toMatchObject({
      trailingAction: {
        kind: "new_workspace",
        target: { serverId: "host-a", iconWorkingDir: "/repo/a" },
      },
    });
  });

  it("renders a multi-workspace git project section with a new workspace action", () => {
    const result = buildSidebarProjectRowModel({
      project: project({
        projectKind: "git",
        workspaces: [
          workspace({ workspaceId: "ws-main", workspaceKind: "local_checkout" }),
          workspace({ workspaceId: "ws-feature", workspaceKind: "worktree" }),
        ],
      }),
    });

    expect(result).toEqual({
      kind: "project_section",
      trailingAction: {
        kind: "new_workspace",
        target: { serverId: "srv", projectId: "project-srv", iconWorkingDir: "/repo" },
      },
    });
  });

  it("resolves project icons from the project host, not the focused host", () => {
    const iconTarget = resolveSidebarProjectIconTarget(
      project({
        hosts: [
          { serverId: "host-b", iconWorkingDir: "/repo/b", worktreeSupport: "supported" as const },
          { serverId: "host-a", iconWorkingDir: "/repo/a", worktreeSupport: "supported" as const },
        ],
      }),
    );

    expect(iconTarget).toEqual({
      serverId: "host-b",
      projectId: "project-host-b",
      iconWorkingDir: "/repo/b",
    });
  });

  it("keys project icon results by the rendered project view", () => {
    const [iconTarget] = resolveSidebarProjectIconTargets([
      project({
        viewKey: '["placement","host-b","project-b"]',
        hosts: [
          {
            serverId: "host-b",
            iconWorkingDir: "/repo/b",
            worktreeSupport: "supported" as const,
            iconRevision: "effective-revision",
          },
        ],
      }),
    ]);

    expect(iconTarget).toEqual({
      projectViewKey: '["placement","host-b","project-b"]',
      serverId: "host-b",
      projectId: "project-host-b",
      iconWorkingDir: "/repo/b",
      iconRevision: "effective-revision",
    });
  });

  it("resolves desktop file actions from the local project placement", () => {
    const groupedProject = project({
      iconWorkingDir: "/remote/repo",
      hosts: [
        {
          serverId: "remote",
          iconWorkingDir: "/remote/repo",
          worktreeSupport: "supported" as const,
        },
        { serverId: "local", iconWorkingDir: "/local/repo", worktreeSupport: "supported" as const },
      ],
    });

    expect(resolveSidebarProjectLocalPath(groupedProject, "local")).toBe("/local/repo");
    expect(resolveSidebarProjectLocalPath(groupedProject, "missing")).toBe("");
  });

  it("renders an empty project section with the new workspace action", () => {
    const result = buildSidebarProjectRowModel({
      project: project({ projectKind: "git", workspaces: [] }),
    });

    expect(result).toEqual({
      kind: "project_section",
      trailingAction: {
        kind: "new_workspace",
        target: { serverId: "srv", projectId: "project-srv", iconWorkingDir: "/repo" },
      },
    });
  });

  it("targets the preferred host over project.hosts order", () => {
    const result = buildSidebarProjectRowModel({
      project: project({
        hosts: [
          { serverId: "host-b", iconWorkingDir: "/repo/b", worktreeSupport: "supported" as const },
          { serverId: "host-a", iconWorkingDir: "/repo/a", worktreeSupport: "supported" as const },
        ],
      }),
      preferredServerIds: ["host-a", "host-b"],
    });

    expect(result).toMatchObject({
      trailingAction: {
        kind: "new_workspace",
        target: { serverId: "host-a", iconWorkingDir: "/repo/a" },
      },
    });
  });

  it("ranks the project pin ahead of the local host when both are preferred", () => {
    const result = buildSidebarProjectRowModel({
      project: project({
        hosts: [
          {
            serverId: "local",
            iconWorkingDir: "/repo/local",
            worktreeSupport: "supported" as const,
          },
          {
            serverId: "pinned",
            iconWorkingDir: "/repo/pinned",
            worktreeSupport: "supported" as const,
          },
        ],
      }),
      preferredServerIds: ["pinned", "local"],
    });

    expect(result).toMatchObject({
      trailingAction: {
        kind: "new_workspace",
        target: { serverId: "pinned", iconWorkingDir: "/repo/pinned" },
      },
    });
  });

  it("ignores a preferred host that does not carry the project", () => {
    const result = buildSidebarProjectRowModel({
      project: project({
        hosts: [
          { serverId: "host-b", iconWorkingDir: "/repo/b", worktreeSupport: "supported" as const },
        ],
      }),
      preferredServerIds: ["host-missing"],
    });

    expect(result).toMatchObject({
      trailingAction: {
        kind: "new_workspace",
        target: { serverId: "host-b", iconWorkingDir: "/repo/b" },
      },
    });
  });

  it("honors the first preferred host that carries the project", () => {
    const result = buildSidebarProjectRowModel({
      project: project({
        projectKind: "directory",
        hosts: [
          {
            serverId: "host-a",
            iconWorkingDir: "/repo/a",
            worktreeSupport: "unsupported" as const,
          },
          {
            serverId: "host-b",
            iconWorkingDir: "/repo/b",
            worktreeSupport: "unsupported" as const,
          },
        ],
      }),
      preferredServerIds: ["host-a", "host-b"],
    });

    expect(result).toMatchObject({
      trailingAction: {
        kind: "new_workspace",
        target: { serverId: "host-a", iconWorkingDir: "/repo/a" },
      },
    });
  });
});

describe("buildPreferredServerIdsByProjectViewKey", () => {
  function statuses(entries: Array<[string, HostRuntimeConnectionStatus]>) {
    return new Map(entries);
  }
  const hosts = ["other", "local", "pin"].map((serverId) => ({
    serverId,
    iconWorkingDir: "/repo",
    worktreeSupport: "supported" as const,
  }));

  it("targets the first eligible online placement ahead of a cached offline host", () => {
    const grouped = project({
      hosts: [
        { serverId: "local", iconWorkingDir: "/local", worktreeSupport: "supported" },
        { serverId: "busy", iconWorkingDir: "/busy", worktreeSupport: "unsupported" },
        { serverId: "desk", iconWorkingDir: "/desk", worktreeSupport: "supported" },
        { serverId: "lab", iconWorkingDir: "/lab", worktreeSupport: "supported" },
      ],
      workspaces: [workspace({ serverId: "busy", workspaceKind: "directory" })],
    });
    const preferred = buildPreferredServerIdsByProjectViewKey({
      projects: [grouped],
      defaultHostByProject: {},
      hostConnectionStatusByServerId: statuses([
        ["local", "offline"],
        ["lab", "online"],
        ["busy", "online"],
        ["desk", "online"],
      ]),
      localServerId: "local",
    });
    const row = buildSidebarProjectRowModel({
      project: grouped,
      preferredServerIds: preferred.get(grouped.viewKey),
    });
    expect(row.trailingAction).toMatchObject({
      kind: "new_workspace",
      target: { serverId: "desk", projectId: "project-desk", iconWorkingDir: "/desk" },
    });
  });

  it("keeps the first cached placement for a draft when all project hosts are offline", () => {
    const grouped = project({
      hosts: [
        { serverId: "desk", iconWorkingDir: "/desk", worktreeSupport: "supported" },
        { serverId: "local", iconWorkingDir: "/local", worktreeSupport: "supported" },
      ],
    });
    const preferred = buildPreferredServerIdsByProjectViewKey({
      projects: [grouped],
      defaultHostByProject: { [grouped.viewKey]: "local" },
      hostConnectionStatusByServerId: statuses([
        ["desk", "offline"],
        ["local", "connecting"],
      ]),
      localServerId: "local",
    });
    const row = buildSidebarProjectRowModel({
      project: grouped,
      preferredServerIds: preferred.get(grouped.viewKey),
    });
    expect(row.trailingAction).toMatchObject({
      kind: "new_workspace",
      target: { serverId: "desk", projectId: "project-desk", iconWorkingDir: "/desk" },
    });
  });

  it("keeps other projects' preferences stable when a grouped host reconnects", () => {
    const projects = ["desk", "lab"].map((serverId) =>
      project({
        viewKey: serverId,
        hosts: [
          { serverId, iconWorkingDir: "/repo", worktreeSupport: "supported" },
          { serverId: "shared", iconWorkingDir: "/shared", worktreeSupport: "supported" },
        ],
      }),
    );
    const input = { projects, defaultHostByProject: {}, localServerId: null };
    const previous = buildPreferredServerIdsByProjectViewKey({
      ...input,
      hostConnectionStatusByServerId: statuses([["shared", "online"]]),
    });
    const next = buildPreferredServerIdsByProjectViewKey({
      ...input,
      previous,
      hostConnectionStatusByServerId: statuses([
        ["shared", "online"],
        ["lab", "online"],
      ]),
    });
    expect(next.get("lab")).toEqual(["lab", "shared"]);
    expect(next.get("desk")).toBe(previous.get("desk"));
  });

  it("lists the pinned host first, then the local host when different and online", () => {
    const map = buildPreferredServerIdsByProjectViewKey({
      projects: [project({ viewKey: "p1", hosts })],
      defaultHostByProject: { p1: "pin" },
      hostConnectionStatusByServerId: statuses([
        ["other", "online"],
        ["pin", "online"],
        ["local", "online"],
      ]),
      localServerId: "local",
    });
    expect(map.get("p1")).toEqual(["pin", "local", "other"]);
  });

  it("skips offline pins, keeps the local fallback, and skips the local host when it is the pin", () => {
    const map = buildPreferredServerIdsByProjectViewKey({
      projects: [project({ viewKey: "p1", hosts }), project({ viewKey: "p2", hosts })],
      defaultHostByProject: { p1: "pin", p2: "local" },
      hostConnectionStatusByServerId: statuses([
        ["pin", "offline"],
        ["local", "online"],
      ]),
      localServerId: "local",
    });
    // The offline pin is dropped but the online local host still backs the "+" entry.
    expect(map.get("p1")).toEqual(["local"]);
    expect(map.get("p2")).toEqual(["local"]);
  });

  it("omits projects with no online preferred host", () => {
    const map = buildPreferredServerIdsByProjectViewKey({
      projects: [project({ viewKey: "p1", hosts })],
      defaultHostByProject: {},
      hostConnectionStatusByServerId: new Map(),
      localServerId: null,
    });
    expect(map.size).toBe(0);
  });
});

describe("isSamePreferredServerIds", () => {
  it("compares size and per-key entries by content", () => {
    const a = new Map([["p1", ["pin", "local"]]]);
    expect(isSamePreferredServerIds(a, new Map([["p1", ["pin", "local"]]]))).toBe(true);
    expect(isSamePreferredServerIds(a, new Map([["p1", ["local", "pin"]]]))).toBe(false);
    expect(isSamePreferredServerIds(a, new Map([["p1", ["pin"]]]))).toBe(false);
    expect(
      isSamePreferredServerIds(
        a,
        new Map([
          ["p1", ["pin", "local"]],
          ["p2", ["x"]],
        ]),
      ),
    ).toBe(false);
    expect(isSamePreferredServerIds(a, new Map())).toBe(false);
  });
});
