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

const SAFE_GIT_REF_PATTERN = /^[A-Za-z0-9._/-]+$/;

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
  const trimmed = branchName.trim();
  if (!trimmed || !SAFE_GIT_REF_PATTERN.test(trimmed)) {
    return false;
  }
  if (
    trimmed.startsWith("-") ||
    trimmed.startsWith("/") ||
    trimmed.endsWith("/") ||
    trimmed.endsWith(".") ||
    trimmed.endsWith(".lock") ||
    trimmed.includes("..") ||
    trimmed.includes("//") ||
    trimmed.includes("@{")
  ) {
    return false;
  }
  return true;
}
