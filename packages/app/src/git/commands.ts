/**
 * The `byspace.git.*` actions. Core actions derives the definition, the unassigned shortcut and the
 * Settings row of each one from this list. A binding id keys the user's stored shortcut, so it
 * never changes once shipped.
 */
export const GIT_COMMANDS = [
  {
    id: "byspace.git.fetch",
    bindingId: "git-fetch",
    title: "Fetch",
    labelKey: "workspace.git.actions.fetch.label",
  },
  {
    id: "byspace.git.pull",
    bindingId: "git-pull",
    title: "Pull",
    labelKey: "workspace.git.actions.pull.label",
  },
  {
    id: "byspace.git.pull.rebase",
    bindingId: "git-pull-rebase",
    title: "Pull (Rebase)",
    labelKey: "workspace.git.actions.pullRebase.label",
  },
  {
    id: "byspace.git.push",
    bindingId: "git-push",
    title: "Push",
    labelKey: "workspace.git.actions.push.label",
  },
  {
    id: "byspace.git.push.force",
    bindingId: "git-push-force",
    title: "Force Push",
    labelKey: "workspace.git.actions.forcePush.label",
  },
  {
    id: "byspace.git.sync",
    bindingId: "git-sync",
    title: "Sync",
    labelKey: "workspace.git.actions.sync.label",
  },
  {
    id: "byspace.git.commit",
    bindingId: "git-commit",
    title: "Commit",
    labelKey: "workspace.git.actions.commit.label",
  },
  {
    id: "byspace.git.commit.push",
    bindingId: "git-commit-push",
    title: "Commit & Push",
    labelKey: "workspace.git.actions.commitAndPush.label",
  },
  {
    id: "byspace.git.commit.pr",
    bindingId: "git-commit-pr",
    title: "Commit, Push & Create PR",
    labelKey: "workspace.git.actions.commitPushAndCreatePr.label",
  },
  {
    id: "byspace.git.pr.create",
    bindingId: "git-pr-create",
    title: "Create PR",
    labelKey: "workspace.git.actions.createPr.label",
  },
  {
    id: "byspace.git.pr.view",
    bindingId: "git-pr-view",
    title: "View PR",
    labelKey: "workspace.git.actions.viewPr",
  },
  {
    id: "byspace.git.pr.merge",
    bindingId: "git-pr-merge",
    title: "Merge PR",
    labelKey: "workspace.git.actions.mergePr.label",
  },
  {
    id: "byspace.git.branch.merge",
    bindingId: "git-branch-merge",
    title: "Merge branch",
    labelKey: "workspace.git.actions.mergeBranch.label",
  },
  {
    id: "byspace.git.branch.update",
    bindingId: "git-branch-update",
    title: "Update from base branch",
    labelKey: "workspace.git.actions.mergeFromBase.commandLabel",
  },
] as const;

export type GitCommandId = (typeof GIT_COMMANDS)[number]["id"];
