# AGENTS.md

BySpace is a desktop, mobile, and web app for monitoring and controlling your local AI coding agents from anywhere. Your dev environment, in your pocket. Connects directly to your actual development environment — your code stays on your machine.

**Supported agents:** Claude Code, Codex, OpenCode, and Pi (built in); any ACP-compatible agent (e.g. GitHub Copilot) connects through the provider catalog.

## Repository map

This is an npm workspace monorepo with a unified Go single binary:

- `main.go` — The unified entry point: running the executable is the daemon (it shows a tray on a desktop session), and it dispatches `relay` and all CLI subcommands
- `internal/` — The Go daemon, CLI, tray (`internal/tray`), release lookup, install primitives and the Windows install prompt (`internal/selfupdate`), agent providers (`internal/agent`), workspace/git (`internal/workspace`), terminal, network tunnels and built-in tunnel providers (Cloudflare Tunnel/Tailscale Funnel), owner IPC (Unix socket / Windows owner-only named pipe), and embedded web UI (`internal/webui`)
- `build/` — Native packaging templates (`build/darwin` for `BySpace.app` / `.dmg`, `build/windows` for PE icon/manifest resources)
- `workers/relay` — The Go relay compiled to WebAssembly and run as a Cloudflare Durable Object with WebSocket hibernation
- `web` — The web app (React, Vite, shadcn/ui): browser, installed PWA, and the Local Web UI the daemon serves and the tray opens. One tree under `web/src` with a single `@/` alias: `ui/` is vendored shadcn, `platform/` is the web stand-ins for platform APIs, `protocol/` holds wire schemas and shared protocol types, `daemon/` holds the app's connection to a daemon and the E2EE relay transport, `highlight/` holds syntax highlighting, and everything else is a feature directory. `scripts/web-layout.test.mjs` enforces the roles.
- `sdk/` — Private, locally packable TypeScript client for a direct Host connection. Uses the Web app’s daemon transport and protocol. See [the SDK guide](sdk/README.md).
- `third_party/go-pty` — Pinned PTY library with the Windows ConPTY payload loader; read its README before upgrading
- `scripts/` — Build, release, dev-server and parity-guard scripts (`*.mjs`), with their `*.test.mjs` contract checks beside them. Two of those checks run in CI and keep the lifecycle converged: `scripts/lifecycle-ownership.test.mjs` fails when update, restart or start logic appears outside the daemon side, and `scripts/lifecycle-entrypoints.test.mjs` fails when a door of a lifecycle verb does anything but trigger the daemon
- `docker/` — Self-hosted web+relay container image; see [docs/docker.md](docs/docker.md)
- `assets/` — Logo and README mockups
- `public-docs/` — User-facing docs, rendered into the app's `/docs` routes by `scripts/build-public-docs.mjs`. Internal knowledge lives in `docs/` instead
- `prototype/` — Isolated design and protocol experiments; each prototype documents its evidence and production boundaries. Not part of the runtime build
- `.agents/skills/` — Release skills for the coding agent working in this repo. Not the skills the daemon ships to agents; those are `internal/skills/`

## Docs

`docs/` is the source of truth for system-level and process-level knowledge. **"The docs", "check the docs", or "check the X docs" always mean this directory — not the web.** Look here before fetching anything online; the docs capture gotchas and conventions you cannot derive from the code or external sources.

At the start of non-trivial work, list `docs/` and skim anything relevant to the task.

| Doc                                                                                                           | What's in it                                                                                                                                                 |
| ------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| [docs/product.md](docs/product.md)                                                                            | What BySpace is, who it's for, where it's going                                                                                                              |
| [docs/architecture.md](docs/architecture.md)                                                                  | System design, package layering, WebSocket protocol, agent lifecycle, data flow                                                                              |
| [docs/audit/README.md](docs/audit/README.md)                                                                  | Before alignment work, check [scope and preservation decisions](docs/audit/README.md#decisions-and-prior-work), then the evidence and delivery queue         |
| [Workspace](docs/audit/workspace.md), [Agents](docs/audit/agents.md), [Client](docs/audit/client.md)          | Product behavior tables in the audit index                                                                                                                   |
| [Screens](docs/audit/surfaces.md), [Interfaces](docs/audit/interfaces.md), [Coverage](docs/audit/coverage.md) | Screen, automation and reference inventory tables                                                                                                            |
| [Owners](docs/audit/owners.md), [Engineering](docs/audit/engineering.md), [Chief](docs/audit/chief.md)        | Runtime, engineering and personal agent evidence                                                                                                             |
| [docs/architecture-audit.md](docs/architecture-audit.md)                                                      | Architecture decisions, baseline measurements and implementation tickets                                                                                     |
| [docs/lessons.md](docs/lessons.md)                                                                            | Regression checks by symptom                                                                                                                                 |
| [docs/agent-lifecycle.md](docs/agent-lifecycle.md)                                                            | Agent states, parent/child relationships, archive semantics, tabs vs archive, subagents track                                                                |
| [docs/data-model.md](docs/data-model.md)                                                                      | File-based JSON persistence, Zod schemas, atomic writes, no migrations                                                                                       |
| [docs/glossary.md](docs/glossary.md)                                                                          | Authoritative terminology — UI label wins, no synonyms                                                                                                       |
| [docs/coding-standards.md](docs/coding-standards.md)                                                          | Type hygiene, error handling, state design, React patterns, file organization, doc writing rules                                                             |
| [docs/design.md](docs/design.md)                                                                              | Design system — tokens, buttons, hierarchy, density, alignment rails, states, what's forbidden                                                               |
| [docs/forms.md](docs/forms.md)                                                                                | Form architecture — non-React form model, form kit, load-state gating; the schedule form is the golden example                                               |
| [docs/hover.md](docs/hover.md)                                                                                | Hover — CSS `group-hover` reveals, the compact fallback, open menus, floating hover cards                                                                    |
| [docs/menus.md](docs/menus.md)                                                                                | Menus — shadcn DropdownMenu/ContextMenu at the call site, item states, when a decision earns a submenu                                                       |
| [docs/routing.md](docs/routing.md)                                                                            | Routes, the workspace layer kept under app-wide screens, startup restore, going to a workspace                                                               |
| [docs/file-icons.md](docs/file-icons.md)                                                                      | Material icon theme integration for the file explorer                                                                                                        |
| [docs/providers.md](docs/providers.md)                                                                        | Adding a new agent provider end-to-end                                                                                                                       |
| [docs/forge-providers.md](docs/forge-providers.md)                                                            | Adding a git forge: registry/manifest, drop-in checklist, self-host/GHES, the two facts tiers                                                                |
| [docs/custom-providers.md](docs/custom-providers.md)                                                          | Custom provider config: Z.AI, Alibaba/Qwen, ACP agents, profiles, custom binaries                                                                            |
| [docs/development.md](docs/development.md)                                                                    | Dev server, build sync gotchas, CLI reference, agent state, Playwright MCP                                                                                   |
| [docs/rpc-namespacing.md](docs/rpc-namespacing.md)                                                            | WebSocket RPC naming convention — dotted namespaces and `.request`/`.response` pairs                                                                         |
| [docs/protocol-compatibility.md](docs/protocol-compatibility.md)                                              | No version drift — app/daemon ship together; schema rules, features semantics, relay wire contract                                                           |
| [docs/protocol-validation.md](docs/protocol-validation.md)                                                    | zod-aot generated inbound WebSocket validation, patched compiler regressions, schema-purity rules                                                            |
| [docs/permissions.md](docs/permissions.md)                                                                    | Accounts, device auth, invitations, session scope, semantic permissions, host-link flow control/revocation, MCP Server/agent auth, and Hub/plugin exceptions |
| [docs/pairing-parity.md](docs/pairing-parity.md)                                                              | Parity checklist against the upstream pairing/auth/host/tunnel/MCP reference and permanent non-goals                                                         |
| [docs/terminal-performance.md](docs/terminal-performance.md)                                                  | Terminal latency, coalescing/backpressure, ConPTY `win32-input-mode` / Kitty keyboard invariants, and perf specs                                             |
| [docs/agent-stream-performance.md](docs/agent-stream-performance.md)                                          | Assistant text pipeline — coalescing window, paced reveal, why arrival lumps are smoothed at render                                                          |
| [docs/timeline-sync.md](docs/timeline-sync.md)                                                                | Chat delivery — live stream vs authoritative history, resume/resync invariants, why deltas never reach history                                               |
| [docs/i18n.md](docs/i18n.md)                                                                                  | Supported locales (strictly `en` and `zh-CN` across web UI and native OS dialogs) — where strings live, adding a key                                         |
| [docs/file-observation.md](docs/file-observation.md)                                                          | Recursive watcher ownership, Linux constraints, teardown invariants, and Parcel comparison                                                                   |
| [docs/go-parity-audit.md](docs/go-parity-audit.md)                                                            | Go 版本对齐审计 — 四个检查各挡什么、基线守卫、出站审计的下钻与局限                                                                                           |
| [docs/bychief-absorption-audit.md](docs/bychief-absorption-audit.md)                                          | ByChief 吸收审计 — 功能对照、可复用设计与归档结论                                                                                                            |
| [docs/testing.md](docs/testing.md)                                                                            | TDD workflow, determinism, real dependencies over mocks, test organization                                                                                   |
| [docs/qa.md](docs/qa.md)                                                                                      | QA evidence bar for pull requests — platform matrix, performance, UI proof                                                                                   |
| [docs/explorer-sidebar.md](docs/explorer-sidebar.md)                                                          | Explorer sidebar and ordinary side-pane host contracts, lifecycle, placement, and routing preferences                                                        |
| [docs/ad-hoc-daemon-testing.md](docs/ad-hoc-daemon-testing.md)                                                | Isolated in-process daemon test harness                                                                                                                      |
| [docs/docker.md](docs/docker.md)                                                                              | Self-hosted web+relay container, TLS, plain-HTTP tradeoffs, running the daemon in your own container                                                         |
| [docs/release.md](docs/release.md)                                                                            | Release playbook, draft releases, completion checklist                                                                                                       |
| [docs/terminal-activity.md](docs/terminal-activity.md)                                                        | Terminal activity indicators — source-agnostic tracker, agent hook reporting, adding a new hook provider                                                     |
| [docs/agents/domain.md](docs/agents/domain.md)                                                                | Domain glossary and ADR layout for agent skills                                                                                                              |
| [docs/adr/](docs/adr/)                                                                                        | Architecture Decision Records (ADRs), including [ADR-0010](docs/adr/0010-parity-completion-boundaries.md) parity boundaries                                  |
| [docs/agents/issue-tracker.md](docs/agents/issue-tracker.md)                                                  | GitHub Issues tracker configuration for agent skills                                                                                                         |
| [docs/agents/triage-labels.md](docs/agents/triage-labels.md)                                                  | Canonical triage label names and lifecycle for agent skills                                                                                                  |
| [SECURITY.md](SECURITY.md)                                                                                    | Relay threat model, E2E encryption, DNS rebinding, agent auth                                                                                                |

Before creating or editing files in `docs/`, read [docs/coding-standards.md#writing-docs](docs/coding-standards.md#writing-docs).

## Quick start

```bash
npm run build:daemon                 # Build ./.dev/bin/byspace across platforms
npm run dev                           # Start this checkout's dev daemon and web app together
npm run dev:daemon                   # Start only this checkout's Go dev daemon
npm run dev:app                      # Start only this checkout's web app on 8082
npm run test:web:unit                # Run unit tests in web/src
npm run test:web:related -- <files>  # Run web unit tests related to changed files (runs make build first)
npm run cli -- ls -a -g              # List all agents
npm run cli -- daemon status         # Check daemon status
npm run test:go                      # Go tests
npm run typecheck                    # Always run after changes
npm run lint                         # Always run after changes
npm run format                       # Auto-format with oxfmt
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

- **Run `npm run test:web:related -- <files>` for shared web modules (`web/src/platform/`, `web/src/stores/`, `web/src/runtime/`).**

- **Run `npm run test:e2e --workspace=@bytetrue/web -- e2e/browser/chat-outline.spec.ts` after changing `web/src/agent-stream/chat-outline/` or its browser helpers.**

- **When a user asks to open or test the current checkout, run `npm run dev` to start its daemon and web app together. Verify both use this checkout. Identify an occupied port's process and working directory before reusing it; if choosing another port, pair the app with the matching daemon. A Vite welcome page is not a ready test environment.**

- **NEVER restart the BySpace daemon on port 6777 without permission** — it manages running agents. If you're an agent, restarting it can kill your own process.
- **NEVER change the production home's relay, tunnel, or listen config** (`byspace onboard --relay-endpoint`, `daemon reload` that applies it) while a session is running over it. The `~/.byspace` daemon's relay endpoint is the path a remote session travels over; rewriting it strands the client and stops the work mid-task, including your own. Test relay and pairing changes on `.dev/byspace-home` (`npm run cli -- onboard …`, `npm run dev:daemon`). See [docs/development.md](docs/development.md#never-rewrite-the-production-home-to-test-something).
- **Never start a BySpace daemon to reproduce or isolate something.** `byspace daemon start --home <tmp>` is not isolated — without `--addr` it resolves the packaged address `127.0.0.1:6777`, so it either refuses against the daemon that already owns that port or takes the production port for a throwaway home. Use the in-process harness in [docs/ad-hoc-daemon-testing.md](docs/ad-hoc-daemon-testing.md) or a Vitest run. The dev daemon is the sanctioned end-to-end path: `npm run dev:daemon` binds `127.0.0.1:6778` against `.dev/byspace-home`; see [docs/ad-hoc-daemon-testing.md](docs/ad-hoc-daemon-testing.md).
- **Execute large multi-package removal/refactor batches in the main session, not a subagent.** Hand this kind of batch to a child session and it drifts; follow the batch step by step, verifying incrementally. Subagents are fine for exploration, fact-finding, and focused review — dispatch them when useful; this rule is about batch execution drifting, not a general ban on subagents.
- **NEVER assume a timeout means the service needs restarting** — timeouts can be transient.
- **NEVER add auth checks to tests** — agent providers handle their own auth.
- **Before changing app routes, startup routing, remembered workspace restore, or active workspace selection, read [docs/routing.md](docs/routing.md).**
- **On local Windows, `go test ./internal/tunnel` skips real TCP tests unless `BYSPACE_TCP_TESTS=1` is set** (see [docs/testing.md](docs/testing.md#running-tests-locally)).
- **Before proposing test seams or writing tests, read [docs/testing.md](docs/testing.md).** Tests have only two shapes: unit tests through injected ports/adapters (no `vi.mock`/`vi.hoisted` of own exports, JSDOM, or `@testing-library`) and real end-to-end tests (Playwright for app flows or a real isolated server). Host settings feature flows use Playwright.
- **Run targeted tests during iteration; leave full-suite and cross-platform verification to pushed CI.** See [docs/testing.md](docs/testing.md#running-tests-locally) for Vitest path filtering (`cd web && npx vitest run <file> --bail=1`) and Go isolated server fixtures (`newIsolatedTestServer`). While iterating or fixing review feedback, run targeted `go test ./internal/<pkg>` plus `npm run audit:go-parity && npm run audit:emit` (or `npm run audit -- --no-browser --packages=./internal/<pkg>`). Full local `npm run audit` is not required for handoff: it is a slow, load-sensitive diagnostic. If explicitly needed, run it on a fixed checkout with no edits or merges during the run (`--no-browser` skips the browser step when no daemon is running; see [docs/go-parity-audit.md](docs/go-parity-audit.md)).
- **Run `npm run typecheck` and `npm run lint` after JS/TS changes; always use npm scripts for linting and formatting** (`npm run lint -- <files>`, `npm run format:files -- <files>`, never bare `npx eslint`/`oxfmt`/`oxlint`).
- **In an isolated agent worktree, run `node scripts/prepare-agent-worktree.mjs <worktree>` before checks; never bypass hooks with `--no-verify`.** Use `npm run merge:ticket -- <branch-or-substring>` to land ticket branches and clean their worktrees.
- **For parity/auth/host-link/tunnel/MCP work, run `npm run verify:parity` after review fixes before handoff; it is the final gate including the pairing E2E specs.**
- **Go code is built with `npm run build:daemon` (or `make build` on POSIX).** It produces `./.dev/bin/byspace`, which the e2e suite and `npm run cli` both use, so a Go change is invisible until you rebuild.
- **BySpace is a personal project.** The maintainer is currently the only user and accepts breaking changes and one-off migrations of their own data. Don't add defensive code, compatibility layers, or automatic migrations for hypothetical users running older versions. App and daemon ship together: update the canonical format in place and remove the old one. Before touching `web/src/protocol`, read [docs/protocol-compatibility.md](docs/protocol-compatibility.md) and [docs/rpc-namespacing.md](docs/rpc-namespacing.md) (dotted `domain.provider.operation.request`/`.response` pairs; pure Zod schemas; `npm run generate:validators` regenerates `ws-outbound.aot.ts`). Storage has no migration framework: [docs/data-model.md](docs/data-model.md).

## Platform gating

The app is a web app (browser and installed PWA, including Local Web opened from the tray). There
are no platform gates: write plain web code. Use `useIsCompactFormFactor()` from
`@/constants/layout` for layout decisions — sidebar overlay vs pinned, modal vs full screen,
single-panel vs split. For development-only code use the `__DEV__` global, which
`web/vite.config.ts` defines and `web/src/env.d.ts` declares.

### Rules

Follow the platform-safety, DOM/Node boundary, and layout rules in [docs/coding-standards.md](docs/coding-standards.md) and CSS hover-reveal rules in [docs/hover.md](docs/hover.md).

## Debugging

Find the complete daemon logs and traces in `$BYSPACE_HOME/daemon.log`.

## Agent skills

### Issue tracker

Issues live in this repo's GitHub Issues (`ByteTrue/byspace`), via the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five canonical triage roles use their default names (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`). See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: `docs/glossary.md` is the authoritative glossary, and ADRs live under `docs/adr/` when created. See `docs/agents/domain.md`.
