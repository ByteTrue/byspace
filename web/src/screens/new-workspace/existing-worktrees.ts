import { useMemo } from "react";
import { useFetchQuery } from "@/data/query";
import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import type { CheckoutWorktree } from "@/protocol/messages";

/** An existing worktree, as the Worktree picker lists it. */
export interface ExistingWorktree {
  path: string;
  /** The branch it has checked out, or its directory name when HEAD is detached. */
  name: string;
  createdAt: Date | null;
}

type WorktreeListConnection = Pick<WorkspaceGitClient, "listCheckoutWorktrees">;

const NO_WORKTREES: readonly CheckoutWorktree[] = [];

/** Every git worktree of the project at `cwd`, whoever created it. Empty until it loads. */
export function useProjectWorktrees(input: {
  connection: WorktreeListConnection | null;
  serverId: string;
  cwd: string | null;
  enabled: boolean;
}): readonly CheckoutWorktree[] {
  const { connection, serverId, cwd, enabled } = input;
  const query = useFetchQuery<CheckoutWorktree[]>({
    dataShape: "list",
    queryKey: ["checkout-worktrees", serverId, cwd],
    queryFn: async () => {
      if (!connection || !cwd) throw new Error("Choose a project");
      const result = await connection.listCheckoutWorktrees(cwd);
      return Array.isArray(result) ? result : result.worktrees;
    },
    enabled: enabled && connection !== null && cwd !== null,
    staleTimeMs: 15_000,
  });
  return query.data ?? NO_WORKTREES;
}

function directoryNameOf(path: string): string {
  return path.split(/[\\/]/).findLast((segment) => segment.length > 0) ?? path;
}

/**
 * The worktrees the Worktree picker offers, newest first. The project directory is left out: it
 * is the Project directory choice.
 */
export function useExistingWorktrees(
  worktrees: readonly CheckoutWorktree[],
): readonly ExistingWorktree[] {
  return useMemo(
    () =>
      worktrees
        .filter((worktree) => !worktree.containsCwd)
        .map((worktree) => {
          const createdAtMs = Date.parse(worktree.createdAt);
          return {
            path: worktree.path,
            name: worktree.branchName ?? directoryNameOf(worktree.path),
            createdAt: Number.isNaN(createdAtMs) ? null : new Date(createdAtMs),
          };
        })
        .sort((a, b) => (b.createdAt?.getTime() ?? 0) - (a.createdAt?.getTime() ?? 0)),
    [worktrees],
  );
}

/** The worktree that has `branchName` checked out. Git keeps a branch in one worktree at a time. */
export function worktreeHoldingBranch(
  worktrees: readonly CheckoutWorktree[],
  branchName: string,
): CheckoutWorktree | undefined {
  return worktrees.find((worktree) => worktree.branchName === branchName);
}

/** A checkout of a branch that is already checked out in another worktree. */
export class BranchInWorktreeError extends Error {
  readonly branchName: string;
  readonly worktree: CheckoutWorktree;

  constructor(params: { branchName: string; worktree: CheckoutWorktree }) {
    super(`${params.branchName} is already checked out in ${params.worktree.path}`);
    this.name = "BranchInWorktreeError";
    this.branchName = params.branchName;
    this.worktree = params.worktree;
  }
}
