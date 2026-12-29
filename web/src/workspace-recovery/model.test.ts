import { describe, expect, it } from "vitest";
import { recoverWorkspaceSelection, resolveWorkspaceRecoveryModel } from "./model";

describe("resolveWorkspaceRecoveryModel", () => {
  it("keeps newer recovery actions visible but non-actionable", () => {
    expect(
      resolveWorkspaceRecoveryModel({
        enabled: true,
        connected: true,
        hasConnection: true,
        hasServerInfo: true,
        inspection: {
          pending: false,
          error: null,
          data: {
            kind: "recoverable",
            workspaceId: "workspace-1",
            workspaceName: "Feature branch",
            action: "repair_from_snapshot",
            branch: "feature",
          },
        },
        restore: { pending: false, error: null },
      }),
    ).toEqual({
      kind: "unsupportedAction",
      action: "repair_from_snapshot",
    });
  });

  it("turns a conflicting restore rejection into unavailable with the conflicting workspace id", () => {
    expect(
      resolveWorkspaceRecoveryModel({
        enabled: true,
        connected: true,
        hasConnection: true,
        hasServerInfo: true,
        inspection: {
          pending: false,
          error: null,
          data: {
            kind: "recoverable",
            workspaceId: "workspace-1",
            workspaceName: "feature",
            action: "restore",
            branch: "feature",
          },
        },
        restore: {
          pending: false,
          error: 'Branch "feature" already has an active workspace.',
          conflictingWorkspaceId: "workspace-active",
        },
      }),
    ).toEqual({
      kind: "unavailable",
      recovery: {
        kind: "unavailable",
        workspaceId: "workspace-1",
        reason: "workspace_conflict",
        message: 'Branch "feature" already has an active workspace.',
        conflictingWorkspaceId: "workspace-active",
      },
    });
  });
});

describe("recoverWorkspaceSelection", () => {
  it("restores the workspace and selected archived agent as one recovery action", async () => {
    const operations: string[] = [];

    await recoverWorkspaceSelection({
      workspaceId: "workspace-1",
      agentId: "agent-1",
      expectedAction: "unarchive",
      connection: {
        workspaceGit: {
          restoreWorkspace: async ({ workspaceId, expectedAction: action }) => {
            operations.push(`workspace:${workspaceId}:${action}`);
          },
        },
        agent: {
          refreshAgent: async (agentId) => {
            operations.push(`agent:${agentId}`);
          },
        },
      },
    });

    expect(operations).toEqual(["workspace:workspace-1:unarchive", "agent:agent-1"]);
  });

  it("propagates a restore failure without refreshing the agent", async () => {
    const operations: string[] = [];

    await expect(
      recoverWorkspaceSelection({
        workspaceId: "workspace-1",
        agentId: "agent-1",
        expectedAction: "unarchive",
        connection: {
          workspaceGit: {
            restoreWorkspace: async ({ workspaceId, expectedAction: action }) => {
              operations.push(`workspace:${workspaceId}:${action}`);
              throw new Error("restore rejected");
            },
          },
          agent: {
            refreshAgent: async (agentId) => {
              operations.push(`agent:${agentId}`);
            },
          },
        },
      }),
    ).rejects.toThrow("restore rejected");
    expect(operations).toEqual(["workspace:workspace-1:unarchive"]);
  });
});
