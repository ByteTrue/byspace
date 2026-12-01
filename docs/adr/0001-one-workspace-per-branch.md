# One active Workspace per Branch per Host

Previously, BySpace allowed unlimited active Workspaces on the same local directory and Git branch, and auto-generated standalone Workspace titles from the first prompt while worktree branches kept random slugs. We now enforce a 1:1 invariant per Host: each Git Branch (or non-Git directory) has at most one active Workspace, named directly by its Branch with no separate Workspace title, while LLM auto-titling moves to Agent sessions (tabs) and unpublished local worktree branch names.

## Considered Options

- **Keep 1:N Workspaces per local checkout and auto-generate Workspace titles**: Left sibling workspaces sharing one directory, diff, and branch, making many worktrees across multiple projects hard to tell apart.
- **Keep optional manual Workspace alias alongside Branch name**: Adds a second naming layer on top of branch names and leaves `Title / Branch` display settings in place; fixed remote branch names remain identifiable by their branch name, PR title, and session tabs.

## Consequences

- Adding a Project creates 0 Workspaces by default (preserving PR/worktree-only workflows).
- Branch selection UIs (`BranchSwitcher` and New Workspace `checkout` pickers) omit branches already occupied on that Host, while New Workspace `branch-off` base pickers keep all branches available.
- Scheduled local runs reuse the existing active Local Workspace instead of minting duplicates; explicit `workspace.create` and History restore refuse to create duplicate active Workspaces on an occupied directory or branch.
- No migration or legacy compatibility code is kept for prior multi-workspace-per-branch records or standalone `workspace.title` fields.
