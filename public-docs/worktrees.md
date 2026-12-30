---
title: Git worktrees
description: Run agents in isolated git worktrees with setup hooks, scripts, and long-running services.
nav: Git worktrees
order: 11
category: Workspaces
---

# Git worktrees

Git worktrees are one kind of workspace.

A [workspace](/docs/workspaces) is the place where a task happens. When that workspace is backed by a git worktree, BySpace creates a separate directory on a separate branch so parallel agents never step on each other.

This page covers the git-specific details: where worktrees live, how branches are chosen, and how to configure setup hooks, scripts, terminals, and long-running services through `byspace.json`.

## Layout and workflow

Worktrees live under `$BYSPACE_HOME/worktrees/` by default, grouped by a hash of the source checkout path. You can change the base directory with `worktrees.root` in `config.json`. Each worktree gets a slug and a branch when its workspace is created.

```
~/.byspace/worktrees/
└── 1vnnm9k3/               # hash of source checkout path
    ├── tidy-fox/           # worktree slug
    └── bold-owl/
```

With a custom root, BySpace keeps the same hashed layout under that directory:

```json
{
  "worktrees": {
    "root": "/mnt/fast/byspace-worktrees"
  }
}
```

1. Create a workspace with worktree isolation; BySpace creates the worktree and runs your setup hooks
2. Launch one or more agents in that workspace
3. Review the diff against the base branch
4. Merge or archive the workspace. After you archive the last workspace using it, BySpace runs teardown and asks Git to remove the worktree.

Back up any local files you need before archiving. Git can remove ignored files such as `.env` along with the worktree. If Git refuses removal after the archive is saved or files remain, the workspace stays archived and BySpace reports the retained path. Inspect it before retrying cleanup.

## Create a worktree-backed workspace

The examples below use the current directory as the source checkout. Pass `--path ~/dev/my-app` to create the workspace from another checkout.

Branch off from a base branch:

```bash
byspace workspace create \
  --isolation worktree \
  --mode branch-off \
  --new-branch feature/auth \
  --worktree-slug feature-auth \
  --base origin/main
```

Use `origin/main` rather than `main`. BySpace fetches remote refs in the background, so the remote-tracking branch is current, while your local `main` is whatever you last pulled. An unqualified `main` resolves to that local branch first, and the worktree starts from stale history. Prefixing the remote names the fetched ref explicitly.

Check out an existing branch:

```bash
byspace workspace create \
  --isolation worktree \
  --mode checkout-branch \
  --branch feature/existing \
  --worktree-slug existing-copy
```

Or open a pull request in its own workspace:

```bash
byspace workspace create \
  --isolation worktree \
  --mode checkout-pr \
  --pr-number 2186
```

Add `--forge <name>` when BySpace cannot infer the forge from the source checkout.

## byspace.json

Drop a `byspace.json` in your repo root. BySpace reads it from the committed version of the base branch you picked, so uncommitted changes in other branches don't apply.

```json
{
  "worktree": {
    "setup": "npm ci",
    "teardown": "rm -rf .cache"
  },
  "scripts": {
    "test": { "command": "npm test" },
    "web": { "command": "npm run dev", "type": "service", "port": 3000 }
  }
}
```

## Setup and teardown

`setup` runs once after the worktree is created. A fresh worktree has no installed dependencies and no ignored files (like `.env`), so use setup to install and copy what you need. `teardown` runs during archive, before the directory is removed.

```json
{
  "worktree": {
    "setup": "npm ci\ncp \"$BYSPACE_SOURCE_CHECKOUT_PATH/.env\" .env\nnpm run db:migrate",
    "teardown": "npm run db:drop || true"
  }
}
```

Both fields accept a multiline shell script or an array of commands; commands run sequentially either way.

Commands run with the worktree as `cwd`. Use `$BYSPACE_SOURCE_CHECKOUT_PATH` to reach files in the original checkout (untracked config, local caches, etc).

## Scripts and services

`scripts` are named commands you can run inside a worktree on demand. Mark one as a _service_ and BySpace supervises it as a long-running process and assigns it a stable port you open directly.

Run them from the app, or manage them from automation with [`byspace script`](/docs/cli#workspace-scripts) and the [agent-facing CLI](/docs/agent-tools#reference).

### Plain scripts

```json
{
  "scripts": {
    "test": { "command": "npm test" },
    "lint": { "command": "npm run lint" },
    "generate": { "command": "npm run codegen" }
  }
}
```

### Services

```json
{
  "scripts": {
    "web": {
      "type": "service",
      "command": "npm run dev -- --port $BYSPACE_PORT",
      "port": 3000
    },
    "api": {
      "type": "service",
      "command": "npm run api -- --port $BYSPACE_PORT"
    }
  }
}
```

Omit `port` to let BySpace auto-assign one. Bind your process to `$BYSPACE_PORT` rather than hard-coding; each worktree gets a distinct port so multiple copies of the same service coexist.

### Dynamic port allocation

By default, BySpace asks the OS for an available ephemeral port. Configure a range globally in
`~/.byspace/config.json` or per project in `byspace.json`:

```json
// ~/.byspace/config.json
{
  "worktrees": {
    "servicePorts": { "range": "3000-4000" }
  }
}
```

```json
// byspace.json
{
  "worktree": {
    "servicePorts": { "range": "3000-4000" }
  }
}
```

The range is inclusive. A project `servicePorts` block replaces the global block. An explicit
service `port` always wins over either setting.

For an external allocator, configure `portScript` instead:

```json
{
  "worktree": {
    "servicePorts": { "portScript": "/usr/bin/portmake" }
  }
}
```

BySpace runs the executable in the workspace directory with four arguments: service name, workspace
ID, branch name, and worktree path. Since the script is executed directly without a shell, `portScript` must point to a real executable (such as a compiled binary or a script with a proper shebang line like `#!/bin/bash`) rather than an inline shell command or pipeline. If you need shell evaluation or pipelines, wrap them in a small executable script. A missing branch is passed as an empty string. The same values
are available as `BYSPACE_SCRIPTNAME`, `BYSPACE_WORKSPACE_ID`, `BYSPACE_BRANCH_NAME`, and
`BYSPACE_WORKTREE_PATH`. It must print one valid TCP port to stdout. `portScript` wins over `range` in
the same block. BySpace trusts the external allocator, so the returned port may already be in use, for
example by a service BySpace will attach to.

### Opening a service

A service binds its assigned port on the daemon's host. Open it directly:

```
http://localhost:<service-port>
```

The scripts button in the workspace shows the URL and copies it to the clipboard. To reach a service from another device, forward its port through a tunnel (see [connectivity](connectivity.md)).

### Service-to-service

Services launched from the same workspace receive the local addresses of all declared services. For example, the `web` process receives the following values.

```
PORT=3000                          # this service's port (also BYSPACE_PORT, WORKSPACE_SCRIPT_PORT)
BYSPACE_PORT=3000
BYSPACE_URL=http://localhost:3000
BYSPACE_SERVICE_API_PORT=51732
BYSPACE_SERVICE_API_URL=http://localhost:51732
BYSPACE_SERVICE_WEB_PORT=3000
BYSPACE_SERVICE_WEB_URL=http://localhost:3000
```

Use `$BYSPACE_SERVICE_API_URL` to reach the API from the frontend. BySpace uppercases service names, replaces each run of punctuation with `_`, and trims leading and trailing underscores. Names such as `web.app` and `web-app` collide and must be renamed before launch. A running peer keeps the stopped service's address reserved so it can reconnect after a restart.

## Terminals

Open terminals automatically when a worktree is created. Useful for tailing logs or leaving a REPL ready to go.

```json
{
  "worktree": {
    "terminals": [
      { "name": "logs", "command": "tail -f dev.log" },
      { "name": "shell", "command": "bash" }
    ]
  }
}
```

## Environment variables

Setup, teardown, scripts, and services all see:

- `$BYSPACE_SOURCE_CHECKOUT_PATH`, the original repo root
- `$BYSPACE_WORKTREE_PATH`, the worktree directory
- `$BYSPACE_BRANCH_NAME`, the worktree's branch

Services additionally get:

- `$PORT` / `$WORKSPACE_SCRIPT_PORT` / `$BYSPACE_PORT`, this service's assigned port
- `$BYSPACE_URL`, this service’s local URL
- `$BYSPACE_SERVICE_<NAME>_PORT` and `$BYSPACE_SERVICE_<NAME>_URL`, each service’s port and local URL
- `$HOST`, `127.0.0.1` for local-only daemons, `0.0.0.0` when the daemon binds all interfaces

Worktree setup assigns a separate base port as `$BYSPACE_WORKTREE_PORT`. Workspace terminals and teardown receive it when a base port is assigned to that worktree.

## Manage the workspace

```bash
byspace workspace ls
byspace run --workspace <workspace-id> "implement auth"
byspace workspace rename <workspace-id> "Auth rework"
byspace workspace archive <workspace-id>
```

For the common case, `byspace run --new-workspace worktree --worktree-mode branch-off --new-branch feature/auth --base origin/main "implement auth"` creates both the workspace and its first agent.
