import { describe, expect, it } from "vitest";
import {
  createBranchSwitcherOperations,
  type BranchSwitcherConnection,
} from "./branch-switcher-operations";

function createRecordingConnection() {
  const cwds: string[] = [];
  const connection: BranchSwitcherConnection = {
    getBranchSuggestions: async (options) => {
      cwds.push(options.cwd);
      return { branches: [], error: null, requestId: "" };
    },
    stashList: async (cwd) => {
      cwds.push(cwd);
      return { cwd, entries: [], error: null, requestId: "" };
    },
    stashSave: async (cwd) => {
      cwds.push(cwd);
      return { cwd, success: true, error: null, requestId: "" };
    },
    stashPop: async (cwd) => {
      cwds.push(cwd);
      return { cwd, success: true, error: null, requestId: "" };
    },
    checkoutSwitchBranch: async (cwd) => {
      cwds.push(cwd);
      return { cwd, success: true, branch: "", error: null, requestId: "" };
    },
  };
  return { connection, cwds };
}

describe("createBranchSwitcherOperations", () => {
  it("sends the workspace directory as cwd to every git operation, never the workspace id", async () => {
    const workspaceDirectory = "/Users/dev/project";
    const workspaceId = "wks_3f9a2b1c";
    const { connection, cwds } = createRecordingConnection();

    const operations = createBranchSwitcherOperations(connection, workspaceDirectory);
    await operations.getBranchSuggestions(200);
    await operations.listBySpaceStashes();
    await operations.saveStash("main");
    await operations.popStash(0);
    await operations.switchBranch("feature");

    expect(cwds).toEqual([
      workspaceDirectory,
      workspaceDirectory,
      workspaceDirectory,
      workspaceDirectory,
      workspaceDirectory,
    ]);
    expect(cwds).not.toContain(workspaceId);
  });
});
