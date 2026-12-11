import { describe, expect, it } from "vitest";
import { removeProjectFromHosts } from "./project-remove";

function createProjectRemoveConnection() {
  const removedProjectKeys: string[] = [];
  return {
    removedProjectKeys,
    connection: {
      async removeProject(projectKey: string): Promise<{ removedWorkspaceIds: string[] }> {
        removedProjectKeys.push(projectKey);
        return { removedWorkspaceIds: [] };
      },
    },
  };
}

describe("project remove policy", () => {
  it("removes the project from every participating host", async () => {
    const hostA = createProjectRemoveConnection();
    const hostB = createProjectRemoveConnection();

    const outcome = await removeProjectFromHosts({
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
