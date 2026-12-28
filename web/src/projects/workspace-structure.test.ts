import { describe, expect, test } from "vitest";
import { HOME_PROJECT_VIEW_KEY, HOME_WORKSPACE_LABEL } from "@/chief/home-workspace";
import type { ProjectDescriptor, WorkspaceDescriptor } from "@/stores/session-store";
import {
  NO_PROJECT_VIEW_KEY,
  buildWorkspaceStructureProjects,
  createProjectViewKey,
} from "./workspace-structure";

function project(input: {
  id: string;
  key: string | null;
  root: string;
  name?: string;
}): ProjectDescriptor {
  return {
    projectId: input.id,
    projectKey: input.key,
    projectDisplayName: input.name ?? "acme/app",
    projectCustomName: null,
    projectRootPath: input.root,
    projectKind: "git",
  };
}

function workspace(id: string, projectId: string, root: string): WorkspaceDescriptor {
  return {
    id,
    projectId,
    projectDisplayName: "acme/app",
    projectCustomName: null,
    projectRootPath: root,
    workspaceDirectory: root,
    projectKind: "git",
    workspaceKind: "local_checkout",
    name: "main",
    status: "done",
    statusEnteredAt: null,
    archivingAt: null,
    diffStat: null,
    scripts: [],
  };
}

describe("buildWorkspaceStructureProjects", () => {
  test("groups projectless workspaces without inventing a host project placement", () => {
    const groups = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [],
          workspaces: [workspace("one", "", ""), workspace("two", "", "")],
        },
      ],
    });
    expect(groups).toMatchObject([{ hosts: [], workspaceKeys: ["host-a:one", "host-a:two"] }]);
  });

  test("keeps an opaque project key separate from the No project group", () => {
    const rows = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [project({ id: "repo", key: NO_PROJECT_VIEW_KEY, root: "/repo" })],
          workspaces: [workspace("scratch", "", ""), workspace("checkout", "repo", "/repo")],
        },
      ],
    });
    expect(rows.find((row) => row.viewKey === NO_PROJECT_VIEW_KEY)?.workspaceKeys).toEqual([
      "host-a:scratch",
    ]);
    expect(rows.find((row) => row.projectKey === NO_PROJECT_VIEW_KEY)?.workspaceKeys).toEqual([
      "host-a:checkout",
    ]);
  });

  test("groups the same project key across hosts and keeps host-local ids", () => {
    const key = "remote:github.com/acme/app";
    const result = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [project({ id: "prj_a", key, root: "/a/app" })],
          workspaces: [workspace("ws-a", "prj_a", "/a/app")],
        },
        {
          serverId: "host-b",
          projects: [project({ id: "prj_b", key, root: "/b/app" })],
          workspaces: [workspace("ws-b", "prj_b", "/b/app")],
        },
      ],
    });

    expect(result).toHaveLength(1);
    expect(result[0]).toMatchObject({
      viewKey: key,
      projectKey: key,
      hosts: [
        { serverId: "host-a", projectId: "prj_a" },
        { serverId: "host-b", projectId: "prj_b" },
      ],
      workspaceKeys: ["host-a:ws-a", "host-b:ws-b"],
    });
  });

  test("keeps two clones with the same key on one host separate", () => {
    const key = "remote:github.com/acme/app";
    const result = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [
            project({ id: "prj_one", key, root: "/repos/one" }),
            project({ id: "prj_two", key, root: "/repos/two" }),
          ],
          workspaces: [
            workspace("ws-one", "prj_one", "/repos/one"),
            workspace("ws-two", "prj_two", "/repos/two"),
          ],
        },
      ],
    });

    expect(result).toHaveLength(2);
    expect(result.map((item) => item.projectKey)).toEqual([key, key]);
    expect(result.map((item) => item.hosts[0]?.projectId).sort()).toEqual(["prj_one", "prj_two"]);
    expect(result.map((item) => item.workspaceKeys[0]).sort()).toEqual([
      "host-a:ws-one",
      "host-a:ws-two",
    ]);
  });

  test("does not let project order choose which same-host clone groups with another host", () => {
    const key = "remote:github.com/acme/app";
    const hostAProjects = [
      project({ id: "prj_one", key, root: "/repos/one" }),
      project({ id: "prj_two", key, root: "/repos/two" }),
    ];
    const build = (projects: ProjectDescriptor[]) =>
      buildWorkspaceStructureProjects({
        sessions: [
          { serverId: "host-a", projects, workspaces: [] },
          {
            serverId: "host-b",
            projects: [project({ id: "prj_remote", key, root: "/repos/remote" })],
            workspaces: [],
          },
        ],
      });
    const identitiesByProjectId = (projects: ReturnType<typeof build>) => {
      const identities: Record<string, string> = {};
      for (const group of projects) {
        for (const host of group.hosts) identities[host.projectId] = group.viewKey;
      }
      return identities;
    };

    const forward = build(hostAProjects);
    const reversed = build(hostAProjects.toReversed());

    expect(forward).toHaveLength(3);
    expect(identitiesByProjectId(forward)).toEqual(identitiesByProjectId(reversed));
    expect(new Set(Object.values(identitiesByProjectId(forward))).size).toBe(3);
  });

  test("keeps projects without persisted keys scoped to their host", () => {
    const result = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [project({ id: "/workspace/app", key: null, root: "/workspace/app" })],
          workspaces: [],
        },
        {
          serverId: "host-b",
          projects: [project({ id: "/workspace/app", key: null, root: "/workspace/app" })],
          workspaces: [],
        },
      ],
    });

    expect(result).toHaveLength(2);
    expect(result.map((item) => item.projectKey)).toEqual([null, null]);
    expect(new Set(result.map((item) => item.viewKey)).size).toBe(2);
  });

  test("keeps opaque project keys separate from placement view keys", () => {
    const placementShapedKey = createProjectViewKey({
      kind: "placement",
      serverId: "host-a",
      projectId: "prj_b",
    });
    const result = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [
            project({ id: "prj_a", key: placementShapedKey, root: "/repos/a" }),
            project({ id: "prj_b", key: null, root: "/repos/b" }),
          ],
          workspaces: [],
        },
      ],
    });

    expect(result).toHaveLength(2);
    expect(new Set(result.map((item) => item.viewKey)).size).toBe(2);
    expect(result.find((item) => item.projectKey === placementShapedKey)?.viewKey).toBe(
      placementShapedKey,
    );
  });

  test("keeps the Home project and its workspace, keyed by the reserved home view key", () => {
    const result = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [
            project({
              id: "prj_home",
              key: null,
              root: "/Users/me/.byspace",
              name: "BySpace-WorkSpace",
            }),
            project({ id: "prj_repo", key: "remote:github.com/acme/app", root: "/repos/app" }),
          ],
          workspaces: [
            {
              ...workspace("ws_home", "prj_home", "/Users/me/.byspace"),
              labels: [HOME_WORKSPACE_LABEL],
            },
            workspace("ws_repo", "prj_repo", "/repos/app"),
          ],
        },
      ],
    });

    const home = result.find((item) => item.viewKey === HOME_PROJECT_VIEW_KEY);
    expect(home?.workspaceKeys).toEqual(["host-a:ws_home"]);
    expect(home?.projectName).toBe("BySpace-WorkSpace");
    expect(result.find((item) => item.viewKey !== HOME_PROJECT_VIEW_KEY)?.workspaceKeys).toEqual([
      "host-a:ws_repo",
    ]);
  });

  test("merges every host's Home into one project even though their keys are host-scoped", () => {
    const result = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [
            project({
              id: "prj_home_a",
              key: "host:host-a:/Users/me/.byspace/chief",
              root: "/Users/me/.byspace/chief",
              name: "BySpace-WorkSpace",
            }),
          ],
          workspaces: [
            {
              ...workspace("ws_home_a", "prj_home_a", "/Users/me/.byspace/chief"),
              labels: [HOME_WORKSPACE_LABEL],
            },
          ],
        },
        {
          serverId: "host-b",
          projects: [
            project({
              id: "prj_home_b",
              key: "host:host-b:/home/me/.byspace/chief",
              root: "/home/me/.byspace/chief",
              name: "BySpace-WorkSpace",
            }),
          ],
          workspaces: [
            {
              ...workspace("ws_home_b", "prj_home_b", "/home/me/.byspace/chief"),
              labels: [HOME_WORKSPACE_LABEL],
            },
          ],
        },
      ],
    });

    expect(result).toHaveLength(1);
    expect(result[0]).toMatchObject({
      viewKey: HOME_PROJECT_VIEW_KEY,
      projectKey: null,
      hosts: [
        { serverId: "host-a", projectId: "prj_home_a" },
        { serverId: "host-b", projectId: "prj_home_b" },
      ],
      workspaceKeys: ["host-a:ws_home_a", "host-b:ws_home_b"],
    });
  });

  test("leaves a project the user shares with Home as an ordinary project", () => {
    const result = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [
            project({ id: "prj_shared", key: null, root: "/Users/me/.byspace", name: "mine" }),
          ],
          workspaces: [
            {
              ...workspace("ws_home", "prj_shared", "/Users/me/.byspace"),
              labels: [HOME_WORKSPACE_LABEL],
            },
            workspace("ws_mine", "prj_shared", "/Users/me/.byspace"),
          ],
        },
      ],
    });

    expect(result).toHaveLength(1);
    expect(result[0]?.viewKey).not.toBe(HOME_PROJECT_VIEW_KEY);
    expect(result[0]?.workspaceKeys).toEqual(["host-a:ws_home", "host-a:ws_mine"]);
  });

  test("records host placement occupancy metadata for local, worktree, and non-git workspaces", () => {
    const result = buildWorkspaceStructureProjects({
      sessions: [
        {
          serverId: "host-a",
          projects: [
            project({ id: "prj_git", key: "remote:github.com/acme/git", root: "/git" }),
            {
              ...project({ id: "prj_nongit", key: null, root: "/plain", name: "plain" }),
              projectKind: "directory",
            },
          ],
          workspaces: [
            {
              ...workspace("ws_wt", "prj_git", "/wt/feat-a"),
              workspaceKind: "worktree",
              name: "Custom Worktree Title",
              gitRuntime: { currentBranch: "feat-a" },
            },
            {
              ...workspace("ws_nongit", "prj_nongit", "/plain"),
              projectKind: "directory",
              workspaceKind: "directory",
              name: "plain",
            },
          ],
        },
      ],
    });

    const gitProject = result.find((entry) => entry.projectKey === "remote:github.com/acme/git");
    const nonGitProject = result.find((entry) => entry.projectName === "plain");
    expect(gitProject?.hosts[0]).toMatchObject({
      hasActiveLocalWorkspace: false,
      activeWorkspaceCount: 1,
      occupiedBranches: ["feat-a"],
    });
    expect(nonGitProject?.hosts[0]).toMatchObject({
      hasActiveLocalWorkspace: true,
      activeWorkspaceCount: 1,
      occupiedBranches: [],
    });
  });
});
