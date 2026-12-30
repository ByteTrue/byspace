export type BranchRenameBlockReason =
  | "detached_head"
  | "default_branch"
  | "published_branch"
  | "change_request";

export interface BranchRenameGuardInput {
  isHome: boolean;
  projectKind: "git" | "non_git" | "directory" | "unknown";
  workspaceKind: "directory" | "local_checkout" | "worktree";
  currentBranch: string | null | undefined;
  defaultBranch?: string | null | undefined;
  upstreamRef?: string | null | undefined;
  hasPullRequest?: boolean;
}

export type BranchRenameGuardResult =
  | { visible: false; allowed: false; reason: null }
  | { visible: true; allowed: true; reason: null }
  | { visible: true; allowed: false; reason: BranchRenameBlockReason };

export const BRANCH_RENAME_BLOCK_REASON_KEYS = {
  detached_head: "sidebar.workspace.rename.guards.detachedHead",
  default_branch: "sidebar.workspace.rename.guards.defaultBranch",
  published_branch: "sidebar.workspace.rename.guards.publishedBranch",
  change_request: "sidebar.workspace.rename.guards.changeRequest",
} as const satisfies Record<BranchRenameBlockReason, string>;

function normalizeBranchName(branch: string | null | undefined): string | null {
  const trimmed = branch?.trim();
  if (!trimmed || trimmed.toUpperCase() === "HEAD") {
    return null;
  }
  return trimmed;
}

export function getBranchRenameGuard(input: BranchRenameGuardInput): BranchRenameGuardResult {
  if (input.isHome || input.projectKind !== "git" || input.workspaceKind === "directory") {
    return { visible: false, allowed: false, reason: null };
  }

  const branch = normalizeBranchName(input.currentBranch);
  if (!branch) {
    return { visible: true, allowed: false, reason: "detached_head" };
  }

  const defaultBranch = normalizeBranchName(input.defaultBranch);
  if (defaultBranch && branch === defaultBranch) {
    return { visible: true, allowed: false, reason: "default_branch" };
  }

  if (input.upstreamRef?.trim()) {
    return { visible: true, allowed: false, reason: "published_branch" };
  }

  if (input.hasPullRequest) {
    return { visible: true, allowed: false, reason: "change_request" };
  }

  return { visible: true, allowed: true, reason: null };
}

export function isValidRenameBranchRef(branchName: string): boolean {
  // Git validates the final request. Never expand checkout shorthand or trim a literal.
  return (
    branchName !== "@" &&
    branchName !== "HEAD" &&
    !branchName.startsWith("-") &&
    !branchName.endsWith(".") &&
    !branchName.includes("..") &&
    !branchName.includes("@{") &&
    !/[~^:?*[\\]/.test(branchName) &&
    !Array.from(branchName).some((char) => char <= " " || char === "\x7f") &&
    branchName
      .split("/")
      .every((part) => part !== "" && !part.startsWith(".") && !part.endsWith(".lock"))
  );
}
