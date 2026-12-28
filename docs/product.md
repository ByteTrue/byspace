# Product

What BySpace is, who it's for, and where it's going.

## What is BySpace

BySpace is a next-generation development environment built around agents. One interface to run, monitor, and interact with coding agents across desktop, mobile, terminal, and web.

The development workflow is shifting from manually editing files to orchestrating agents that do the editing. BySpace is built for that workflow.

## Core philosophy

Freedom and flexibility. Every design decision follows from this:

- **Multi-provider** — Use any coding agent harness. Pick the right model for each job, switch freely as the landscape shifts. No vendor lock-in.
- **Cross-device** — Desktop, mobile, web, CLI. Start work at your desk, check progress from your phone, script from the terminal.
- **Self-hosted** — The daemon runs on your machine. Your code, your keys, your environment. No inference markup, no cloud dependency.
- **Respectful** - No telemetry, no forced cloud, no forced accounts
- **Open source** — Apache-2.0. Users can inspect, fork, and contribute.
- **BYOK** — Bring your own keys. Use your subsidized plans and first-party provider pricing. BySpace adds zero cost on top.

## How it works

The public CLI is `byspace`. Packaged daemons use `127.0.0.1:6777`; repository development uses `127.0.0.1:6778`. Runtime state lives under `$BYSPACE_HOME` (`~/.byspace` by default), and public environment variables use the `BYSPACE_*` prefix.

### Projects and workspaces

Projects are grouped in the sidebar, detected automatically from your filesystem and tagged by git remote when available.

Each project opens as a workspace. For git projects, the default workspace is the main checkout. Users can create additional workspaces, which are isolated copies (git worktrees) where agents work without affecting main.

### Inside a workspace

A workspace is a flexible canvas:

- Launch multiple agents side by side in split panes
- Open terminals alongside agents
- Mix and match providers within the same workspace

### The daemon

BySpace is a client-server system. The daemon (a single Go binary) runs on your machine, manages agent processes, and streams output in real time over WebSocket. Clients connect to the daemon — locally or remotely.

This architecture means:

- The daemon can run on any machine: laptop, VM, remote server
- Multiple clients can connect simultaneously
- Agents keep running when a client disconnects — the daemon owns them, not the client

### Devices, access and remote connectivity

BySpace connects devices to a host without exposing your code to a cloud service. A host has one optional password and a Devices screen for pairing another device or inviting someone, managing connected devices and authorized clients, and controlling who may reach the host. Access control expands into explicit permissions per account and device, with revocation that disconnects sessions immediately.

Multiple hosts can be registered and connected over a network: direct TCP/socket/pipe, Relay routes, Tailscale, or through another connected host with routed sessions. A daemon attaches to every enabled Relay endpoint at once, and each device orders all of a Host's routes; automatic selection probes in parallel and takes the first healthy route in saved order, while a pinned route is used exclusively with no fallback. BySpace explains connection failures and host refusals with recovery actions and redacted diagnostics. Invitations are single-use and choose one Relay endpoint or direct target. Tailscale status and extra listeners are managed from Devices with a copyable tailnet address.

Network tunnels use permission-scoped tickets for TCP streams. Built-in Cloudflare Tunnel and Tailscale Funnel providers expose local services through public URLs for Workspace scripts and MCP Server. The independent Tunnels screen and saved daemon-to-daemon forwards were removed. The [Relay Tunnel restoration](audit/client.md#relay-tunnel-restoration) is deferred and requires Relay-only forwarding. Inventory current ticket consumers before any retirement decision.

### MCP Server

For external MCP clients (Claude, ChatGPT, Codex, Claude Code, Cursor, and others), the host can run its own MCP Server at `/mcp`: 40 permission-filtered tools with precise schemas and structured outputs, permission-scoped bearer tokens or OAuth with owner approval, optional public tunnel/URL, and setup guides. Agents launched by the daemon also receive their own injected MCP entry at `/_internal/mcp/agents` with a per-agent capability token, while the agent CLI keeps its separate credential. Every MCP call is authorized by the same semantic permission model as the app. BySpace's MCP Hub (tools offered to local agents) remains separate.

## Target user

Anyone who builds software:

- Care about owning their tools and their data
- Use multiple AI providers and want to switch freely
- Run agents on real tasks across real projects
- Want to work from multiple devices

## What compounds over time

- **Trust** — Showing up daily, shipping in public, being open source. Earned slowly, lost quickly.
- **Community contributions** — Code, packaging, skills, agent configs. Contributors become advocates.
- **Ecosystem** — Skills, integrations, shared configs. Community-built content that makes the platform more valuable.

## Strategic bets

1. **Models commoditize.** Value moves to the orchestration layer. The best model changes monthly — the workflow layer stays.
2. **Multi-provider wins.** No single provider stays on top. Developers want the best model for each task.
3. **The daemon as infrastructure.** Server/client architecture enables deployment anywhere.
4. **Open source outlasts funding.** Open source communities are resilient. Contributors become advocates.

## Product parity roadmap

Use the [upstream product](glossary.md) as the reference for what a user can do, see and recover across devices. Compare the steps, decisions, side effects, errors and final state. Keep the Go backend, React and shadcn UI, BySpace names and [wire contract](protocol-compatibility.md). Match the upstream information architecture, screen composition, control purpose and placement, interaction sequence, navigation and responsive layouts on desktop and mobile. Style the controls with our own React and shadcn components. Keep a different workflow or layout only with an affirmative owner decision or documented design history such as the [sidebar](adr/0002-asymmetric-flat-sidebar.md). Equivalent outcomes alone do not establish UI parity.

Exclude upstream Hub enrollment and execution, the Plugin platform (runtime, authentication and distribution), Voice (including dictation, STT, TTS and voice conversations) and the built-in Browser (embedded tabs and automation). External browser testing of Web and installed PWA journeys remains required. Keep ordinary Web and PWA use, attachments, remote Hosts, Relay, MCP, Skills and standard Provider behavior, including integrations upstream delivers through bundled plugins. Use native adapters or ACP for those integrations.

### Reference points

Start with [BySpace ae24a1193](https://github.com/ByteTrue/byspace/tree/ae24a1193d67f765ee42885c2fffd5ccacdc07f4) after [architecture integration](https://github.com/ByteTrue/byspace/pull/436). Pin comparisons to commits. When advancing one reference, review its intervening changes and reopen affected scenarios. Leave historical evidence tied to its original commit.

- **Product** — upstream main `254239c81e8b87e583997452e47a1aa55ae7fc7d`. Start with its public guides, then trace the app, CLI, SDK and server tests. A release can have the same package version and different behavior.
- **Engineering** — [Magpie 61a9d7bcf](https://github.com/yetone/magpie/tree/61a9d7bcfd009c2e111c4ff6b97793684ae801db). Compare package organization, interfaces, dependencies, naming, simplicity, ownership, resource use, tests, release engineering and recovery across the repository. Adopt improvements with evidence and keep justified architectural differences. Follow its [shared shell](https://github.com/yetone/magpie/blob/61a9d7bcf/docs/subsystems/gui-shell.md) and [recovery practices](https://github.com/yetone/magpie/blob/61a9d7bcf/internal/lastgood/lastgood.go). Ship one executable with embedded Web assets. Keep [one lifecycle owner](adr/0008-one-executable-owns-its-lifecycle.md). External tools can run separately and a Relay can live on another machine. Preserve unreadable data, report recovery and never restore revoked access. Measure startup, idle memory and package size before adding dependencies or moving a module.
- **Chief** — [Nanobot 92f9ab341](https://github.com/HKUDS/nanobot/tree/92f9ab34109ca39b3db26782f8b74a0f0ec9e207). Align Chief with the full core of Nanobot, including personal assistance, tools, communication, memory, goals, background work and recovery. Evaluate host integrations individually. The upstream product exclusions do not remove Nanobot capabilities by implication. Chief clarifies rough goals, plans and prioritizes work across repositories, delegates to native Workers, manages approvals, commissions independent review and verifies completion. It handles simple tasks directly, continues across conversations and reports meaningful results or blockers. Compare [per-session ordering](https://github.com/HKUDS/nanobot/blob/92f9ab341/nanobot/agent/loop.py#L783), context, memory and [child outcomes](https://github.com/HKUDS/nanobot/blob/92f9ab341/nanobot/agent/subagent.py#L613). Keep native Agents and visible Workers. Test cancellation by the parent, late reports, incomplete output and restart after uncertain delivery. Extend the [paired probes](../internal/server/testdata/chief-continuity.md) for [Checkpoints](adr/0005-journal-of-checkpoints-not-messages.md) and Dream rollback.

### Delivery order

Use the [#444 audit and delivery queue](audit/README.md) to check merged changes and assign each journey. Include the [BySpace inventory](audit/coverage.md#byspace-entry-points) when the reference has no equivalent. Keep proven modules, correct isolated failures locally and use a [bounded refactor](audit/README.md#choose-the-size-of-a-change) for a shared structural mismatch.

1. **Protect work first.** Replay checkout, mutation safety, stale drafts, access and scheduling on the [integration checkpoint](audit/README.md#merge-checkpoint). Preserve locked and late files, isolate simultaneous repositories and verify the identity of each scheduled target.

2. **Prove daily use.** Run session, connectivity and workspace checks in parallel. Before relying on BySpace daily, use two Projects, separate Worktrees, Pi with DeepSeek Flash, Codex and Claude Code across two clients. Disconnect during a tool call, answer a pending question once, review the right diff, test, commit, open and merge a PR, archive and restore. Check the other sessions stayed intact.
3. **Finish the inventory.** Compare remaining entry points and platform-specific outcomes. Run Chief and distribution checks alongside any work touching those paths. For persistent changes, test interruption, reopen and recovery with a disposable home before rollout. Keep [architecture decisions](architecture-audit.md) unless a failing scenario demonstrates a need to change them.
4. **Maintain coverage.** Update the affected evidence in the same PR as a behavior change. Repeat the cross-device journey on release candidates and after relevant upstream changes.

### Acceptance inventory

Each row is a starting point. Split a row when outcomes differ. **Open** means unverified, **Partial** means only some paths have evidence, **Gap** means an observed mismatch or a cited conflicting execution path. Mark a scenario **Verified** only after comparing both ends. Label a deliberate **Difference** with its decision and an **Extension** with its own regression. Neither counts as verified parity.

Link the owning test or PR with the reference and BySpace SHAs, platform, entry point, fixture, expected and observed results, and failure or recovery check. Distinguish code inspection from a run. Keep detailed cases in the linked suites. [Protocol audits](go-parity-audit.md) alone cannot verify the UI.

| Scenario                                                                                                                                      | State      | First check or existing evidence                                                                                                                                                                    |
| --------------------------------------------------------------------------------------------------------------------------------------------- | ---------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Install, onboard, configure and diagnose                                                                                                      | Open       | Start a clean installation, pair and correct a bad setting using [QA](qa.md).                                                                                                                       |
| Project discovery, creation, branch selection and setup                                                                                       | Partial    | Exercise empty Projects, occupied branches and script failure alongside [workspace isolation](../web/e2e/browser/workspace-multiplicity.spec.ts).                                                   |
| Archive, automatic cleanup, History and restore                                                                                               | Partial    | Use #440 as the safety baseline. Repeat refusal, late edits and restore with [shared and managed Workspaces](audit/workspace.md#setup-scripts-archive-and-history).                                 |
| Local merge and update                                                                                                                        | Partial    | [WebSocket tests](../internal/server/local_merge_test.go) check both directions and competing writes during squash. Local merge requires an existing checkout of the base.                          |
| Publish, PR, checks, comments, Review and merge                                                                                               | Partial    | Trace [Git actions](../web/src/git/actions-store.ts) through a first push, non-default base and conflicting remote names.                                                                           |
| Provider discovery, setup, profiles, models, usage and switching                                                                              | Partial    | Refresh the [Provider ledger](providers.md) per harness. Compare [staged switching](../web/e2e/browser/provider-switch.spec.ts) with upstream switching before a prompt.                            |
| Agent creation, import, fork, queue, steer, interrupt and idle resume                                                                         | Open       | Follow [Agent lifecycle](agent-lifecycle.md) across reload, retries and archive.                                                                                                                    |
| Composer, attachments, streaming, tools, questions and approvals                                                                              | Open       | Check long [Timeline recovery](timeline-sync.md), scroll position and a second client's stale answer.                                                                                               |
| Subagents and background work                                                                                                                 | Open       | Verify ownership, terminal states, cancellation and replay with [native children](../web/e2e/browser/provider-subagents.real.spec.ts).                                                              |
| Explorer, search, editing, transfers and diffs                                                                                                | Open       | Check [file observation](file-observation.md), external edits, conflict handling and selected paths.                                                                                                |
| Terminal, split panes and scripts                                                                                                             | Partial    | W91 records tab recreation with a fresh process. Check [live terminal continuity](audit/workspace.md#terminal-preservation), restart, background work and attention on each supported OS.           |
| Navigation, layout, settings and mobile                                                                                                       | Open       | Capture [paired whole journeys](audit/surfaces.md#visual-fixtures-and-ownership) including [Settings](audit/surfaces.md#settings-journeys), keyboard, Host switch and Back.                         |
| Devices, accounts, permissions, invitations, Hosts and Relay                                                                                  | Partial    | Recheck [pairing](pairing-parity.md), failover and revocation against [access](https://github.com/ByteTrue/byspace/issues/309) and [connection UX](https://github.com/ByteTrue/byspace/issues/325). |
| Attention, notifications and deep links                                                                                                       | Open       | Verify [device choices](../web/e2e/browser/device-notifications.spec.ts), deduplication and opening the right Agent.                                                                                |
| Schedules, Heartbeats and orchestration                                                                                                       | Open       | Check [targeting](../web/e2e/browser/schedules-project-target.spec.ts), timezone, expiry and restart without duplicate delivery.                                                                    |
| CLI, SDK, MCP, Skills and automation                                                                                                          | Open       | Compare external control, event pagination, errors, [tool permissions](permissions.md) and cross-Host scope.                                                                                        |
| Storage, backup and performance                                                                                                               | Open       | Interrupt [writes](data-model.md), reopen and measure [long chats](agent-stream-performance.md) under concurrent load.                                                                              |
| Status-first sidebar                                                                                                                          | Difference | Compare time to find blocked work and idle branches using the sidebar decision above.                                                                                                               |
| [Independent Relay Tunnel](audit/client.md#relay-tunnel-restoration)                                                                          | Gap        | Deferred. Require two daemons, saved forwards, reconnect and revocation.                                                                                                                            |
| Chief, [MCP Hub](../public-docs/mcp-hub.md), provider exposure and [multiple Relays](adr/0011-multiple-relay-endpoints-and-route-priority.md) | Partial    | Replay [Chief core and coordination probes](audit/chief.md), enforce tool access, close exposures on exit and preserve per-device route priorities.                                                 |
| Self-update, tray and keep-awake                                                                                                              | Extension  | Check [updates](../public-docs/updates.md) during active work, failed installs, tray state and release of wake requests on exit.                                                                    |
