import { describe, expect, it } from "vitest";
import { getBranchRenameGuard, isValidRenameBranchRef } from "./branch-rename-guard";

describe("getBranchRenameGuard", () => {
  it("hides branch rename for Chief and non-git workspaces", () => {
    expect(
      getBranchRenameGuard({
        isHome: true,
        projectKind: "non_git",
        workspaceKind: "directory",
        currentBranch: null,
      }),
    ).toEqual({ visible: false, allowed: false, reason: null });

    expect(
      getBranchRenameGuard({
        isHome: false,
        projectKind: "non_git",
        workspaceKind: "directory",
        currentBranch: null,
      }),
    ).toEqual({ visible: false, allowed: false, reason: null });
  });

  it("blocks detached HEAD, default, published, and change-request branches", () => {
    expect(
      getBranchRenameGuard({
        isHome: false,
        projectKind: "git",
        workspaceKind: "local_checkout",
        currentBranch: null,
      }),
    ).toEqual({ visible: true, allowed: false, reason: "detached_head" });

    expect(
      getBranchRenameGuard({
        isHome: false,
        projectKind: "git",
        workspaceKind: "local_checkout",
        currentBranch: "main",
        defaultBranch: "main",
      }),
    ).toEqual({ visible: true, allowed: false, reason: "default_branch" });

    expect(
      getBranchRenameGuard({
        isHome: false,
        projectKind: "git",
        workspaceKind: "worktree",
        currentBranch: "feat/local",
        defaultBranch: "main",
        upstreamRef: "refs/remotes/origin/feat/local",
      }),
    ).toEqual({ visible: true, allowed: false, reason: "published_branch" });

    expect(
      getBranchRenameGuard({
        isHome: false,
        projectKind: "git",
        workspaceKind: "worktree",
        currentBranch: "feat/local",
        defaultBranch: "main",
        upstreamRef: null,
        hasPullRequest: true,
      }),
    ).toEqual({ visible: true, allowed: false, reason: "change_request" });
  });

  it("allows unpublished non-default branches", () => {
    expect(
      getBranchRenameGuard({
        isHome: false,
        projectKind: "git",
        workspaceKind: "worktree",
        currentBranch: "feat/local",
        defaultBranch: "main",
        upstreamRef: null,
        hasPullRequest: false,
      }),
    ).toEqual({ visible: true, allowed: true, reason: null });
  });
});

describe("isValidRenameBranchRef", () => {
  it("accepts ordinary git branch names and rejects unsafe refs", () => {
    expect(isValidRenameBranchRef("feat/auth-rework")).toBe(true);
    expect(isValidRenameBranchRef("fix_123.v2")).toBe(true);
    for (const name of ["fix/#123-login", "功能/修复", "topic+one"]) {
      expect(isValidRenameBranchRef(name)).toBe(true);
    }
    for (const name of [
      "@",
      "@{-1}",
      "HEAD",
      ".hidden",
      "foo.lock/bar",
      "x:y",
      "x?",
      "x[",
      "x^",
      " x",
    ]) {
      expect(isValidRenameBranchRef(name)).toBe(false);
    }

    expect(isValidRenameBranchRef("")).toBe(false);
    expect(isValidRenameBranchRef("has space")).toBe(false);
    expect(isValidRenameBranchRef("-leading")).toBe(false);
    expect(isValidRenameBranchRef("foo..bar")).toBe(false);
    expect(isValidRenameBranchRef("branch.lock")).toBe(false);
    expect(isValidRenameBranchRef("/leading")).toBe(false);
  });
});
