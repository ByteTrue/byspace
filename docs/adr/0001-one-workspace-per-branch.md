# One active ordinary Workspace per Branch per Host

Each Git Branch in a Project (or non-Git directory) has at most one active ordinary Workspace per Host. The Branch or directory names the ordinary Workspace. Agent sessions (tabs) and unpublished local worktree branches can receive generated titles. This keeps users from opening several indistinguishable views of the same checkout.

## Scheduled local runs (accepted amendment, pending implementation)

The scheduler currently reuses the active local Workspace. Archiving it to clean up one run could archive unrelated Agent sessions. For [C47–C49](../audit/client.md#schedules-and-heartbeats), each local schedule run targeting a new Agent gets a distinct durable Workspace ID, even when another run or an ordinary Workspace already uses the directory. This exception belongs only to the scheduler. An Agent Heartbeat continues to target its existing Agent.

Persist the run ID and its owned Workspace ID together before creating the Agent. All siblings share one physical checkout, so edits and Git state are visible across runs. Opening a kept run selects its own Workspace and Agent by ID.

Archiving or recovering a run may archive only its owned record and Agent. Preserve the shared checkout, files, unrelated Agents and sibling records even after the last run closes. Leave existing records in place without automatic migration. A matching path, Branch or worktree kind alone grants no cleanup rights.

## Considered Options

- **Keep 1:N Workspaces per local checkout and auto-generate Workspace titles**: Left sibling workspaces sharing one directory, diff, and branch, making many worktrees across multiple projects hard to tell apart.
- **Keep optional manual Workspace alias alongside Branch name**: Adds a second naming layer on top of branch names and leaves `Title / Branch` display settings in place; fixed remote branch names remain identifiable by their branch name, PR title, and session tabs.

## Consequences

- Adding a Project creates 0 Workspaces by default (preserving PR/worktree-only workflows).
- Branch selection UIs (`BranchSwitcher` and New Workspace `checkout` pickers) omit branches already occupied on that Host, while New Workspace `branch-off` base pickers keep all branches available.
- Explicit `workspace.create` and ordinary History restore still reject duplicates on an occupied directory or Branch. Scheduled records confer no permission to bypass those checks.
- No migration or legacy compatibility code is kept for prior multi-workspace-per-branch records or standalone `workspace.title` fields.

## Regression fixtures and ownership

- **W-B.** The [Workspace owner](../audit/workspace.md) keeps ordinary duplicate rejection for Git and non-Git paths in W08. Allocate two managed directories concurrently through the public creation path and fail one store write. Verify only the failed allocation disappears. Open an external checkout with a separate Git directory through its real path and a Windows junction. After restart, both paths must identify the same checkout and neither may acquire disposal rights.
- **W-B2 follows W-B.** The same owner uses a synthetic scheduler caller to persist main and two kept runs with three IDs, two distinct run Agents and one checkout. Give both runs the same prompt. After restart, distinguish the two sidebar entries using existing run details such as start time or Agent ID. Select each entry and verify its Workspace ID, Agent and shared diff. With W-G, archive either entry from the sidebar and verify the other still opens.
- **W-G.** The archive owner archives run A with run B and an unrelated Agent on main active. Repeat through a path alias and close the last run. Check that sibling sessions, terminals, a dirty file and the Git registration survive. Inject a teardown failure and verify safe retry.
- **W-B2, W-G and C-I → C-J.** The [schedule owner](../audit/README.md) uses a disposable store and fake launch hooks. Interrupt before and after Agent association, restart twice and verify cleanup targets only an eligible owned record. Keep successful runs with automatic archive disabled. Fail launch and archive together and preserve both errors with the run ID.
