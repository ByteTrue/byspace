---
name: byspace
description: BySpace reference for managing projects, workspaces, workspace scripts, agents, terminals, schedules and heartbeats from inside a BySpace agent. Use when the user asks to start, delegate to, wait on, or organize other agents; to create or clean up workspaces and worktrees; to run a project's dev server; or to schedule recurring work.
---

# BySpace

BySpace is the daemon that launched you. You drive it with the `byspace` CLI, already on your
`PATH` and already pointing at the right host (`BYSPACE_HOME`, `BYSPACE_HOST`). The commands you
run are attributed to you through `BYSPACE_AGENT_ID`, so an agent you start knows who asked.

`byspace --help` and `byspace <command> --help` are the contract for flags and output. Read them
before a command you have not used; this file covers what help cannot: who owns what, which shape
of work to pick, and what not to do.

## Delegating

```bash
byspace agent profile ls --json
byspace agent profile show --json "<id>"
byspace run -d --profile "<id>" "<prompt>"   # returns the new agent ID
byspace run --provider "<provider>/<model>" "<prompt>"
byspace run --provider "<provider>" --model "<model>" "<prompt>"
byspace inspect --json "$agent_id"
byspace logs --json --tail 20 "$agent_id"
byspace send --json --message-id "$message_id" "$agent_id" "Only change macOS."
byspace inspect --json --message-id "$message_id" "$agent_id"
byspace wait --json --message-id "$message_id" --timeout 30000 "$agent_id"
byspace stop --json "$agent_id"  # when asked to interrupt
```

Check the exit status of `agent profile ls --json`, `agent profile show --json` and `run -d --json`.
On failure they exit nonzero and write one JSON object with an `error` string to stdout.

Use the requested Agent profile or choose one by its notes. Confirm a unique ID or exact name.
Ask when the target is ambiguous. A profile supplies all launch settings, including creation-only
instructions. Use direct flags only for a separate choice of provider and model. Keep the entire
model ID, including any slashes. Continue existing work with `send`.

- Placement and parentage are separate. `--workspace <id>` puts the child in that workspace; it
  stays your subagent either way. Detach with `byspace detach --json ID` only on the user’s explicit request.
- Leave `-d` off when you need the answer in this turn, and the same for `byspace send --wait`.
  With `-d`, the daemon prompts you when the child finishes, errors, or needs permission — do not
  poll `byspace ls` to check on it. Agents take 10–30 minutes routinely; go do other work.
- `--output-schema` (JSON Schema object, or `@file`) makes the child answer with an object
  instead of prose. Only Codex and OpenCode honour it — another provider fails the create rather
  than answering in prose.

Before sending a correction, read the latest messages and pending requests. A send can interrupt
an active turn. Choose a fresh message ID for each follow-up and keep it. After a disconnect,
check its delivery with `inspect`. An accepted message is already dispatched. For pending or unknown
delivery, check the conversation before retrying. Reuse the exact ID and content for any retry.

Wait by message ID or by the turn ID from inspect. Waiting exits 0 only for a completed foreground
turn. Check `state` on other exits. Leave approvals to the user and check for an existing answer
before relaying a question. A timeout leaves work running. After a stop request, check the original
turn for cancellation. Verify background tasks and the actual changes before reporting delivery.

## Workspaces

Find the target before launching. Match the project root and projectId, then the workspace
id and workspaceDirectory. Check existing agents by workspaceId, cwd and title. Ask which
target the user means if multiple matches remain.

```bash
byspace project ls --json
byspace workspace ls --json
byspace ls --json
```

For an existing workspace, pass its exact ID. Omit `--cwd` to use that checkout. An explicit
`--cwd` overrides the directory. `--new-workspace worktree` starts a new branch at the source
checkout’s HEAD. Use `--new-branch` to choose the name and `--base` to start from another ref.
Choose one launch command and save the returned `agentId`, `workspaceId` and `cwd`.

```bash
byspace run -d --json --workspace <id> "<prompt>"
byspace run -d --json --cwd <repo> --new-workspace worktree --new-branch fix-x --base main "<prompt>"
```

With workspace management permission, you can also create the worktree first.
`byspace worktree create` prints the workspace ID and directory, separated by a tab.

```bash
byspace worktree create --cwd <repo> --mode branch-off --new-branch fix-x --base main fix-x
byspace worktree create --mode checkout-branch --branch existing-work
byspace worktree create --mode checkout-pr --pr-number 42
byspace workspace archive <workspace-id>
```

Archiving a workspace archives the agents and terminals it owns. The local directory stays; a
BySpace worktree is removed once its last active workspace reference is gone.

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

## Permissions

Before asking the user or following up, run `byspace inspect --json <agent-id>` again. Check
`pendingPermissions` for live requests and `recentInputs` for up to 24 direct messages and accepted
responses in order. An `actorAgentId` identifies an Agent answer. If message text is missing,
verify the original in logs. A resolved request may have been denied. Never ask it again.

Leave approvals and confirmations to the user. For a pending technical question from a
subagent or an Agent you explicitly adopted, you may answer from verifiable evidence with
`byspace permit allow <agent-id> <request-id> "<answer and source>"`. Check the request ID
and use the question's answer keys with `--input` before the IDs for structured answers.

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
