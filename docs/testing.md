# Testing

## Philosophy

Tests prove behavior, not structure. Every test should answer: "what user-visible or API-visible behavior does this verify?"

## Test-driven development

Work in vertical slices: one test, one implementation, repeat. Each test responds to what you learned from the previous cycle.

```
RIGHT (vertical):
  RED→GREEN: test1→impl1
  RED→GREEN: test2→impl2
  RED→GREEN: test3→impl3

WRONG (horizontal):
  RED:   test1, test2, test3, test4, test5
  GREEN: impl1, impl2, impl3, impl4, impl5
```

Writing all tests first then all implementation produces bad tests — you end up testing imagined behavior instead of actual behavior.

## Fallible user actions

Every user action that can fail must expose the complete operation state in the UI:

- **Pending:** show immediate progress and prevent accidental duplicate submissions.
- **Success:** show the requested result, or a clear success acknowledgement when the result is not otherwise visible.
- **Failure:** keep an actionable error visible in the same context until the user retries or dismisses it.

Logs, console output, and a reset button are not user feedback. Neither is a platform API unless it is verified on every supported platform: react-native-web's `Alert.alert()` was a no-op, so the Expo app showed some failures nowhere. Failures use rendered app UI such as the shared alert component or an error toast.

Every fallible action needs behavioral coverage for success and failure. RPC-backed UI should use an app Playwright test with a real browser, network, and daemon whenever feasible. The failure test must assert what the user can see and do after the failure, not an internal response, state field, or log line. Add distinct timeout or disconnect cases when they produce distinct recovery behavior.

## Determinism first

Tests must produce the same result every run:

- No conditional assertions or branching paths
- No reliance on timing, randomness, or network jitter
- No weak assertions (`toBeTruthy`, `toBeDefined`)
- Assert the full intended behavior, not fragments

```typescript
// Bad: conditional and weak
it("creates a tool call", async () => {
  const result = await createToolCall(input);
  if (result.ok) {
    expect(result.id).toBeDefined();
  }
});

// Good: deterministic and explicit
it("returns timeout error when provider times out", async () => {
  const result = await createToolCall(input);
  expect(result).toEqual({
    ok: false,
    error: { code: "PROVIDER_TIMEOUT", waitedMs: 30000 },
  });
});
```

## Flaky tests are a bug

Never remove a test because it's flaky. Find the variance source (time, randomness, race condition, shared state, non-deterministic output, environment drift) and fix it.

A regression test should fail on the original behaviour, not on a build error, a skipped setup or an unrelated timeout. Stop and join fixture workers before cleanup restores environment variables or removes temporary directories. Pass a clock or time zone to the code under test rather than mutating Go's process-wide local time.

Use the [regression check index](lessons.md) to find related cases.

## Real dependencies over mocks

Mocks are not the default. They require an explicit decision.

- **Database**: real test database, not a mock
- **APIs**: real APIs with test/sandbox credentials, not request mocks
- **File system**: temporary directory that gets cleaned up, not fs mocks

Ask: "will this still hold with real dependencies at runtime?" If no, don't mock.

### Use swappable adapters instead

When you need test isolation, design code so dependencies are injectable:

```typescript
interface EmailSender {
  send(to: string, body: string): Promise<void>;
}

// Production
const realSender: EmailSender = { send: sendgrid.send };

// Test: in-memory adapter
function createTestEmailSender() {
  const sent: Array<{ to: string; body: string }> = [];
  return {
    send: async (to: string, body: string) => {
      sent.push({ to, body });
    },
    sent,
  };
}
```

## End-to-end means end-to-end

When a test is labeled end-to-end, it calls the real service. No environment variable gates, no conditional skipping, no mocking the external dependency.

### Undeclared peer dependencies break the bundle

A package that imports something it only lists as a `peerDependency` resolves fine in this hoisted workspace, passes every test, and then throws `ERR_MODULE_NOT_FOUND` once bundled — killing the daemon at startup. That shipped twice from `@replit/codemirror-lang-*` grammars, which are interactive editor extensions published as if they were bare parsers.

`web/src/highlight/__tests__/dependency-closure.test.ts` walks the declared dependency closure reachable from `web/src/highlight` statically and runs with the unit tests. Prefer a `@lezer/*` grammar. When a language only ships inside an editor extension, vendor the grammar into `web/src/highlight/<lang>/` — see `svelte/`, `nix/`, and `csharp/`.

## Before debugging a failure, check the test reached its subject

A red e2e is a claim about the app only after the harness demonstrably got to the thing it
measures. Three failures in one session were all the harness, and each looked exactly like a
product bug:

- **`waitForFinish(...).status === "idle"` is not "the stream is over".** Idle means the provider
  finished reporting; the last rows are still crossing the socket. A step that cleared an event
  counter on idle and then asserted "the next action produced no events" counted the previous
  turn's tail. Settle on quiet (no new events for a few hundred ms) before clearing.
- **A hardcoded modifier key measures nothing on the other platform.** A helper pressed
  `Control+P` while the binding is `Cmd+P` on macOS, so the chord matched nothing and the spec
  reported "the shortcut does not open the picker" — for a shortcut that works. Use
  `ControlOrMeta`, and read the binding table before trusting a key that "does nothing".
- **A harness can be pointing at a daemon other than the one under test.** Failures that look
  like empty data may be a stale connection: the app boots from localStorage first, and a host
  record left by an earlier run on the same endpoint is kept rather than re-probed. Clear the
  store, and assert you are on the daemon you started (its `serverId`) before reading any
  assertion failure as a product fact.

Also check the path filter: a change that only touches docs or the specs themselves can leave the
filtered job `skipped`, so a green run proves nothing about the code you changed.

The general rule: when a test fails, the first question is "what did this actually observe?", not
"what is wrong with the code?".

## Test organization

- Collocate tests with implementation: `thing.ts` + `thing.test.ts`
- Extract complex setup into reusable helpers
- Test bodies should read like plain English
- Build a vocabulary of test helpers that make complex flows simple

### File naming

Vitest picks up tests by suffix. The suffix tells the runner which category it belongs to.

| Suffix              | What it is                                | Where it runs                                                                        |
| ------------------- | ----------------------------------------- | ------------------------------------------------------------------------------------ |
| `*.test.ts(x)`      | Unit test — pure, fast, no daemon         | `vitest run <file>` from the package (`cd web` for app tests)                        |
| `*.browser.test.ts` | App test that needs a real browser (DOM)  | `npm run test:browser` (Vitest browser mode, Playwright provider, headless Chromium) |
| `browser/*.spec.ts` | Desktop browser against a real daemon     | `npm run test:e2e` from `web/`                                                       |
| `compact/*.spec.ts` | Phone-sized browser against a real daemon | `npm run test:e2e:compact` from `web/`                                               |
| `*.real.spec.ts`    | Playwright spec that hits a real provider | `npm run test:e2e:real --workspace=@bytetrue/web`                                    |

Go tests are `*_test.go`, run by `go test ./...`. `scripts/*.test.mjs` are `node --test` contract checks, run by the CI contract step — not by Vitest, which excludes them because importing one executes its assertions. See [Running tests locally](#running-tests-locally).

Desktop Playwright specs live in `web/e2e/browser/`; flows that exercise the compact layout live in `web/e2e/compact/`. See [running one browser spec](development.md#running-one-browser-spec-locally) for project selection. Harness code the specs share lives in `web/e2e/support/`. App Playwright specs that hit real providers use `*.real.spec.ts` and run through `npm run test:e2e:real --workspace=@bytetrue/web`; the default browser project ignores that suffix so CI does not need provider credentials.

Live provider smoke tests belong in `*.real.spec.ts`, not `*.spec.ts`, even when guarded by environment variables. Default unit suites must use deterministic provider adapters/fakes so missing credits, auth outages, and upstream model drift do not block normal CI.

Codex MultiAgentV2 real tests use local Codex authentication rather than the OpenRouter-compatible test provider. OpenRouter does not accept Codex collaboration-history items on the parent follow-up request, so it cannot verify a complete native sub-agent turn.

### Locators

Match what an element is, and scope the match to where it lives.

- `getByRole("button", { name })` matches a **substring** of the accessible name unless you pass `exact: true`. `"Pi provider details"` also resolves `"My Pi Fork provider details"`, and Playwright fails with a strict-mode violation instead of picking one. An accessible-name match that is not the whole name needs `exact: true`.
- A page-wide text or role match that was unique stops being unique when a section moves onto a page that renders similar rows. Providers folding into the Agents page is the worked example: `getByText("Mock Load Test")` then matched both the provider row and the model picker's provider row. Reach for the row's own `testID` (`model-provider-mock`, `model-row-<provider>-<modelId>`) instead of the label, and after moving a section, re-check the page-level locators in every spec that opens the page it moved to.
- A strict-mode violation naming two elements is a real ambiguity, not a flake. It is deterministic, so retries will not clear it.

### Test setup

- Daemon: Go tests, `go test ./...` (or `npm run test:go`). Use `newIsolatedTestServer` (or set `BYSPACE_DISABLE_HOME_WORKSPACE=1`, as `newTunnelTestServer` does) in `internal/server` tests unless the test explicitly verifies Home/Chief workspace bootstrap. There is no JS test setup for the daemon — it left with the Node server.
- Go tests that create commits use the shared fixture identity (`setTestGitIdentity`) rather than the developer's global Git config. `internal/server`'s `TestMain` points `GIT_CONFIG_GLOBAL` at the null device and disables system config so missing fixture identity fails locally as it does in CI. For file-only Git fixtures, call `testutil.IsolateFileGit(t)` before running Git. Its temporary `XDG_CONFIG_HOME` keeps user ignore rules and attributes out of the fixture.
- The server and CLI Go test entrypoints use `internal/testutil` to clear inherited values for `BYSPACE_AGENT_CREDENTIAL`, `BYSPACE_AGENT_ID`, `BYSPACE_HOME`, `BYSPACE_HOST`, `BYSPACE_PASSWORD`, `OPENAI_API_KEY`, and `PI_*`. Fixtures that need a value opt in with `t.Setenv` or an explicit config entry.
- App: `web/vitest.config.ts` resolves modules the way the build does (`@/` to `web/src`) and swaps `@xterm/addon-ligatures` for a stub, since it reads Node's `diagnostics_channel` at import. `web/vitest.setup.ts` sets `__DEV__`, gives jsdom `matchMedia` and `requestAnimationFrame`, and records `@/platform/navigation` calls instead of mounting React Router. Stubbing there is for modules that have no meaningful Node behavior — not a license to mock app code. `*.browser.test.ts(x)` files run in Chromium (the `browser` project). Use `npm run test:web:unit` or `npm run test:web:related -- <files>` for Node-only `web/src/` changes.

## Running tests locally

Test suites in this repo are heavy. Running them in bulk freezes the machine, especially with multiple agents in parallel.

- Run only the file you changed from `web/`: `cd web && npx vitest run <path> --bail=1`
- **Never invoke Vitest without a path filter.** `web/vitest.config.ts` is the sole Vitest configuration; a bare `npx vitest` or `npx vitest list` collects every test in `web/` and imports every collected module.
- Never run `npm run test` for a whole workspace unless asked.
- For a broad sweep, redirect output to a scratch file outside the repo (or in `.dev/`) and read it after — do not pipe through `| tail -40` (which exits with `tail`'s status so failures exit 0). Playwright prints the pass count _after_ the failure count, so the last line of a red run reads `44 passed`. Read the summary lines, not the last one.
- Never re-run a suite another agent already reported green.
- For full-suite confidence, push to CI and check GitHub Actions.
- **Final parity verification gate:** for pairing/auth/host-link/tunnel/MCP parity work, `npm run verify:parity` is the explicit handoff gate after code-review fixes. It runs the build, static checks, audits, repo guards, targeted Go suites, web unit/browser tests, and the five pairing E2E specs, prints a single summary, and returns non-zero on the first failure unless `--keep-going` is passed. Use `--list` to inspect steps or `--only <pattern>` while iterating; review fixes must rerun the full gate rather than only the touched tests. If a local full-suite failure predates your change, confirm it on unmodified `main` and record the failing test instead of silently skipping it.
- Full local `npm run audit` is a diagnostic, not a handoff requirement. It compiles and runs the whole Go suite and is slow and load-sensitive. Keep `HEAD` and the working tree fixed for the whole run; `scripts/audit.mjs` compares start and end state and marks results invalid if a merge or edit happened meanwhile.
- On Windows, file-observation, checkout-diff and PTY echo tests have short deadlines and can miss them on a loaded machine. Before treating one as a regression, run the same selection against unmodified `main`; do not extend deadlines to make them pass. Pushed CI is authoritative.
- Never run the full Playwright E2E suite locally — defer whole-suite verification to CI. Targeted Playwright specs are allowed when you changed or need to prove that specific flow.
- App Playwright serves the built `web/dist` (build it first: `npm run build --workspace=@bytetrue/web`; global setup fails without it) and gives every Playwright worker its own isolated daemon and `BYSPACE_HOME`. Test-harness-only `BYSPACE_*` fixture names remain compatibility identifiers. **The isolation unit is the worker, not the spec file.** `playwright.config.ts` sets `fullyParallel: false`, so a file's tests stay together on one worker — but `workers` defaults to 1 locally, and one worker runs many spec files in sequence against the same daemon. A record an earlier file leaves behind is visible to every file after it on that worker; `projectOwnership` is what keeps that from mattering.
- Playwright specs that exercise only the daemon import `daemonTest` from the shared fixtures so they do not create a browser context or page.
- Helpers that create projects or workspaces own those records until cleanup. Their clients remove the daemon project on close, and the automatic `projectOwnership` fixture fails any test that leaks a project record. It diffs `listProjects()`, not `fetchWorkspaces()` — a project whose last workspace was archived has no workspace entry, so diffing workspaces reports it as clean. Deleting only the temporary directory is not cleanup. Agent helpers pass the intended `workspaceId` through to agent creation; they never infer ownership from `cwd`.
- **A sidebar project row's `data-testid` is keyed by the project _view key_, not the daemon project id.** For an equivalence view that is the project key, so passing the testid suffix to `removeProject` rejects and the leak hides behind `.catch(() => undefined)`. Use the `addProject`-then-read-`projectId` idiom in `empty-project-persists.spec.ts` to resolve the real id.
- Tests whose subject is daemon-global state, such as an empty history or daemon restart, start a dedicated host explicitly. Catalog specs can instead set a distinct `e2eWorkerIsolation` key to request a fresh sanctioned worker. Dedicated-provider specs validate their controlled executable, fixture files, and nonblank argv before any provider config write; they do not repair an outdated preset to make it pass. Filenames and directories describe product behavior, never execution order or isolation mechanics.
- The browser suite uses direct local daemon connections and does not start a relay.
- The app Playwright harness boots on Windows as well as POSIX. Spawn Node entrypoints through `process.execPath`, not `npx` or `node_modules/.bin` shims: Node refuses to spawn `.cmd` or `.bat` without `shell: true`, and shell mode concatenates argv without escaping and sends kill signals to `cmd.exe` instead of the real child.
- Teardown kills the process tree, because a Windows signal reaches only the direct child and leaves forked workers holding the listening port.
- Tunnel tests that open real TCP listeners skip on local Windows: Windows Firewall treats every temporary `go-build` test binary as a new inbound application, and some hosts prompt even for loopback listeners. CI still runs them. Set `BYSPACE_TCP_TESTS=1` to opt in locally; pure protocol and state tests always run.
- `execSync` runs through `cmd.exe` on Windows, which does not treat `'` as quoting. A single-quoted value either fails the command (`commit -m 'Initial commit'` → `pathspec 'commit''`) or, for a single word, is stored with the quotes (`git config user.name 'Test'` → `"'Test'"`). The second kind leaves no error, so it can sit in a green test indefinitely. Use double quotes inside the command.
- `go test ./internal/proc` enforces two hygiene guards: Windows-compiled packages must start children through `proc.Command`/`proc.CommandContext` (never raw `exec.Command`), and new conditional `runtime.GOOS` skips belong in platform-suffixed `*_test.go` files rather than a shared test file.
- Close a fixture's daemon client before deleting its directories. The daemon holds a native watcher on every fixture repo, and an open handle turns `rmdir` into `EBUSY: resource busy or locked`. `TEMP_CLEANUP_RETRIES` is sized for the handles the daemon has not dropped yet; a 5 x 100ms budget loses that race on several tests per batch.
- To identify a lingering Windows directory holder, run `powershell -NoProfile -File scripts/windows-dir-lock-holders.ps1 <path>` (add `-WatchSeconds 12` to catch short-lived holders). It prints PID, executable and command line using read-only handle inspection. Check what the process is before cleanup; never terminate an unrelated external service or a recycled PID. Only stop a process you started or can otherwise prove you own.
- Live GitHub specs create `byspacetmp-*` repositories in whatever account `gh` is logged into and delete them afterwards, so they need a token with the `delete_repo` scope, not just `gh auth login`. `canCreateGithubFixtures()` gates on the scope; without it the specs skip, because every run would leak a repository and enough leaks make `repo create` fail with "too many repositories, too quickly". CI has no `gh` auth and skips them. To skip them locally, point `GH_CONFIG_DIR` at an empty directory.
- A temporary repository must not outlive its run. Create it first and put every later step, the clone included, inside the `try` whose `finally` deletes it; `createTempGithubRepo` deletes the repository itself when its own setup fails after `repo create`. Give a hook or test that seeds one a timeout longer than the seeding: on a timeout the cleanup runs while the fixture is still being created, gets nothing to delete, and the fixture finishes afterwards. Global setup and teardown sweep up what slips through. Every repository name carries the run's id, and teardown deletes the run's own leftovers and their local clones. Setup deletes every `byspacetmp-*` repository and clone older than 30 minutes, which covers runs killed before their teardown; younger ones may belong to a run in progress.

### Native background jobs browser proof

`web/playwright.native-jobs.config.ts` is an opt-in browser suite with its own in-process Go
server and loopback OpenCode peer. It does not use the ordinary E2E global setup, a daemon binary,
provider CLIs, or account state. Run it only when browser testing is authorized.

Build the web assets and compile the controlled fixture first:

```sh
npm run build:daemon-web-ui
GOMAXPROCS=2 GOFLAGS=-p=1 GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -c -o .dev/native-jobs.test.exe ./internal/server
```

Set `BYSPACE_NATIVE_JOBS_TEST_BINARY` to that executable's absolute path and
`BYSPACE_NATIVE_JOBS_BROWSER_INDEX` to the built `internal/webui/dist/index.html` absolute path.
The runner validates both before spawning. From `web/`, run
`npm exec -- playwright test --config=playwright.native-jobs.config.ts`.
The fixture owns a temporary home and OS-assigned loopback ports and exits through a
runner-owned stop file. Do not substitute an existing daemon or a provider executable.

### Isolated performance baseline

Run `bash scripts/perf-baseline.sh` from the repository root (Git Bash on Windows), or dispatch **Isolated performance baseline** for a Linux smoke run. Both use one in-process test server and a loopback relay. Keep the machine awake for a soak; use a local or dedicated runner because hosted jobs have a time limit.

```bash
bash scripts/perf-baseline.sh -perf.duration=24h -perf.interval=30s -perf.files=10000
bash scripts/perf-baseline.sh -perf.duration=72h -perf.interval=30s -perf.files=10000
```

Each round runs 50 mock provider turns, reads the agent and 100-workspace directories and the latest 200 of 10,000 projected rows, checks Git status and a 100-file diff, then reconnects an encrypted client and fetches one row. The interval is a pause between rounds. Relay times include a fresh handshake through hello and a separate timeline RPC. These measure local server paths, not browser rendering or WAN latency.

Keep the JSONL under `.dev/perf/` with the commit and machine details. Round zero is warm-up. Compare p50 and p95 in microseconds on the same machine and fixture size; the default three measured rounds only check that the workload works. Resource samples cover the whole test process after GC and socket closure. Handles are open descriptors on Unix. The summary reports the difference between ending and starting window medians. Growth over 64 MiB RSS, 32 handles or 12 goroutines, or a nonzero final median of direct children, fails the run. Inspect the series to distinguish a plateau from a leak.

## Pull-request test routing

**Temporary Windows-first CI.** Pull requests and pushes to `main` use `.github/ci-paths.yml`. Go changes run all five Windows shards. Web changes keep app tests and all 16 browser shards. Workspace changes, including lockfile and CI routing edits, run all 27 daily jobs. Shared checks still use Ubuntu runners.

Manual `workflow_dispatch` and merge queue runs execute all 35 jobs. The eight jobs deferred from daily CI cover Linux Go tests, the race detector and native Apple Silicon tests. Before release, complete [full CI on the final commit](release.md#fixing-a-failed-release-build). When this exception ends, restore native coverage to the daily Go and workspace routes and review the workflow pin again.

Required matrix legs are declared as statically named jobs. Job-level `if` conditions let GitHub skip an unaffected leg without allocating a runner or losing the required-check name. When verifying a CI run for a change, confirm that the relevant jobs (`go-tests-windows`, `app-tests`, `playwright`) actually executed. A skipped or cancelled check leaves that work unverified.

Most small structural contract tests (`scripts/*.test.mjs`) run in the routing job without installing dependencies. Keep the two [protocol parity audit tests](go-parity-audit.md#协议模块解析) in a job that installs their dependencies.

## Agent authentication in tests

Agent providers handle their own auth. Do not add auth checks, environment variable gates, or conditional skips to tests. If auth fails, report it.

## Real providers live only in real-provider specs

Plain UI/daemon specs never boot a real agent CLI: they seed agents through the daemon's built-in mock provider (`createMockIdleAgent`), which is instant and immune to upstream CLI churn. A real CLI process belongs only in `*.real.spec.ts`, which CI runs on machines that install the CLIs. Development machines install no agent CLIs; when a plain spec hits a missing provider it fails fast with "Provider 'opencode' is not available" — that is the designed boundary, not a bug. CI is the baseline for test results; if a suite cannot run locally (missing provider), skip it locally rather than installing global CLIs.

Two specs deliberately keep real seeding in the plain suite (`archive-tab`, `worktree-restore`): they verify the real end-to-end archive/restore semantics that mock agents do not reproduce, matching upstream intent.

## Debugging with tests

Use the test as your debugging ground:

1. Add temporary logging to the code under test
2. Run the test, observe actual values
3. Trace the flow end-to-end through test output
4. Confirm each assumption with actual output
5. Remove logging when done

The test output is the source of truth, not your reading of the code.

## Design for testability

If code isn't testable, refactor it. Signs:

- You want to reach for a mock
- You can't inject a dependency
- You need to test private internals
- Setup requires too much global state

Aim for deep modules: small interface, deep implementation. Fewer methods = fewer tests needed, simpler params = simpler setup.

## Two test categories, no others

Every test in this repo lives in exactly one of these shapes:

1. **Unit tests with ports and adapters** — production code receives its real-world dependencies (DB, HTTP, CLI process, clock, randomness, filesystem, other modules) through an injected interface. Tests wire a typed in-memory fake colocated with the production module. **No `vi.mock`, `vi.hoisted`, `vi.spyOn` of own exports, JSDOM, `@testing-library` component mounting, RN test renderer, monkey-patched globals, or fake-server fixtures.** If a test needs any of those, the production module is missing a port — fix the seam, then write the test against a fake adapter. When porting code from reference repositories (such as Magpie), convert package-global `var` test hooks into explicit port/adapter structs rather than carrying over global overrides.
2. **Real end-to-end tests** — real daemon, real network, real browser (Playwright for app code) or a real isolated server instance (for daemon code). No JSDOM, no mocked transport.

Anything in between — component tests in JSDOM, vitest tests that mock the module under test, tests that assert on private state — is slop on its way out.

## Pairing and authorization tests

- Server-side admission/access tests use the isolated in-process server (`newIsolatedTestServer`) with real WebSocket/HTTP clients and temporary homes; owner IPC tests use the real Unix socket and platform-suffixed Windows pipe/DACL tests. Tailscale tests inject a fake interface network through `Options.GetTailscaleNetwork` or `DaemonListeners` rather than requiring Tailscale on the test host.
- Session-scope tests drive real scoped WebSocket sessions through inbound resource families and assert outbound event/directory filtering. Host-link tests use paired daemons and real relay/transport fakes for flow-control acknowledgments, limits, verified routes, revocation, E2EE/v3 offers, SSH and pipe transports; OS-specific transport cases live in platform-suffixed test files.
- Tunnel provider tests point `BYSPACE_CLOUDFLARED_PATH`/`BYSPACE_TAILSCALE_PATH` at fake executables and observe availability, URL/status parsing, lifecycle signals, abort/errors and Tailscale port reuse; exposure tests use a fake provider for readiness/final events/unregister cleanup; network tunnel tests use real TCP listeners for credit return and backpressure; workspace script tunnel tests use real script lifecycle and a fake provider.
- MCP Server tests exercise real `/mcp` HTTP requests through the MCP SDK, OAuth discovery/register/authorize/token flows, the full 40-tool catalog, permission filtering, parity with WebSocket handlers through shared command/query ports (success, failure, cancellation and reconnect), guards against simulated WS requests, broadcast capture and direct store bypasses, and `/_internal/mcp/agents` token issuance/auth/refusal/lifecycle/injection; credential persistence is checked on disk for hash-only storage and 0600 modes. Diagnostics tests assert redaction of offer/connect/invite/route secrets.
- Web unit tests cover the failure classifier, route ordering, automatic selection and pinning, refusal actions, multi-relay endpoint and pairing merge models, diagnostics redaction and host display facets; browser component tests for settings sections such as notifications, web push, host refusal, device access, connected hosts/clients, script tunnels, and connection failures use `createRoot` in browser mode. Host Relay settings, Web base URL, unified Connections ordering/pin/manual test/one-action relay route add, and Invite endpoint selection are covered by the Host settings Playwright E2E specs (`web/e2e/browser/settings-host-relay.spec.ts`, `settings-host-connections.spec.ts`, `pair-or-invite.spec.ts`) against a real daemon, including permission gates, load/error states, and endpoint-in-use warnings. Pairing/password browser E2E specs cover the full daemon handshake and refusal flows.
