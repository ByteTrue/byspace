# BySpace Development

BySpace's public command is `byspace`. New runtime state uses `$BYSPACE_HOME` (`~/.byspace` by default), and public daemon configuration variables use the `BYSPACE_*` prefix. Development-only script and benchmark variables retain their existing names.

## CI

CI and Docker runs cancel superseded runs on the same branch: a new push to `main` immediately cancels any in-flight run. When a run exists to verify a specific commit (a release bump, a fix under validation), do not push anything else to `main` — including docs-only commits — until it finishes; rerun via `gh workflow run CI --ref main` if a verification run gets cancelled by mistake.

Main pushes route through the same path filters as pull requests (`.github/ci-paths.yml`); only merge-group checks and manual dispatches run the full matrix unconditionally. A release bump commit touches `package.json`, so it always runs the full matrix as the release gate.

## Prerequisites

- Node.js LTS. Local Node versions are not pinned; CI selects its own test runtime.
- Corepack (install separately if your Node distribution omits it).

The root `packageManager` field selects npm. Use `node scripts/project-npm.mjs install` and
`node scripts/project-npm.mjs run <script>` for project commands. The launcher creates npm shims
in ignored `.dev/corepack` and prepends them to its child processes' PATH, including nested npm
scripts and version hooks. It does not change your global Node, npm, or shell PATH. Do not run
`corepack enable npm` without `--install-directory`: that would replace global npm shims.

CI uses the same launcher to add these shims to subsequent steps. Existing bare `npm` commands
below are also valid inside that environment; outside it, use the launcher prefix.

## Agent worktrees and ticket merges

When a coding subagent runs in an isolated worktree, link the source checkout's installed dependencies before it starts work:

```bash
node scripts/prepare-agent-worktree.mjs <worktree-path>
# or: BYSPACE_SOURCE_CHECKOUT_PATH=<source-checkout> npm run worktree:prepare -- <worktree-path>
```

The script reuses an existing private npm install or links compatible source dependencies without downloading packages. It checks the manifests, Node pin and lockfiles before linking. If setup rejects a stale install or an unexpected link, use a clean worktree with a private install. Never run npm ci through shared dependency links. AOT generation patches the compiler in memory so concurrent builds leave installed files alone. Keep the pre-commit checks enabled and never commit with `--no-verify`.

Merge a ticket branch into the current integration checkout with:

```bash
npm run merge:ticket -- <branch-or-unambiguous-substring> --message "Merge ticket ..."
```

It creates a `--no-ff` merge commit, reports conflicted files without cleaning up when a merge conflicts, and otherwise removes the branch's clean worktree and deletes the merged local branch. Keep shared overview docs (for example `docs/pairing-parity.md`) owned by the final cleanup ticket while tickets run in parallel, so concurrent branches do not fight over the same summary file.

## Running the dev server

```bash
npm run dev
```

This starts the Go dev daemon and Vite app from the current checkout together. The daemon uses
`.dev/byspace-home` on `127.0.0.1:6778`; the app is served at `http://localhost:8082`. Stop the
command with Ctrl+C to stop both processes. Use `npm run dev:daemon` or `npm run dev:app` when you
need to run one side by itself.

- `npm run dev:daemon` builds `./.dev/bin/byspace` and runs the daemon in development mode, so development-only providers such as Mock Load Test are available. Dev helpers set `BYSPACE_DEV_MODE=1`, which disables login startup registration, automatic update checks/downloads and idle auto-restart in the dev daemon; background fetch also skips repositories without an `origin` remote.
- `npm run dev:app` runs the web app (`web/`, Vite) and connects to the dev daemon configured by `BYSPACE_LISTEN` (default `127.0.0.1:6778`).

When a user asks to open or test the current checkout, use `npm run dev` and verify that its daemon uses this checkout's `.dev/byspace-home` and that its web app is served from this checkout. If a port is occupied, identify its process and checkout before reusing it; otherwise select free ports and pair the app with the matching daemon. The welcome screen means the web app has no connected daemon; a responding Vite page alone does not show that the branch is ready to test.

The launcher passes the current Git branch as `BYSPACE_DEV_BUILD_LABEL`, which the app shows in the titlebar row. Production builds leave it unset and show no label.

Keep `127.0.0.1:6777` for the packaged app and production-style `~/.byspace` state.

## Build outputs

Two roots, and nothing else gets a directory: `.dev/` holds everything a local build regenerates
(dev binaries in `.dev/bin/`, intermediate bundles in `.dev/build/`, test evidence in
`.dev/test-results/` and `.dev/vitest/`), `dist/` holds only what ships — zip, dmg, exe, CLI
binaries, `SHA256SUMS`. `build/` is packaging templates under Git; a build never writes
into it.

Two generated directories stay where their consumer requires them: `internal/webui/dist`
(`//go:embed`) and `web/dist` (Vite default, wrangler `assets`).
`make clean` clears the two roots and the embedded web assets, and leaves `.dev/byspace-home` alone.

## Worktree starting refs

A new worktree starts from the current branch's upstream, or the local branch when it has no
upstream. This keeps unpushed local commits out of new workspaces by default. The picker collapses
identical refs; divergent local or non-origin refs remain explicit, qualified choices.

The daemon sends the exact upstream ref because the remote and branch names cannot be inferred.
Worktrees retain that ref for comparisons and updates from base while exposing its branch name to
the UI. Merging into base requires a mutable local target: `origin/main` maps to local `main`, while
another remote fails closed until the worktree records an explicit local target. Older daemons omit
the optional field and retain the previous local-first behavior; older worktree metadata without the
exact ref also resolves through its stored branch name.

Worktrees inherit committed Git state only; uncommitted source-checkout changes are not copied.

## Worktree archive cleanup

Archiving starts immediately. Before teardown the daemon rechecks uncommitted work in the managed checkout, including untracked files. The CLI requires explicit `--force` for those changes. Restoring a removed worktree recreates the checkout from its branch; it cannot recover discarded edits.

The daemon stops owned processes and observation before removal. It also cancels provider catalog probes inside the checkout and waits for them to release their working directories. Probes for other checkouts keep running. Short retries cover handles still closing on Windows. Each destructive attempt checks ownership and active references. If a teardown command fails or an external program keeps the directory busy, the workspace stays archived and the result identifies the remaining directory and reason. No later deletion is scheduled: a user may reuse the path as soon as the archive returns.

## byspace.json service scripts

`worktree.setup` and `worktree.teardown` in `byspace.json` accept either a multiline shell script or an array
of commands. Both run sequentially.

Lifecycle commands run in the worktree through a stable script shell: `bash`
resolved from `PATH` on macOS/Linux, and PowerShell with `-NoProfile` on
Windows. They inherit the daemon environment plus BySpace's lifecycle variables;
login and interactive shell startup files are not loaded, and Bash's `BASH_ENV`
hook is unset. ACP single-string terminal commands use the same non-login Bash
behavior on macOS/Linux, but preserve their existing `cmd.exe /c` string semantics
on Windows. Service scripts are separate:
they launch in a terminal and receive the service environment described below.

Because the shell differs per platform, a lifecycle command that must run
everywhere cannot use POSIX-only syntax — `VAR=1 cmd` env prefixes, `$VAR`
expansion, `cp`/`rm`, or a `./scripts/*.sh` entrypoint all fail under PowerShell,
and `bash` is not guaranteed to exist on Windows. Put that logic in a Node script
that reads what it needs from `process.env` and invoke it as
`node ./scripts/<name>.mjs`. This repo's own setup does exactly that in
`scripts/seed-worktree-dev-state.mjs`.

```json
{
  "worktree": {
    "setup": "npm ci\ncp \"$BYSPACE_SOURCE_CHECKOUT_PATH/.env\" .env\nnpm run db:migrate",
    "teardown": "npm run db:drop || true"
  }
}
```

Every `scripts` entry with `"type": "service"` receives these environment variables:

| Variable                      | Value                                                                                                              |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `PORT`                        | The port this service should bind. Injected for every service script.                                              |
| `WORKSPACE_SCRIPT_PORT`       | Alias for `PORT`.                                                                                                  |
| `BYSPACE_PORT`                | Alias for `PORT`.                                                                                                  |
| `BYSPACE_SERVICE_<NAME>_PORT` | The port a declared peer service owns, so one script can find another. Survives peer restarts (stable allocation). |
| `HOST`                        | Bind host for the service process.                                                                                 |

`<NAME>` is normalized from the script name by uppercasing it, replacing each run of non-`A-Z0-9` characters with `_`, and trimming leading or trailing `_`. For example, `app-server` and `app.server` both normalize to `APP_SERVER`; that collision fails at spawn time with an actionable error. The `BYSPACE_SERVICE_*_PORT` and `BYSPACE_PORT` names are injected into every service.

Service ports use OS ephemeral allocation by default. Set `worktrees.servicePorts` in
`$BYSPACE_HOME/config.json`, or replace it for one project with `worktree.servicePorts` in
`byspace.json`. The block accepts an inclusive `range` such as `"3000-4000"` or a `portScript`
executable. Since `portScript` is executed directly without a shell, it must point to a real executable (e.g., a binary or a script with a proper shebang like `#!/bin/sh`) rather than an inline shell command or shell pipeline. For inline shell commands or pipelines, wrap them in a small script. `portScript` runs in the workspace directory with four arguments: service name,
workspace ID, branch name, and worktree path. A missing branch is passed as an empty string. The same
values are available as `BYSPACE_SCRIPTNAME`, `BYSPACE_WORKSPACE_ID`, `BYSPACE_BRANCH_NAME`, and
`BYSPACE_WORKTREE_PATH`. The script must print one valid TCP port. BySpace trusts the external allocator,
so the port may already be bound. `portScript` takes precedence when both values are present.

## Bundled daemon web UI

> The user-facing guide for this feature (reverse proxy, TLS, tunnels, security) lives at [public-docs/web-ui.md](../public-docs/web-ui.md). This section is the contributor/build reference: how the artifact is produced and bundled.

The daemon always serves its embedded web interface from the same HTTP server. There is no flag, environment variable or config key that turns it off, and no static-directory override for the daemon to take.

Opening that interface is separate from starting. `byspace web [link]` opens the running daemon's interface, optionally at a deep link, and the tray's "Open interface" does the same; starting never opens it.

Opening the daemon HTTP origin (for example `http://localhost:6777/`) serves the web app. The same HTTP server continues to serve `/api/*`, `/public/*`, and the WebSocket upgrade. Static files load without daemon bearer auth; API and WebSocket calls still enforce auth.

The served app auto-bootstraps a connection to the same origin, so opening `http://localhost:6777/` directly usually skips the Add Host step.

Build the artifact with:

```bash
make build-web
```

It runs `npm run build:daemon-web-ui`, which builds `web/` and copies `web/dist` into `internal/webui/dist` for the binary's `//go:embed`, precompressing `.html`, `.js`, `.css`, `.json`, `.svg`, and `.map` files as `.br` and `.gz`. It then deletes the raw copy of every JS file over 1 MB: `internal/webui` serves the compressed copy when the raw file is missing, and the raw copies are most of the binary's web weight.

`npm run build --workspace=@bytetrue/web` alone does not change what the daemon origin serves: the running binary answers from the UI embedded when it was compiled. Rebuilding `web/dist` and pressing reload shows the old page, which reads as a frontend change that "did nothing". Run `make build-web` (or `npm run build:daemon-web-ui`), then rebuild and restart the binary.

`npm run audit` runs browser conformance on a disposable same-origin E2E worker, not your dev daemon. Build the embedded UI before the executable; see [Disposable browser conformance](ad-hoc-daemon-testing.md#disposable-browser-conformance) for the isolated command, cleanup checks, and explicit operator-host option.

Measured size of the daemon web UI at v0.23.6 (`web/`), counting every file in the build; `gzip` and `brotli` count only the precompressed copies, so `raw` excludes them:

- raw: 13.29 MiB
- gzip: 3.31 MiB
- brotli: 2.87 MiB

What the binary embeds after `make build-web` drops the large raw JS is about 7.4 MiB. These grow with the app. `npm run build:daemon-web-ui` prints the current numbers on every run.

## Building the Go binary and validators

`web/` imports protocol (`@/protocol/*`), the daemon connection layer (`@/daemon/*`), and syntax highlighting (`@/highlight/*`) directly from `web/src/`, so there is no cross-workspace TypeScript build step.

```bash
npm run generate:validators                 # regenerate zod-aot outbound validators
make build                                  # the Go binary (gofmt -w formats Go; npm run format does not)
node ./scripts/dev-daemon.mjs --build-only  # the same build without make; worktree setup runs this
```

A stock Windows box has no `make`, so anything that runs during worktree setup must not require it.
`dev-daemon.mjs` tries `make build` first and falls back to the identical `go build` line; `--build-only`
stops there instead of starting the daemon.

When iterating locally:

- Changed `web/src/protocol/*`: `npm run typecheck`, `npm run build`, and `npm run dev:app` run `npm run generate:validators` automatically.
- Changed Go code: `make build` — the change is invisible to the CLI and the e2e suite until you rebuild.

## CLI reference

Use `npm run cli` to run this checkout's Go CLI (`.dev/bin/byspace`, built by `make build`). The script wraps the CLI with `scripts/dev-home.mjs`, so it automatically uses this checkout's `.dev/byspace-home` and dev daemon endpoint unless you pass an explicit override. The globally installed `byspace` binary is a release build, not this checkout — use `npm run cli` when you want to talk to the CLI you are editing.

The wrapper is also a target-selection trap: `dev-home.mjs` injects `BYSPACE_LISTEN=127.0.0.1:6778`, and `BYSPACE_LISTEN` outranks `BYSPACE_HOME` when the CLI picks a daemon. So `npm run cli -- ...` reaches the **dev** daemon even when the agent or workspace you are aiming at lives in the real `~/.byspace` on 6777, and the write lands on the wrong daemon as an orphan that never triggers. To target the packaged daemon, bypass the wrapper and set both explicitly:

```bash
BYSPACE_HOME="$HOME/.byspace" BYSPACE_LISTEN=127.0.0.1:6777 \
  byspace <command>
```

Setting only `BYSPACE_HOME` is not enough — `BYSPACE_LISTEN` still pulls the connection back to 6778.

### Never rewrite the production home to test something

The packaged daemon on `6777` is not only a local service. When BySpace drives a remote session, the
`~/.byspace` daemon's Relay endpoints are the paths that session may travel over. Saving a changed
Relay endpoint list or running `byspace onboard --relay-endpoint …` plus `daemon reload` can retarget
or remove the endpoint carrying that session, so the next reconnect has nowhere to land, the remote
client loses the host, and the work stops mid-task — including the assistant that made the change.
Relay endpoint changes apply on reload without a restart, and the config file being revertible does
not help until the endpoint is restored and re-applied.

Change production relay, tunnel, or listen settings only when you can afford to lose that session,
and say so before you start. To exercise a relay or pairing change, point the dev home at it instead:

```bash
npm run cli -- onboard --relay-endpoint wss://relay.example.net:8443   # writes .dev/byspace-home
npm run dev:daemon                                                     # 127.0.0.1:6778
```

Two details that bite in that flow: `--relay-endpoint` treats a bare `host:8443` as plaintext
(only port 443 implies TLS), so spell `wss://relay.example.net:8443` for TLS on another port; and
the dev home keeps whatever endpoint you add or enable there, so a dev daemon started later
reconnects to it.

Automation uses `byspace project create/ls/rename/delete`, `byspace workspace create/ls/rename/archive`, `byspace heartbeat create/delete`, and the full `byspace schedule` group. Heartbeats stay deliberately smaller than schedules: create and delete only. Detach remains an explicit user lifecycle action rather than an agent command. `byspace run --new-workspace local|worktree` composes workspace creation with agent creation. `byspace worktree create/ls/archive` provides direct worktree operations.

The `byspace chief` group manages the Chief assistant: `status`, `cron <list|add|delete|enable|disable|mute|unmute>`, `config <get|set>`, `heartbeat <status|run|pause|resume>`, `dream <status|run>`, `memory <show|sync>`, `skills`, `commands`, `session <list|main|switch|archive|unarchive>`, and `reload`. `config get` reads `$BYSPACE_HOME/config.json` without a daemon; `config set` goes through the daemon so validation and reload apply. `memory show` and `memory sync` work on the workspace files directly. The settable keys are `model`, `thinkingOptionId`, `modeId`, `timezone`, `timezoneMode`, `sessionTtlMinutes`, `heartbeat.enabled`, `heartbeat.intervalMins`, `dream.enabled`, `dream.intervalHours`, `dream.cron`, `dream.modelOverride`; anything else is refused before a request leaves the CLI.

An agent runs automation through the CLI like any other caller. `byspace heartbeat` and `byspace run` default their target to `BYSPACE_AGENT_ID`, which the daemon sets in the agent's own process environment, so a live session can schedule itself without looking its id up in `$BYSPACE_HOME/agents/*/*.json`.

```bash
npm run cli -- ls -a -g              # List all agents globally
npm run cli -- ls -a -g --json       # Same, as JSON
npm run cli -- inspect <id>          # Show detailed agent info
npm run cli -- logs <id>             # View agent timeline
npm run cli -- agent open <id>       # Focus an existing agent in BySpace Desktop
npm run cli -- daemon status         # Check daemon status
npm run cli -- clone owner/repo --dir ~/workspace # Clone GitHub repo and register project
```

Use the global `--host` option to point the CLI at a different daemon:

```bash
npm run cli -- --host localhost:6777 ls -a
npm run cli -- --host ssh://user@host ls -a
npm run cli -- --host 'pipe:///tmp/byspace.sock' ls -a
```

Set `BYSPACE_HOST` to use the same target across invocations. An explicit
`--host` overrides the environment variable.

In an SSH URI, the URL port is the SSH server port. The remote daemon defaults to `127.0.0.1:6777`; use `?daemonPort=6778` to override it. The transport runs non-interactively through the local OpenSSH client and never installs, starts, or configures the remote daemon. Named pipes use `pipe://` or a Windows `\\.\pipe\...` path. Pairing links and `relay://` URIs dial the Relay endpoint with the daemon key pinned and E2EE. User-facing setup and troubleshooting live in [public-docs/connectivity.md](../public-docs/connectivity.md#ssh).

Desktop integrations can focus an existing agent without creating one or
sending a message. Use `byspace://h/<server-id>/agent/<agent-id>`, or run
`byspace agent open <agent-id>`. The CLI reads the local daemon's server ID by
default; pass `--server <server-id>` when targeting another server.

## Agent state

Agent data lives at:

```
$BYSPACE_HOME/agents/{cwd-with-dashes}/{agent-id}.json
```

Find an agent by ID:

```bash
find $BYSPACE_HOME/agents -name "{agent-id}.json"
```

Find by content:

```bash
rg -l "some title text" $BYSPACE_HOME/agents/
```

The Chief workspace is `$BYSPACE_HOME/chief`, or `chief.workspace` when that is set. Its files and their
writers are listed in [data-model.md](data-model.md#chief-workspace).

## Provider session files

Get the session ID from the agent JSON (`persistence.sessionId`), then:

**Claude:**

```
~/.claude/projects/{cwd-with-dashes}/{session-id}.jsonl
```

**Codex:**

```
~/.codex/sessions/{YYYY}/{MM}/{DD}/rollout-{timestamp}-{session-id}.jsonl
```

## Running one browser spec locally

The desktop `browser` and phone-sized `compact` projects collect separate suites. From the repo root, run `npm run test:e2e:compact --workspace=@bytetrue/web` for the Pixel 7 browser profile. Pass `-- e2e/compact/core-flows.spec.ts -g "<title>"` to select one flow. Use `npm run test:e2e --workspace=@bytetrue/web -- e2e/browser/<spec>.spec.ts` for its desktop counterpart.

`npx playwright install` stalls on some machines, and the suite wants a video encoder it may never
have downloaded. Two env knobs make a single spec runnable there:

```bash
cd web
E2E_CHANNEL=chrome E2E_VIDEO=off npx playwright test e2e/browser/<spec>.spec.ts --project=browser
```

`E2E_CHANNEL` uses an installed Chrome or Edge instead of the downloaded Chromium; `E2E_VIDEO=off`
skips recording, which is what needs ffmpeg. Add `E2E_PRESERVE_HOME=1` to keep each isolated
daemon's temp home, with its `daemon.log` (the daemon's stderr); `E2E_PRINT_CONSOLE=1` prints the
browser console and the relay log on failure, which otherwise only exist as report attachments.

The e2e harness runs `.dev/bin/byspace.exe` on Windows and `.dev/bin/byspace` elsewhere. A Go change is
invisible to a local browser spec until that exact file is rebuilt — `go build -o .dev/bin/byspace` on
Windows silently leaves the stale `.exe` in place.

## Testing with browser MCP tools

Point Playwright MCP at the running web app. For root checkout dev, `npm run dev:app` reserves `http://localhost:8082`. For BySpace-managed worktree app services, use the service URL or port shown by BySpace for that worktree.

Do NOT use browser history (back/forward). Always navigate by clicking UI elements or using `browser_navigate` with the full URL — the app uses client-side routing and browser history breaks state.

A host-scoped settings route (`/settings/hosts/<id>/…`) shows only "Connect to this host…" until that host is the connected one. Pick the connected host under **Switch host** first.

The browse MCP drives your own Chrome through an extension, and its sandbox is not Playwright's. It has no `page.snapshot`: the page snapshot is `snapshot({ within: "body", interactive: true })`, also reachable as `browse.snapshot(...)`. `page.screenshot` needs a relative `path` or one in a private subdirectory; a path directly in a shared temporary directory such as `/tmp` is refused.

## App web deploys

`web/` builds a single-page app into `web/dist`; the build also renders
`public-docs/` and `CHANGELOG.md` into it (`scripts/build-public-docs.mjs`).
The hosted relay Worker (`workers/relay`, issue 073) serves it from the same
origin as the relay: stable on `app.byspace.cc.cd`, prerelease on
`app-beta.byspace.cc.cd`. The Deploy App workflow deploys the channel matching
each release tag; `npm run deploy:relay-go` and `npm run deploy:relay-go:beta`
do the same by hand. The Docker container serves the same build from the Go
relay.

## The Go relay Worker

`workers/relay` compiles `internal/relay` to wasm and runs it inside a Cloudflare
Durable Object (`byspace-relay-go` for stable `app.byspace.cc.cd`, `byspace-relay-go-beta` for beta `app-beta.byspace.cc.cd`).

```bash
cd workers/relay
npm run dev          # wrangler dev --local, rebuilds the wasm first
npm run deploy       # wrangler deploy — publishes byspace-relay-go
```

`npm run build` inside that directory is the two-step build: `workers-assets-gen`
writes the JS entry point that declares the Durable Object class, then the Go
compiler emits the wasm it loads. The class name `RelayRoom` appears in three
places that must agree — `main.go`, `wrangler.jsonc`, and `build.mjs`.

The wasm is 2.1 MiB gzipped, which is what keeps it inside the free plan's 3 MiB
limit; growing the relay's dependency graph matters for that reason alone. Do not
import `coder/websocket` into anything reachable from `workers/relay` — the
shared core in `internal/relay/protocol.go` exists so the wasm build never links
a socket library.

`go test ./...` does not see `workers/relay` (it is behind `js && wasm`), so CI
compiles it explicitly. A plain `go build ./workers/relay/` also drops a `relay`
binary in the repository root — pass `-o /dev/null`.

PWA install metadata lives in `web/public/manifest.json` and is linked
from `web/index.html`. Keep the install icons in `web/public/` so the build
serves them from stable root URLs.

Do not add service-worker caching casually. BySpace is a live control surface for
agents, and an aggressive service worker can strand installed users on stale web
code. If offline behavior becomes a product requirement, add it deliberately
with an update strategy and test the installed-app upgrade path.

## Typecheck

Always run typecheck after changes:

```bash
npm run typecheck
```

## Pairing and authorization verification

Pairing/access/host/tunnel/Tailscale/MCP Server/connection UX behavior is covered by focused Go and web tests during iteration. After code-review fixes, run the final parity gate (`npm run verify:parity`, with `--list` / `--only <pattern>` available while debugging): it builds the embedded web UI before compiling the daemon binary, then runs typecheck, lint, formatting, both audits, repo guards, targeted Go suites, web unit/browser tests, and all five pairing browser E2E specs, then prints one pass/fail summary.

The focused checks are:

- Go: `go test ./internal/server -run 'TestAccess|TestAdmission|TestDeviceAuth|TestSessionScope|TestHostLink|TestConnectedHosts|TestNetworkTunnel|TestTunnelExposure|TestBuiltinTunnel|TestWorkspaceScriptTunnel|TestDaemonTailscale|TestMCP|TestAgentMCP|TestDiagnostics'`, `go test ./internal/daemon -run 'TestInspectTailscale|TestDescribeListenStatus|TestPlanTailscale|TestDaemonListeners'`, `go test ./internal/cli -run 'TestHostCLI|TestCLIDials'`, and `go test ./internal/proc` for the Windows exec and test-OS-skip hygiene guards. The full targeted sweep is `go test ./internal/server ./internal/cli ./internal/daemon ./internal/store ./internal/terminal ./internal/e2ee ./internal/authz ./internal/proc`.
- Web: `cd web && npx vitest run src/mcp-server src/devices src/hosts src/runtime src/protocol src/types/host-connection.test.ts src/diagnostics`, plus browser component specs under `src/{devices,hosts,mcp-server,settings}/`. `npm run test:web:unit` runs all unit tests; use `npx vitest run --project browser <file>` for focused browser tests.
- E2E pairing/password specs live in `web/e2e/browser/` (`host-password-refusal`, `daemon-password-management`, `local-web-password`, `device-auth`, `pair-or-invite`). Build the embedded web UI with `npm run build:daemon-web-ui` and the daemon binary with `npm run build:daemon` first (Local Web E2E needs the UI embedded in the binary); run one spec file at a time as noted above.
- Parity guards: `npm run audit:go-parity` and `npm run audit:emit` must stay at 0 missing inbound/outbound fields and 0 inbound fields parsed but never used; see [parity audit prerequisites](go-parity-audit.md#协议模块解析). New RPCs require matching entries in `internal/authz/table.go` and `web/src/protocol/messages.ts`. `node --test` over the `scripts/*.test.mjs` contract list from `.github/workflows/ci.yml` covers the repo guards, including lifecycle and layout checks.
- Built-in tunnel providers are registered at daemon startup. Point `BYSPACE_CLOUDFLARED_PATH` or `BYSPACE_TAILSCALE_PATH` at a fake or installed executable to exercise them in dev and tests; provider availability/fix hints appear in `tunnel.providers.list`. Windows owner named-pipe tests are platform-suffixed and compile with the Windows build; Unix owner socket tests stay unchanged.
