import type { WorkspaceGitClient } from "@/daemon/daemon-connection";

export type BranchSwitcherConnection = Pick<
  WorkspaceGitClient,
  "getBranchSuggestions" | "stashList" | "stashSave" | "stashPop" | "checkoutSwitchBranch"
>;

// Binds the branch switcher's git operations to a single workspace directory, so a
// workspace id can never be passed where a cwd is expected. `cwd` is set once here;
// callers choose the operation, never the directory.
export function createBranchSwitcherOperations(connection: BranchSwitcherConnection, cwd: string) {
  return {
    getBranchSuggestions: (limit: number) => connection.getBranchSuggestions({ cwd, limit }),
    listBySpaceStashes: () => connection.stashList(cwd, { byspaceOnly: true }),
    saveStash: (branch: string | undefined) => connection.stashSave(cwd, { branch }),
    popStash: (stashIndex: number) => connection.stashPop(cwd, stashIndex),
    switchBranch: (branch: string) => connection.checkoutSwitchBranch(cwd, branch),
  };
}
