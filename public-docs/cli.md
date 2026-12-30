---

title: CLI reference
description: "BySpace CLI reference: manage projects, workspaces, agents, scripts, schedules, daemons, and permissions from your terminal."
nav: CLI reference
order: 35
category: Orchestration

# CLI reference

The BySpace CLI lets you manage agents from your terminal. It's the same interface exposed by the daemon's API, so anything you can do in the app you can do from the command line.

> **Agent orchestration:** You can tell coding agents to use the BySpace CLI to spawn and manage other agents. BySpace recognizes the calling agent (`BYSPACE_AGENT_ID`), so a worker started by an agent becomes its subagent, in its workspace unless you name another.

## Quick reference

```bash
byspace run "fix the tests"            # Start an agent
byspace ls                             # List running agents
byspace attach <id>                    # Stream agent output
byspace send <id> "also fix linting"   # Send follow-up task
byspace logs <id>                      # View agent timeline
byspace stop <id>                      # Stop an agent
```

## Provider diagnostics

Ask the daemon to inspect the provider environment it actually uses:

```bash
byspace provider diagnostic claude
byspace provider diagnostic codex --json
byspace --host devbox:6777 provider diagnostic opencode
```

The diagnostic includes the configured command, daemon `PATH` and shell, matching binaries, resolved path, version, model count, and provider status. Use the global `--host` option for a remote daemon. This is the same diagnostic shown under **Settings → your host → Providers → provider → Diagnostic**.

## Account usage

List cached account reports on the selected Host and copy the exact report ID to inspect it.

```bash
byspace --host devbox:6777 usage ls
byspace --host devbox:6777 usage inspect <report-id> --json
```

Use `--server-id` to require a specific Host ID. `usage ls -q` prints report IDs only. `--json` prints an array for `ls` and a single report for `inspect`. A report can contain an unavailable status and a last successful sample. Failed commands exit with code 1 and include a `code` and `error` in JSON mode.

## Running agents

Use `byspace run` to start a new agent with a task:

```bash
byspace run "implement user authentication"
byspace run --provider codex "refactor the API layer"
byspace run --background "run the focused test suite"
byspace run --new-workspace worktree --worktree-mode branch-off --new-branch feature/x --base origin/main "implement feature X"
byspace run --workspace <workspace-id> "review the current diff"
byspace run --output-schema schema.json "extract release notes"
byspace run --output-schema '{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"]}' "summarize release notes"
```

From a human shell, a bare `byspace run` creates a new local workspace for the current directory. Use `--workspace <id>` to add the agent to an existing workspace, or `--new-workspace local|worktree` to explicitly create a separate workspace for the run.

For `run`, `terminal create`, `terminal ls`, and `schedule create`, a relative `--cwd` starts from the CLI's current directory. For a Host with a different directory layout, pass an absolute path on that Host.

Worktree creation accepts `--worktree-mode branch-off|checkout-branch|checkout-pr` plus the matching `--new-branch`/`--base`, `--branch`, or `--pr-number`/`--forge` options. Use `--worktree-slug` to choose the managed directory slug.

When an existing BySpace agent runs the same command, BySpace recognizes it through `BYSPACE_AGENT_ID`. Without explicit placement, the new agent becomes its subagent in the same workspace. `--workspace` can place that subagent elsewhere without changing its parent.

Use `--output-schema` to return only matching JSON output. You can pass a schema file path or an inline JSON schema object. This mode cannot be used with `--background`.

By default, `byspace run` waits for completion. Use `--background` to return immediately while the agent keeps running.

## Projects

Register the current directory as a project, then list the projects known to the daemon:

```bash
cd ~/dev/my-app
byspace project create
byspace project ls
```

Use the project ID from `byspace project ls` to rename, reset, or delete a project:

```bash
byspace project rename <project-id> "My app"
byspace project rename <project-id> --reset
byspace project delete <project-id>
```

`--reset` restores the name derived from the project directory. Deleting a project archives its active workspaces and removes the project from BySpace. It does not delete the project directory.

For a local daemon, `byspace project create [path]` defaults to the current directory and resolves relative paths on the CLI machine. When you use the global `--host` option or `BYSPACE_HOST`, provide a path that the target daemon can access:

```bash
byspace --host devbox:6777 project create /srv/repos/api
```

The remote daemon interprets that path on its own machine. See [Workspaces](/docs/workspaces) for how projects group working directories and sessions.

## Workspaces

Create a workspace independently when you want to prepare its files before starting an agent:

```bash
byspace workspace create --isolation local --path ~/dev/my-app --title main

byspace workspace create \
  --isolation worktree \
  --path ~/dev/my-app \
  --mode branch-off \
  --new-branch feature/auth \
  --worktree-slug feature-auth \
  --base origin/main

byspace workspace create \
  --isolation worktree \
  --path ~/dev/my-app \
  --mode checkout-branch \
  --branch feature/existing \
  --worktree-slug existing-copy

byspace workspace create \
  --isolation worktree \
  --path ~/dev/my-app \
  --mode checkout-pr \
  --pr-number 2186
```

Then list, use, rename, or archive it:

```bash
byspace workspace ls
byspace run --workspace <workspace-id> "implement authentication"
byspace workspace rename <workspace-id> "Auth rework"
byspace workspace rename <workspace-id> --reset   # back to the branch or directory name
byspace workspace archive <workspace-id>
```

If a managed worktree has uncommitted changes, archive stops before deleting them. Pass `--force` to `byspace workspace archive` or `byspace worktree archive` only if you are ready to discard those changes. If the directory remains after a successful archive, the CLI reports the path and reason.

Add `--forge <name>` to PR checkout when BySpace cannot infer the forge from the source checkout. See [Git worktrees](/docs/worktrees) for setup hooks and services.

## Terminals

Use the workspace ID when multiple workspaces share a directory:

```bash
byspace terminal create --workspace <workspace-id> --name Development
byspace terminal ls --workspace <workspace-id> --json
byspace terminal send-keys <terminal-id> -l "echo ready"
byspace terminal send-keys <terminal-id> Enter
byspace terminal capture <terminal-id>
byspace terminal kill <terminal-id>
```

Creation defaults to the workspace directory. Add `--cwd <absolute-path>` to change the process directory while keeping that workspace as the owner. Unknown and archived workspace IDs fail.

Without `--workspace`, creation opens the project at `--cwd` or the current directory and reuses its oldest active workspace. Listing without `--workspace` filters by `--cwd` or the current directory and can include multiple workspaces. `ls --all` lists every terminal on the host and cannot be combined with directory or workspace filters.

Create and list results include `id`, `name`, `cwd`, and `workspaceId`. Use `--json` for structured output and the global `--host` option to target another daemon.

## Workspace scripts

List, start, and stop the scripts configured in a workspace's `byspace.json` :

```bash
byspace script ls
byspace script start web
byspace script stop web
```

By default, BySpace selects the workspace whose directory is the current directory. Pass `--cwd <path>` to select a different directory, or `--workspace <workspace-id>` when a directory has multiple workspaces. Use the global `--host` option to target another daemon. These commands also accept standard output options such as `--json`.

The output includes each script's lifecycle and supervised terminal ID. Services also include their assigned port, proxy URL, and health. See [Git worktrees](/docs/worktrees#scripts-and-services) for `byspace.json` configuration.

## Listing agents

````bash
byspace ls                    # Non-archived agents in active workspaces
byspace ls -a                 # Also include archived agents
byspace ls -g                 # Non-archived agents across all workspaces
byspace ls -a -g --json       # All agents, including archived, as JSON```

## Streaming output

Use `byspace attach` to stream an agent's output in real-time:

```bash
byspace attach abc123   # Attach to agent (Ctrl+C to detach)
````

Agent IDs can be shortened, `abc` works if it's unambiguous.

## Sending messages

Send follow-up tasks to a running or idle agent:

Use the recipient's agent ID from `byspace ls`, or [copy it from the agent's tab](/docs/orchestration-workflows#send-a-prompt-to-another-agent).

```bash
byspace send <id> "now run the tests"
byspace send <id> --image screenshot.png "what's wrong here?"
byspace send <id> --no-wait "queue this task"
```

## Viewing logs

```bash
byspace logs <id>                  # Full timeline
byspace logs <id> -f               # Follow (streaming)
byspace logs <id> --tail 10        # Last 10 entries
byspace logs <id> --filter tools   # Only tool calls
```

## Waiting for agents

Block until an agent finishes its current task:

```bash
byspace wait <id>
byspace wait <id> --timeout 60   # 60 second timeout
```

Useful in scripts or when one agent needs to wait for another.

## Schedules

Run an agent on a cron schedule. The CLI also accepts simple cadence presets and compiles them to cron. See [Schedules from the CLI](/docs/schedules-cli) for the full reference.

```bash
byspace schedule create --every 30m --cwd ~/dev/my-app "Continue the refactor and leave a note."
byspace schedule ls
byspace schedule pause <id>
```

## Permissions

Agents may request permission for certain actions. Manage these from the CLI:

```bash
byspace permit ls                # List pending requests
byspace permit allow <id>        # Allow all pending for agent
byspace permit deny <id> --all   # Deny all pending
```

## Agent modes

Change an agent's operational mode (provider-specific):

```bash
byspace agent mode <id> --list   # Show available modes
byspace agent mode <id> bypass   # Set bypass mode
byspace agent mode <id> plan     # Set plan mode
byspace agent detach <id>        # Make a subagent top-level
```

Detaching is an explicit lifecycle action, not a creation flag. The agent keeps running; only its relationship to its parent changes.

## Daemon management

```bash
byspace                            # Run the daemon in this terminal; the executable is the daemon
byspace daemon start               # Make sure the daemon is running, then return
byspace daemon status              # Check status, including an update installed and waiting for a restart
byspace reload                     # Reload config.json (top-level alias)
byspace daemon reload              # Reload config.json
byspace restart                    # Restart now, without waiting for an idle moment (top-level alias)
byspace daemon stop                # Stop the daemon
byspace web [link]                 # Open the running daemon's web UI, optionally at a deep link
byspace update                     # Install the newest release for the running daemon
byspace update check               # Report what is available and install nothing
```

Running the executable is the daemon, so `byspace` and `byspace daemon start` produce the same process; the only difference between a laptop and a server is whether a tray is shown. Starting never opens the web UI. A second launch for the same home reports the running daemon's pid and address and exits.

Reload validates the whole file, applies runtime-safe changes, and reports `appliedPaths`, `restartRequiredPaths`, and `overrideControlledPaths`. A setting that needs a restart is scheduled for the next idle moment; human output says so, and names `byspace restart` for applying it now. Use `--json` or `--format yaml` for the structured result. Run `byspace --host <target> reload` to reload a remote daemon's own configuration file. An older host that does not support reload returns an update-host error.

`byspace onboard` writes a working configuration in one step: `--relay` enables the official Relay endpoint, `--relay-endpoint <address>` adds or updates a self-hosted endpoint and enables it, `--no-relay` disables every endpoint, and `--web-origin <url>` sets the canonical Web base URL that Pairing links open. Running it again with one flag changed updates that setting without replacing the rest of the Relay endpoint list.

An update installs the new executable and never restarts on its own: the daemon restarts into it as soon as nothing is busy. See [Updates](/docs/updates).

Use `BYSPACE_HOME` to run multiple isolated daemon instances.

## MCP Hub

```bash
byspace mcp-hub config           # Print the MCP server entry for this host's MCP Hub
byspace mcp-hub serve            # Run the MCP Hub as an MCP server over stdio
```

`config` prints the same entry as **Copy MCP server entry** in **Settings → your host → MCP Hub**, with a description of the capabilities that are on. `serve` is the command that entry runs: your agent starts it and talks MCP over stdin and stdout, so you don't run it by hand. Both read `BYSPACE_HOME` to find the Hub's settings. See [MCP Hub](/docs/mcp-hub).

## Connecting to a remote daemon

The global `--host` option accepts a host-port, `tcp://`, `ws://`/`wss://`, Unix socket, `pipe://`/Windows pipe, `ssh://` (username, SSH port, and `daemonPort`), or a Pairing link, the same `https://app.byspace.cc.cd/#offer=...` link the mobile app uses for QR pairing. Relay Pairing links (v2 or v3 `routeId` with `minimumSecurityMode`) connect through the Relay endpoint embedded in the link with the daemon key pinned and end-to-end encryption, so you can drive a daemon on another machine without exposing it to the network.

Get a Pairing link from the daemon you want to control:

```bash
byspace pair                  # prints one QR code and Pairing link per enabled Relay endpoint
byspace pair --no-qr          # prints only the links
byspace pair --relay home     # filters enabled Relay endpoints by label or address
```

Each enabled Relay endpoint produces its own Pairing link, carrying the daemon identity, that endpoint's address and TLS setting, and its label. `byspace pair` prints links for the daemon as it is configured and does not enable the relay. Relay is off for new installations: enable the official endpoint in **Settings → your host → Relay** or with `byspace onboard --relay`, or add a self-hosted endpoint with `byspace onboard --relay-endpoint <address>`. Relay pairing is end-to-end encrypted. See [Security](/docs/security).

Use it from anywhere:

```bash
byspace --host 'https://app.byspace.cc.cd/#offer=eyJ2IjoyLC...' ls
byspace --host "$OFFER_URL" run "fix the failing tests"
```

You can also set it once via `BYSPACE_HOST` instead of passing `--host` on every command. An explicit flag overrides the environment variable.

## Multi-agent workflows

The CLI is designed to be used by agents themselves. You can instruct an agent to spawn sub-agents for parallel work:

```bash
# Agent A spawns Agent B and waits for it
agent_id=$(byspace run --background --quiet --title api-agent "implement the API")
byspace wait "$agent_id"
byspace logs "$agent_id" --tail 5
```

Because Agent A's ID is present in the environment, Agent B is created as its subagent in the same workspace unless `--workspace` is specified.

Simple implement + verify loop:

```bash
# Requires jq
while true; do
  byspace run --provider codex "make the tests pass" >/dev/null

  verdict=$(byspace run --provider claude --output-schema '{"type":"object","properties":{"criteria_met":{"type":"boolean"}},"required":["criteria_met"],"additionalProperties":false}' "ensure tests all pass")
  if echo "$verdict" | jq -e '.criteria_met == true' >/dev/null; then
    echo "criteria met"
    break
  fi
done
```

This pattern enables hierarchical task decomposition, a lead agent can break down work, delegate to specialists, and synthesize results.

## Output formats

Most commands support multiple output formats for scripting:

```bash
byspace ls --json                # JSON output
byspace ls --format yaml         # YAML output
byspace ls -q                    # IDs only (quiet)
```

## Global options

- `--host <target>`, connect to a different daemon (`host:port`, `tcp://`, `ws(s)://`, Unix socket, `pipe://`, `ssh://`, or `https://app.byspace.cc.cd/#offer=...` for relay). See [Connecting to a remote daemon](#connecting-to-a-remote-daemon).
- `--json`, JSON output
- `-q, --quiet`, minimal output
- `--no-color`, disable colors
