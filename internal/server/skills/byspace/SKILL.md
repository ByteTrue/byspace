---
name: byspace
description: BySpace reference for managing projects, workspaces, workspace scripts, agents, terminals, schedules and heartbeats from inside a BySpace agent. Use when the user asks to start, delegate to, request review from, wait on, or organize other agents; to create or clean up workspaces and worktrees; to run a project's dev server; or to schedule recurring work.
---

# BySpace

BySpace is the daemon that launched you. You drive it with the `byspace` CLI, already on your
`PATH` and already pointing at the right host (`BYSPACE_HOME`, `BYSPACE_HOST`). The commands you
run are attributed to you through `BYSPACE_AGENT_ID`, so an agent you start knows who asked.

`byspace --help` and `byspace <command> --help` are the contract for flags and output. Read them
before a command you have not used; this file covers what help cannot: who owns what, which shape
of work to pick, and what not to do.

## Delegating

You can implement and test changes yourself, ask another Agent to review them, and
apply the feedback. Before launching, answering a question, or following up, read
[Delegating with BySpace](references/delegation.md) for Agent profiles, workspace
placement, receipts, permissions and verification.

For a one-time transfer use **byspace-handoff**. For a second opinion use
**byspace-advisor**; for independent plans from contrasting perspectives use
**byspace-committee**. You keep the decision in both advisory cases.

## Workspaces

With workspace management permission, you can also create the worktree first.
`byspace worktree create` prints the workspace ID and directory, separated by a tab.

```bash
byspace worktree create --cwd <repo> --mode branch-off --new-branch fix-x --base main fix-x
byspace worktree create --mode checkout-branch --branch existing-work
byspace worktree create --mode checkout-pr --pr-number 42
byspace worktree archive <branch-or-name> --cwd <repo>
byspace workspace archive <workspace-id>
```

Archiving a workspace archives the agents and terminals it owns. The local directory stays; a
BySpace worktree is removed once its last active workspace reference is gone. To clean up a merged
worktree, archive it through BySpace first (`byspace worktree archive` or `workspace archive`) so its
Workers stop and the managed directory can be removed; delete the git branch only after that. Do not
run raw `git worktree remove` on BySpace-owned worktrees first. When a CLI command fails, read and
report its error instead of reading BySpace source, daemon logs, or process tables unless the user asks for that diagnosis.

## Providers and models

Use `byspace provider ls` and `byspace provider models <provider>` to discover the current provider and model choices. Keep the provider name and model ID as listed; do not inspect BySpace source code or local catalog/config files for model names.

## Workspace scripts

Scripts are the `byspace.json` entries the project configures; BySpace runs them in a supervised
terminal, so a dev server survives and its port and health are reported.

```bash
byspace script ls [--cwd <path> | --workspace <id>]
byspace script start <name> [--cwd <path> | --workspace <id>]
byspace script stop <name> [--cwd <path> | --workspace <id>]
```

Prefer a configured script over starting the same server by hand: the user then sees it, and it
stops with the workspace.

## Terminals

```bash
byspace terminal ls [--cwd <path>]
byspace terminal create [--cwd <path>] [--workspace <id>] [--name <label>]
byspace terminal capture <terminal-id> [-S]
byspace terminal send <terminal-id> "text" [-l]
byspace terminal kill <terminal-id>
```

Use a terminal for something long-running the user should be able to watch, not for one-shot
commands you can run directly. `capture` reads the screen; `-S` adds scrollback.

## Schedules and heartbeats

Same cron engine, deliberately different shapes.

```bash
byspace schedule create --provider pi --cron "*/15 * * * *" "check the build"
byspace schedule ls | inspect <id> | logs <id> | pause <id> | resume <id> | run-once <id>
byspace schedule update <id> --cron "0 * * * *"
byspace schedule delete <id>

byspace heartbeat create --cron "*/15 * * * *" "check the build"
byspace heartbeat ls
byspace heartbeat delete <id>
```

A schedule starts a **new agent** on each run — use it when the recurring work should not carry
this conversation. A heartbeat prompts **you** — use it for reminders, babysitting a PR, or a
status check that should come back here. A heartbeat belongs to the agent that created it (the command defaults
to you); you cannot read or delete another agent's. Pause, resume, update, inspect, logs and run-once apply to
schedules only; to change a heartbeat, delete it and create a new one.

Recurring work that the user will want to see start from a clean context belongs in a schedule.

## Projects

```bash
byspace project ls
byspace project create [path]
byspace project rename <project-id> "<name>"
byspace project delete <project-id>
```

Deleting a project archives its workspaces and removes it from BySpace; it does not delete the
directory. For a local daemon `project create` defaults to the current directory; with a remote
host, always pass the path.

## Rules

- Never stop, restart, or reconfigure the daemon you are running inside. `byspace daemon stop`
  and `byspace restart` kill every agent here, including you. `byspace update` installs a new
  version and never restarts on its own: the daemon restarts into it only once nothing is busy, so
  it cannot interrupt your turn. Ask the user before any of them.
- Archive before delete. Archiving is reversible in the record; deleting an agent or workspace
  from the active list is not.
- Say the id. Every command that mutates something takes an id from a listing command; do not
  guess one.

For questions about BySpace itself — setup, configuration, connectivity, updates, logs — use the
**byspace-help** skill.
