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

Multiple hosts can be registered and connected over a network: direct TCP/socket/pipe, Relay routes, Tailscale, or through another connected host with routed sessions. A daemon attaches to every enabled Relay endpoint at once, and each device orders all of a Host's routes; automatic selection probes in parallel and takes the first healthy route in saved order, while a pinned route is used exclusively with no fallback. BySpace explains connection failures and host refusals with recovery actions and redacted diagnostics. Network tunnels carry TCP streams over short-lived, permission-scoped tickets, and built-in Cloudflare Tunnel and Tailscale Funnel providers expose local services (including workspace scripts) without plugins. Invitations are single-use and choose one Relay endpoint or direct target. Tailscale status and extra listeners are managed from Devices with a copyable tailnet address.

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

## Current state (November 2026)

- Desktop (System tray + Local Web / installed PWA), web (browser + PWA on desktop and mobile), CLI
- Built-in providers: Claude Code (Agent SDK), Codex (app-server), OpenCode, Pi. Any ACP-compatible agent (e.g. GitHub Copilot) connects through generic ACP config.
- ACP onboarding: copy a setup prompt with an absolute on-demand template path, or write custom ACP provider config directly
- Agents drive the daemon themselves through the bundled `byspace` skill and CLI (workspaces, agents, schedules, heartbeats, terminals, workspace renaming)
- Scheduled agents (cron-style triggers) via app and CLI
- Frequent releases (multiple per week)
- Community contributions across packaging, providers, and bug fixes
- Key UX: split panes, keybinding customization, workspace model
