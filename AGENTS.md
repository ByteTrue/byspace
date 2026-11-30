# AGENTS.md

BySpace is a desktop, mobile, and web app for monitoring and controlling your local AI coding agents from anywhere. Your dev environment, in your pocket. Connects directly to your actual development environment — your code stays on your machine.

**Supported agents:** Claude Code, Codex, OpenCode, and Pi (built in); any ACP-compatible agent (e.g. GitHub Copilot) connects through the provider catalog.

## Repository map

This is an npm workspace monorepo with a unified Go single binary:

- `main.go` — The unified entry point (launches the desktop tray host and Local Web when built without `-tags nogui`, and dispatches `serve`, `relay`, and all CLI subcommands)
- `internal/` — The Go daemon, CLI, desktop tray host (`internal/gui`), self-updater (`internal/selfupdate`), agent providers (`internal/agent`), workspace/git (`internal/workspace`), terminal, tunnel, and embedded web UI (`internal/webui`)
- `build/` — Native packaging templates (`build/darwin` for `BySpace.app` / `.dmg`, `build/windows` for PE icon/manifest resources)
- `workers/relay` — The Go relay compiled to WebAssembly and run as a Cloudflare Durable Object with WebSocket hibernation
- `web` — The web client (React, Vite, shadcn/ui): browser, installed PWA, and the Local Web UI opened by the desktop tray host. One tree under `web/src` with a single `@/` alias: `ui/` is vendored shadcn, `platform/` is the web stand-ins for the retired Expo app's React Native APIs, everything else is a feature directory. `scripts/web-layout.test.mjs` enforces the roles. Comments that say "the Expo app" or cite `archive/expo-app:packages/app/...` refer to that retired app; `git show archive/expo-app:packages/app/src/<path>` prints the original
- `packages/relay` — E2E encryption primitives
- `packages/protocol` — Wire schemas and shared protocol types
- `packages/client` — Daemon client library and SDK facade
- `packages/highlight` — Cross-package syntax highlighting
- `third_party/go-pty` — Pinned PTY library with the Windows ConPTY payload loader; read its README before upgrading
- `scripts/` — Build, release, dev-server and parity-guard scripts (`*.mjs`), with their `*.test.mjs` contract checks beside them
- `docker/` — Self-hosted web+relay container image; see [docs/docker.md](docs/docker.md)
- `assets/` — Logo and README mockups
- `public-docs/` — User-facing docs, rendered into the app's `/docs` routes by `scripts/build-public-docs.mjs`. Internal knowledge lives in `docs/` instead
- `.agents/skills/` — Release skills for the coding agent working in this repo. Not the skills the daemon ships to agents; those are `internal/server/skills/`

## Docs

`docs/` is the source of truth for system-level and process-level knowledge. **"The docs", "check the docs", or "check the X docs" always mean this directory — not the web.** Look here before fetching anything online; the docs capture gotchas and conventions you cannot derive from the code or external sources.

At the start of non-trivial work, list `docs/` and skim anything relevant to the task.

| Doc                                                                  | What's in it                                                                                                   |
| -------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------- |
| [docs/product.md](docs/product.md)                                   | What BySpace is, who it's for, where it's going                                                                |
| [docs/architecture.md](docs/architecture.md)                         | System design, package layering, WebSocket protocol, agent lifecycle, data flow                                |
| [docs/agent-lifecycle.md](docs/agent-lifecycle.md)                   | Agent states, parent/child relationships, archive semantics, tabs vs archive, subagents track                  |
| [docs/data-model.md](docs/data-model.md)                             | File-based JSON persistence, Zod schemas, atomic writes, no migrations                                         |
| [docs/glossary.md](docs/glossary.md)                                 | Authoritative terminology — UI label wins, no synonyms                                                         |
| [docs/coding-standards.md](docs/coding-standards.md)                 | Type hygiene, error handling, state design, React patterns, file organization                                  |
| [docs/design.md](docs/design.md)                                     | Design system — tokens, buttons, hierarchy, density, alignment rails, states, what's forbidden                 |
| [docs/forms.md](docs/forms.md)                                       | Form architecture — non-React form model, form kit, load-state gating; the schedule form is the golden example |
| [docs/hover.md](docs/hover.md)                                       | Hover — CSS `group-hover` reveals, the compact fallback, open menus, floating hover cards                      |
| [docs/menus.md](docs/menus.md)                                       | Menus — shadcn DropdownMenu/ContextMenu at the call site, item states, when a decision earns a submenu         |
| [docs/routing.md](docs/routing.md)                                   | Routes, the workspace layer kept under app-wide screens, startup restore, going to a workspace                 |
| [docs/file-icons.md](docs/file-icons.md)                             | Material icon theme integration for the file explorer                                                          |
| [docs/providers.md](docs/providers.md)                               | Adding a new agent provider end-to-end                                                                         |
| [docs/forge-providers.md](docs/forge-providers.md)                   | Adding a git forge: registry/manifest, drop-in checklist, self-host/GHES, the two facts tiers                  |
| [docs/custom-providers.md](docs/custom-providers.md)                 | Custom provider config: Z.AI, Alibaba/Qwen, ACP agents, profiles, custom binaries                              |
| [docs/development.md](docs/development.md)                           | Dev server, build sync gotchas, CLI reference, agent state, Playwright MCP                                     |
| [docs/rpc-namespacing.md](docs/rpc-namespacing.md)                   | WebSocket RPC naming convention — dotted namespaces and `.request`/`.response` pairs                           |
| [docs/protocol-compatibility.md](docs/protocol-compatibility.md)     | No version drift — app/daemon ship together; schema rules, features semantics, relay wire contract             |
| [docs/protocol-validation.md](docs/protocol-validation.md)           | zod-aot generated inbound WebSocket validation, patched compiler regressions, schema-purity rules              |
| [docs/permissions.md](docs/permissions.md)                           | Semantic daemon permissions, principals, credentials, pairing invitations, and Hub authority                   |
| [docs/terminal-performance.md](docs/terminal-performance.md)         | Terminal latency pipeline, coalescing/backpressure invariants, benchmark + perf spec usage                     |
| [docs/agent-stream-performance.md](docs/agent-stream-performance.md) | Assistant text pipeline — coalescing window, paced reveal, why arrival lumps are smoothed at render            |
| [docs/timeline-sync.md](docs/timeline-sync.md)                       | Chat delivery — live stream vs authoritative history, resume/resync invariants, why deltas never reach history |
| [docs/i18n.md](docs/i18n.md)                                         | UI translations — supported locales, where strings live, adding a key                                          |
| [docs/file-observation.md](docs/file-observation.md)                 | Recursive watcher ownership, Linux constraints, teardown invariants, and Parcel comparison                     |
| [docs/go-parity-audit.md](docs/go-parity-audit.md)                   | Go 版本对齐审计 — 四个检查各挡什么、基线守卫、出站审计的下钻与局限                                             |
| [docs/archive-parity.md](docs/archive-parity.md)                     | 已归档的 Node daemon — 在 tag v0.20.0 里怎么读、能回答什么、四个对齐守卫、何时可以删                           |
| [docs/testing.md](docs/testing.md)                                   | TDD workflow, determinism, real dependencies over mocks, test organization                                     |
| [docs/qa.md](docs/qa.md)                                             | QA evidence bar for pull requests — platform matrix, performance, UI proof                                     |
| [docs/explorer-sidebar.md](docs/explorer-sidebar.md)                 | Explorer sidebar and ordinary side-pane host contracts, lifecycle, placement, and routing preferences          |
| [docs/ad-hoc-daemon-testing.md](docs/ad-hoc-daemon-testing.md)       | Isolated in-process daemon test harness                                                                        |
| [docs/docker.md](docs/docker.md)                                     | Self-hosted web+relay container, TLS, plain-HTTP tradeoffs, running the daemon in your own container           |
| [docs/release.md](docs/release.md)                                   | Release playbook, draft releases, completion checklist                                                         |
| [docs/terminal-activity.md](docs/terminal-activity.md)               | Terminal activity indicators — source-agnostic tracker, agent hook reporting, adding a new hook provider       |
| [docs/agents/domain.md](docs/agents/domain.md)                       | Domain glossary and ADR layout for agent skills                                                                |
| [docs/agents/issue-tracker.md](docs/agents/issue-tracker.md)         | GitHub Issues tracker configuration for agent skills                                                           |
| [docs/agents/triage-labels.md](docs/agents/triage-labels.md)         | Canonical triage label names and lifecycle for agent skills                                                    |
| [SECURITY.md](SECURITY.md)                                           | Relay threat model, E2E encryption, DNS rebinding, agent auth                                                  |

### Writing docs

- **Integrate, don't append.** Find the doc that owns the subject and rewrite the part that is now wrong. The standard failure is finishing a task and adding a paragraph to the bottom of the closest-looking doc; ten tasks later the doc is a pile of paragraphs in discovery order.
- **Don't document logic.** Prose that restates code drifts from the code and loses. Write down what the code can't tell you: why something is shaped the way it is, the gotcha that cost an afternoon, conventions nothing enforces, constraints that span packages or versions. If a reader could get it in two minutes by opening the file, cut it.
- **One fact, one doc.** Every other mention is a link. If you are about to write the same paragraph in two docs, one of them is a link.
- **Respect the layers.** `CONTRIBUTING.md` and this file name things and link out. Activity docs like `docs/qa.md` and `docs/testing.md` set the bar for a kind of work. Subject docs like `docs/hover.md` own one thing completely. A layer never re-explains the one below it.
- **One subject per doc.** If the subject doesn't fit in a sentence, split the doc. A section per provider, vendor, or platform is a table plus one worked example.
- **Delete.** Obsolete sections go. Prefer a `web/src/thing.ts:120` reference over a pasted block.
- **New doc?** Add a row to the table above and link it from the docs that should send readers there.
- Code-level facts belong in comments next to the code, not here.

### Doc voice

Plain and short. Second person. State the rule, then the reason when the reason isn't obvious. Match the doc you're editing.

Do not:

- Write a sentence to land a point. "It's not X, it's Y", "That's not a Z, that's a W", and every other setup-and-punchline shape.
- Add a clause that only asserts importance: "and that matters", "which is what keeps it working", "this is critical".
- Use "honest", "robust", "seamless", "powerful", "simply", "just", "delightful".
- Restate something you already said, in different words, for emphasis.
- Hedge with "generally", "typically", or "you may want to" when the answer is "do this".
- Clear your throat: "It's worth noting that", "In order to", "This section covers".

## Quick start

```bash
npm run dev:daemon                   # Start the Go dev daemon (runs make build first)
npm run dev:app                      # Start the web app (web/, Vite on 8082) against the dev daemon
npm run cli -- ls -a -g              # List all agents
npm run cli -- daemon status         # Check daemon status
npm run test:go                      # Go tests
npm run typecheck                    # Always run after changes
npm run lint                         # Always run after changes
npm run format                       # Auto-format with Biome
npm run format:check                 # Check formatting without writing
```

Repo dev commands use checkout-local state by default. In this checkout, `BYSPACE_HOME` resolves to `.dev/byspace-home`, and `npm run cli -- ...` targets that same dev home automatically. The packaged desktop app and production-style daemon use `~/.byspace` on port `6777`; repo development uses port `6778`.

See [docs/development.md](docs/development.md) for full setup, build sync requirements, and debugging.

## Release branches

When the user says "this goes to next", create or
retarget the PR to `next` and preserve that destination through delivery. Follow
[release branch discipline](docs/release.md#release-branch-discipline) for creating
and updating `next`, integrating it after a release, and releasing a hotfix from a tag.

## Critical rules

- **NEVER restart the BySpace daemon on port 6777 without permission** — it manages running agents. If you're an agent, restarting it can kill your own process.
- **NEVER change the production home's relay, tunnel, or listen config** (`byspace onboard --relay-endpoint`, `daemon reload` that applies it) while a session is running over it. The `~/.byspace` daemon's relay endpoint is the path a remote session travels over; rewriting it strands the client and stops the work mid-task, including your own. Test relay and pairing changes on `.dev/byspace-home` (`npm run cli -- onboard …`, `npm run dev:daemon`). See [docs/development.md](docs/development.md#never-rewrite-the-production-home-to-test-something).
- **Never start a BySpace daemon to reproduce or isolate something.** `byspace daemon start --home <tmp> --port <n>` is not isolated — it ends up binding 6777 and crash-loops the real supervisor. Use the in-process harness in [docs/ad-hoc-daemon-testing.md](docs/ad-hoc-daemon-testing.md) or a Vitest run. The dev daemon is the sanctioned end-to-end path: `npm run dev:daemon` binds `127.0.0.1:6778` against `.dev/byspace-home`; see [docs/ad-hoc-daemon-testing.md](docs/ad-hoc-daemon-testing.md).
- **Execute large multi-package removal/refactor batches in the main session, not a subagent.** Hand this kind of batch to a child session and it drifts; follow the batch step by step, verifying incrementally. Subagents are fine for exploration, fact-finding, and focused review — dispatch them when useful; this rule is about batch execution drifting, not a general ban on subagents.
- **NEVER assume a timeout means the service needs restarting** — timeouts can be transient.
- **NEVER add auth checks to tests** — agent providers handle their own auth.
- **Before changing app routes, startup routing, remembered workspace restore, or active workspace selection, read [docs/routing.md](docs/routing.md).**
- **NEVER run the JS test suites locally.** The Vitest suites are heavy and will freeze the machine, especially if multiple agents run them in parallel. Go's full suite runs through `npm run audit` below. Rules:
  - Run only the specific test file you changed: `npx vitest run <file> --bail=1`
  - **NEVER invoke Vitest from the repo root without a path filter.** The root `vitest.config.ts` is shared by the packages that have no config of their own, so a bare `npx vitest` or `npx vitest list` collects the entire repo — and collecting imports the modules. It excludes `web/`, which has its own config: run the app's tests from `web/` (`cd web && npx vitest run <file>`).
  - Never run `npm run test` for an entire workspace unless explicitly asked.
  - If you must run a broad suite, pipe output to a file and read it afterward: `npx vitest run <file> --bail=1 > /tmp/test-output.txt 2>&1` then read the file.
  - Never re-run a test suite that another agent already ran and reported green — trust the result.
  - For full suite verification, push to CI and check GitHub Actions instead.
- **Run the checks for the language you changed: `npm run typecheck` and `npm run lint` after JS/TS changes, and `gofmt -w` after Go changes.**
- **Before handing back Go work, run `npm run audit`.** It chains the four checks that catch what unit tests miss: `go test ./...`, inbound field parity, outbound field parity, and real-browser conformance. Each one guards a different failure mode — a field the daemon does not parse, a field it does not send, and a payload that is sent but invalid. `--no-browser` skips the browser step when no daemon is running. 详见 `docs/go-parity-audit.md`。
- **Build workspace packages before diagnosing cross-package type errors.** This repo consumes generated declarations across workspaces. If typecheck fails in a package that depends on another workspace, rebuild the owning stack first so `dist` declarations are current:
  - `npm run build:client` — rebuild protocol and client declarations.
  - `npm run build:relay` — rebuild the relay package's declarations.
  - Do not patch inferred callback parameters or add local duplicate types just to silence stale declaration errors.
- **Go code is built with `make build`.** It produces `./.dev/bin/byspace`, which the e2e suite and `npm run cli` both use, so a Go change is invisible until you rebuild. `gofmt -w` is the Go formatter — `npm run format` only handles JS/TS.
- **Spawn subprocesses in Go with `internal/proc.Command` (`proc.Command` / `proc.CommandContext`), never `os/exec.Command`.** In Windows GUI builds (`-H windowsgui`), raw `exec.Command` flashes a console window; `internal/proc/no_raw_exec_test.go` enforces this across `internal/`.
- **Run `npm run format` before committing.** This repo uses Biome for formatting. Do not manually fix formatting — let the formatter handle it.
- **Always use npm scripts for linting and formatting.** Do not run tools directly with `npx eslint`, `npx oxfmt`, `npx oxlint`, or package-local binaries. For targeted checks, pass file paths through the npm script:
  - `npm run lint -- web/src/agent-stream/message.tsx`
  - `npm run format:files -- AGENTS.md web/src/agent-stream/message.tsx`
- **No version compatibility. App and daemon ship together.** Read [docs/protocol-compatibility.md](docs/protocol-compatibility.md) before touching `packages/protocol`. The short version:
  - Change both sides in the same commit. Removing fields, narrowing types, and requiring fields are all allowed. No COMPAT shims, no legacy wire names, no feature gates for old hosts.
  - **After editing `packages/protocol`, run `npm run build:client` first** so `zod-aot` validators (`ws-outbound.aot.ts`) and cross-workspace `.d.ts` declarations regenerate before running `typecheck` or `audit`.
  - Wire schemas stay pure — no `.transform()`, `.catch()`, or `.preprocess()`. `server_info.features` carries runtime state (webPush keys, service-install support, tunnel opt-in) and catalogs (`agentRoleNames`), never version detection.
  - **New RPCs use dotted namespaces with direction suffixes.** Follow [docs/rpc-namespacing.md](docs/rpc-namespacing.md): `domain.provider.operation.request` pairs with `domain.provider.operation.response`. Existing flat RPC names will migrate over time; don't add new ones.

## Platform gating

The app is a web app (browser and installed PWA, including Local Web opened by the desktop tray host). There
are no platform gates: write plain web code. Use `useIsCompactFormFactor()` from
`@/constants/layout` for layout decisions — sidebar overlay vs pinned, modal vs full screen,
single-panel vs split. For development-only code use the `__DEV__` global, which
`web/vite.config.ts` defines and `web/src/env.d.ts` declares.

### Rules

- **NEVER use raw DOM APIs in a module that can be imported outside a browser.** A DOM
  call at module scope breaks non-browser importers (the e2e harness and unit tests import
  `web/src` modules in Node).
- **Hover-to-show UI is CSS.** Reveal kebabs and action buttons with Tailwind `group-hover` (in the
  sidebar, shadcn's `SidebarMenuAction showOnHover`), and show them always on compact layouts.
  Pointer-enter handlers are for code that must know about hover, never the only way to a control.
  [docs/hover.md](docs/hover.md) owns this pattern.
- **Use breakpoints for layout decisions** (`useIsCompactFormFactor()`), not the user agent.

## Debugging

Find the complete daemon logs and traces in `$BYSPACE_HOME/daemon.log`.

## Agent skills

### Issue tracker

Issues live in this repo's GitHub Issues (`ByteTrue/byspace`), via the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five canonical triage roles use their default names (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`). See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` at the repo root and ADRs under `docs/adr/`. See `docs/agents/domain.md`.
