import { describe, expect, it } from "vitest";
import { HOME_PROJECT_VIEW_KEY } from "@/chief/home-workspace";
import { canRemoveProjectInSettings, removeProjectFromHosts } from "./project-remove";

function createProjectRemoveConnection() {
  const removedProjectKeys: string[] = [];
  const state = {
    revision: "initial",
    connected: true,
    unavailable: false,
    fail: false,
    incomplete: false,
  };
  return {
    state,
    removedProjectKeys,
    connection: {
      get isConnected() {
        return state.connected;
      },
      workspaceGit: {
        async previewProjectRemoval() {
          if (state.unavailable) throw new Error("offline");
          return { revision: state.revision, workspaces: [] };
        },
        async removeProject(projectKey: string) {
          if (state.fail) throw new Error("lost host");
          removedProjectKeys.push(projectKey);
          return { removedWorkspaceIds: [], cleanupIncomplete: state.incomplete };
        },
      },
    },
  };
}

describe("project remove policy", () => {
  it("removes the project from every participating host", async () => {
    const hostA = createProjectRemoveConnection();
    const hostB = createProjectRemoveConnection();

    const outcome = await removeProjectFromHosts({
      confirm: async () => true,
      targets: [
        { serverId: "host-a", projectId: "prj_host_a" },
        { serverId: "host-b", projectId: "prj_host_b" },
      ],
      getDaemonConnection: (serverId) => {
        if (serverId === "host-a") return hostA.connection;
        if (serverId === "host-b") return hostB.connection;
        return null;
      },
    });

    expect(outcome).toEqual({ kind: "removed", serverIds: ["host-a", "host-b"] });
    expect(hostA.removedProjectKeys).toEqual(["prj_host_a"]);
    expect(hostB.removedProjectKeys).toEqual(["prj_host_b"]);
  });

  it("reports disconnected hosts before sending any remove request", async () => {
    const hostA = createProjectRemoveConnection();

    const outcome = await removeProjectFromHosts({
      confirm: async () => true,
      targets: [
        { serverId: "host-a", projectId: "prj_host_a" },
        { serverId: "host-b", projectId: "prj_host_b" },
      ],
      getDaemonConnection: (serverId) => (serverId === "host-a" ? hostA.connection : null),
    });

    expect(outcome).toEqual({ kind: "host_disconnected", serverIds: ["host-b"] });
    expect(hostA.removedProjectKeys).toEqual([]);
  });

  it("can check and remove project for a single target host", async () => {
    const hostA = createProjectRemoveConnection();
    const hostB = createProjectRemoveConnection();

    const outcome = await removeProjectFromHosts({
      confirm: async () => true,
      targets: [{ serverId: "host-a", projectId: "prj_host_a" }],
      getDaemonConnection: (serverId) => {
        if (serverId === "host-a") return hostA.connection;
        if (serverId === "host-b") return hostB.connection;
        return null;
      },
    });

    expect(outcome).toEqual({ kind: "removed", serverIds: ["host-a"] });
    expect(hostA.removedProjectKeys).toEqual(["prj_host_a"]);
    expect(hostB.removedProjectKeys).toEqual([]);
  });
});

describe("multi-host Project review", () => {
  const targets = [
    { serverId: "a", projectId: "p" },
    { serverId: "b", projectId: "q" },
  ];
  it("stops before any removal when a second host changes during confirmation", async () => {
    const a = createProjectRemoveConnection(),
      b = createProjectRemoveConnection();
    const result = await removeProjectFromHosts({
      targets,
      getDaemonConnection: (id) => (id === "a" ? a.connection : b.connection),
      confirm: async () => {
        b.state.revision = "edited";
        return true;
      },
    });
    expect(result.kind).toBe("changed");
    expect([...a.removedProjectKeys, ...b.removedProjectKeys]).toEqual([]);
  });
  it("blocks every removal if one host becomes unavailable during review", async () => {
    const a = createProjectRemoveConnection(),
      b = createProjectRemoveConnection();
    const result = await removeProjectFromHosts({
      targets,
      getDaemonConnection: (id) => (id === "a" ? a.connection : b.connection),
      confirm: async () => {
        b.state.unavailable = true;
        return true;
      },
    });
    expect(result.kind).toBe("inspection_failed");
    expect([...a.removedProjectKeys, ...b.removedProjectKeys]).toEqual([]);
  });
  it("does not remove from either host if the first disconnects while the second is rechecking", async () => {
    const a = createProjectRemoveConnection();
    const b = createProjectRemoveConnection();
    const firstPreview = b.connection.workspaceGit.previewProjectRemoval;
    const result = await removeProjectFromHosts({
      targets,
      getDaemonConnection: (id) => (id === "a" ? a.connection : b.connection),
      confirm: async () => {
        b.connection.workspaceGit.previewProjectRemoval = async () => {
          const review = await firstPreview();
          a.state.connected = false;
          return review;
        };
        return true;
      },
    });
    expect(result).toEqual({ kind: "host_disconnected", serverIds: ["a"] });
    expect([...a.removedProjectKeys, ...b.removedProjectKeys]).toEqual([]);
  });
  it("cancels all hosts together", async () => {
    const a = createProjectRemoveConnection();
    const result = await removeProjectFromHosts({
      targets,
      getDaemonConnection: () => a.connection,
      confirm: async () => false,
    });
    expect(result.kind).toBe("canceled");
    expect(a.removedProjectKeys).toEqual([]);
  });
  it("distinguishes committed cleanup problems from an unconfirmed host", async () => {
    const a = createProjectRemoveConnection(),
      b = createProjectRemoveConnection();
    b.state.fail = true;
    a.state.incomplete = true;
    const result = await removeProjectFromHosts({
      targets,
      getDaemonConnection: (id) => (id === "a" ? a.connection : b.connection),
      confirm: async () => true,
    });
    expect(result).toEqual({ kind: "failed", serverIds: ["b"], removed: ["a"], incomplete: ["a"] });
  });
});

describe("canRemoveProjectInSettings", () => {
  it("allows removal when workspace.manage is granted or permissions are omitted", () => {
    expect(canRemoveProjectInSettings("local:/tmp/app", ["workspace.manage"])).toBe(true);
    expect(canRemoveProjectInSettings("local:/tmp/app", undefined)).toBe(true);
  });

  it("denies removal when workspace.manage is absent or for the daemon Home project", () => {
    expect(
      canRemoveProjectInSettings("local:/tmp/app", ["workspace.read", "workspace.write"]),
    ).toBe(false);
    expect(canRemoveProjectInSettings(HOME_PROJECT_VIEW_KEY, ["workspace.manage"])).toBe(false);
    expect(canRemoveProjectInSettings(HOME_PROJECT_VIEW_KEY, undefined)).toBe(false);
  });
});
