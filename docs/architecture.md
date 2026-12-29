# Architecture

BySpace is a client-server system for monitoring and controlling local AI coding agents. The daemon runs on your machine, manages agent processes, and streams their output in real time over WebSocket. Clients (web app, CLI) connect to the daemon to observe and interact with agents.

Your code never leaves your machine. BySpace is local-first.

Public runtime defaults are `$BYSPACE_HOME=~/.byspace`, daemon ports `127.0.0.1:6777` (production) and
`127.0.0.1:6778` (development), and `BYSPACE_*` configuration variables.
Internal package, protocol, RPC, schema,
type, storage, and git metadata names retain their upstream `BySpace` spelling.

For proposed changes and their verification criteria, see the [architecture audit](architecture-audit.md).

## System overview

```
┌─────────────┐    ┌─────────────┐
│  Web App    │    │   Go CLI    │
│ (React web) │    │             │
└──────┬──────┘    └──────┬──────┘
       │                  │
       │    WebSocket     │    WebSocket
       │    (direct or    │    (direct)
       │     via relay)   │
       └──────────┬───────┘
                   │
            ┌──────▼──────┐
            │   Daemon    │
            │    (Go)     │
            └──────┬──────┘
                   │
      ┌────────────┼────────────┬────────────┬────────────┐
      │            │            │            │            │
┌─────▼─────┐ ┌───▼────┐ ┌──────▼─────┐ ┌────▼─────┐ ┌────▼────┐
│  Claude   │ │ Codex  │ │  Copilot   │ │ OpenCode │ │   Pi    │
│  Agent    │ │ Agent  │ │   Agent    │ │  Agent   │ │ Agent   │
│  SDK      │ │ Server │ │    ACP     │ │          │ │         │
└───────────┘ └────────┘ └────────────┘ └──────────┘ └─────────┘
```

## Components at a glance

- **Daemon:** Local server that spawns and manages agent processes and exposes the WebSocket API.
- **App:** React web app (`web/`): browser, installed PWA, and the Local Web UI the daemon serves and the tray opens. The Expo app it replaced is retired, along with native mobile/WebView wrappers and the Electron desktop app.
- **CLI:** Terminal interface for agent workflows that can also start and manage the daemon.
- **Relay:** Optional encrypted bridge for remote access without opening ports directly.

## Pairing, access and remote connectivity

The pairing and authorization subsystem is aligned with the upstream reference ([ADR-0009](adr/0009-pairing-and-authorization-match-upstream.md)) and completed by the parity suite ([ADR-0010](adr/0010-parity-completion-boundaries.md)); BySpace-specific features and the two permanent exclusions (MCP Hub integration and plugin authentication/runtime) are listed in [pairing-parity.md](pairing-parity.md) and [permissions.md](permissions.md).

- **Admission and identity.** A host has an optional bcrypt password (or `BYSPACE_PASSWORD`). WebSocket clients send `hello` to present a host password, an enrolled Ed25519 device key proof, an invitation redeemed with a device key, or an agent credential; owner-IPC sessions are admitted as the local owner, and rejected admissions return structured `hello.rejected` refusals. Successful password admission can enroll an Ed25519 device key, after which reconnects use signed device auth without resending the password. A `hello.sessionPermissions` ceiling intersects with the credential's permissions, routed/host-link sessions carry producer and source identity, and turning on protection from a remote connection without a proven device is refused. The daemon owns accounts, explicit permissions, session scopes (enforced inbound on resource-bearing requests and outbound on events/directory entries), access policy (`open`/`protected`, `relayRequiresAuth`), credentials, and hashed single-use invitations in `access.json`; policy, permission or credential changes evict sessions and pending handshakes and revoke related host channels, routes, links and network tunnels. The local CLI and tray use the OS-authenticated owner IPC socket/pipe rather than a credential file.
- **Hosts and routing.** The web app's host registry stores one host password per host profile and supports direct TCP/socket/pipe, relay, and routed connections. Each Host's `connections` array is its device-local priority order and `pinnedConnectionId` pins one route; there is no preferred-connection field, local-IPC tier, or legacy host registry parser. The daemon's `relayEndpoints` list produces one self-contained Pairing link per enabled Relay endpoint with that endpoint's label and the canonical Web base URL; pasting a link adds or merges a Relay route into the Host by identity and key, preserving the host label, appearance, and shared credential. Web/PWA hides the Remote SSH entry and rejects `ssh://` direct input; stored Remote SSH profiles remain visible as unsupported with a remove action. The daemon's connected-host registry (`hosts.json`) dials TCP/WebSocket, Unix socket, named pipe, SSH (`ssh://` preserving username and SSH/daemon ports), and relay offers with the offer key pinned for E2EE and v3 `routeId`/`minimumSecurityMode`; host-target parsing rejects duplicate or unknown query keys and malformed values. `hosts.list` observes the outbound registry (`hosts.*` RPCs); two daemons establish a multiplexed host link with flow-controlled channels (32 MiB channel, 4096 frames, 256 MiB shared, acknowledgment sequence, 64 MiB parent backpressure), per-caller/global/link route caps, verified downstream `server_info`/rejections, source identity, and routed `tunnel_hello` admission requiring `workspace.write`; routed sessions forward with intersected permissions and binary host-route frames (opcode `0x40`). Child host-link connections inherit their parent's account, credential, proved device and session scope; scoped sessions cannot open cross-host routes or tunnel tickets. Authority changes close owned routes and channels, and disconnect, policy changes and revocation close their owned tunnel sessions and tickets. The CLI exposes the same registry through `byspace host ...`, and its global `--host`/`BYSPACE_HOST` target accepts the same connection grammar (including SSH, named pipes, and encrypted relay offers).
- **Network tunnels and Tailscale.** Network tunnel tickets are short-lived, single-use, and admitted through `tunnel_hello` (also as the first frame of a routed host channel), revalidating the live session, account, credential, policy and password version; the v1 tunnel codec multiplexes TCP streams (open/data/credit/close/ping) with flow control, connection-level credit return on early close, bounded queues/backpressure, half-close and policy checks that reject unspecified, metadata/link-local/IPv4-mapped destinations. Tunnel providers expose services through `tunnel.*` RPCs and serialized ordered lifecycle events with `connecting`/`ready`/`reconnecting`/`error`/`closed` states; workspace-script opens wait for readiness (30 s timeout/abort) while generic exposure opens return the connecting snapshot and MCP tunnel setup stays non-blocking, final closed/error snapshots reach observers, and unregistering a provider closes its exposures. Native built-in Cloudflare Tunnel (`cloudflared`) and Tailscale Funnel (`tailscale-funnel`) providers are registered at startup with availability/fix hints, `BYSPACE_CLOUDFLARED_PATH`/`BYSPACE_TAILSCALE_PATH` overrides, process lifecycle and Tailscale port allocation; workspace scripts open tunnels under `service:<workspaceId>:<scriptName>` and close them on stop/exit/archive. Tailscale discovery inspects interfaces, adds/removes extra TCP listeners on the daemon's port, reads current status without retrying by default, retries waiting listeners and waits for their outcomes when `forceRefresh` is requested (the Devices refresh action), reports status and extra listeners in daemon status, and classifies connections arriving over Tailscale.
- **MCP Server.** The daemon serves MCP over `/mcp` on its main port with permission-scoped static bearer tokens or OAuth 2.1 sign-in (PKCE, signed stateless client IDs, discovery/registration/authorize/token routes, owner approvals, one-time approval codes with expiry timers). The 40-tool catalog exposes precise input schemas and reference-shaped structured outputs; each tool calls the same Go command/query port as the corresponding WebSocket handler, receives its result directly rather than from a captured broadcast or simulated session request, and runs through the same semantic authorization model as WebSocket RPCs, filtered by the credential's permissions. Public URLs normalize trailing slashes/case. A configured tunnel provider opens an isolated loopback-only MCP listener; tunnel exposure requires bearer tokens or OAuth. The separate `/_internal/mcp/agents` endpoint authenticates per-agent capability tokens, local owner IPC, or the daemon password; launching agents receive an injected `byspace` HTTP MCP entry with their capability token, while the WebSocket `agentCredential` remains the CLI door and both share agent authority. MCP Server settings and approval prompts live in the web app. BySpace's separate MCP Hub stays untouched.

## Packages

### `internal/` — The daemon

The heart of BySpace. The running executable (`byspace`) that:

- Listens for WebSocket connections from the app, the CLI and the tray
- Manages agent lifecycle (create, run, stop, resume, archive)
- Streams agent output in real time via a timeline model
- Provides agent-to-agent tools through the bundled `byspace` skill and CLI
- Optionally connects outbound to every enabled Relay endpoint for remote access
- Always serves its embedded web interface from the same HTTP server (self-hosting guide: [public-docs/web-ui.md](../public-docs/web-ui.md))
- Shows a tray on a desktop session; a machine without one runs the same daemon with nothing to click

Starting never opens that interface: `byspace web [link]` and the tray's "Open interface" do. A second launch for the same home reports the running daemon's pid and address and exits.

Layout: `internal/server/` owns the WebSocket API and session loop, `internal/agent/` the provider drivers, `internal/workspace/` git and files, `internal/terminal/`, `internal/schedule/`, `internal/relay/`, `internal/tray/` the tray and its menu, `internal/webui/` (embedded web interface assets).

**Startup and shutdown have one owner.** `New` constructs the `Server` and starts its runtime
services in dependency order from `internal/server/lifecycle.go`; `Close` stops them in the
matching fixed order, cancels accepted background work, and waits for it to return before
finishing. `Close` is idempotent and concurrent callers join the same shutdown. Every long-lived
goroutine and delayed task belongs to a service or the server's background owner; reconnect grace
timers and automatic naming cleanup cannot outlive shutdown. The Go package stays flat: transitions
live behind the module that owns their state (`agent_runtime.go`, `provider_catalog.go`,
`checkout_tracker.go`, `access_control.go`, `connection_registry.go`), not in one handler file per
domain (see [ADR-0014](adr/0014-server-deep-modules-and-concurrency-invariants.md)).

**Restart and stop belong to the process owner.** `daemon.restart.request` and
`daemon.shutdown.request` are acknowledged with a status frame, then queued to the process that
owns the daemon: a server cannot restart itself. The owner stops serving, drops the pid lock and,
for a restart, spawns its replacement with the flags it was given — or exits for the service manager
to restart when one owns it. Every ask is kept and handed over in order, so a restart pressed while
another ask is waiting is never dropped. An explicit restart is immediate. A restart an install or a
configuration reload left pending is handed to the owner by the idle watcher
(`internal/server/update_watcher.go`) once nothing has been busy for the settle window.
`byspace daemon restart` and `daemon stop` ask over this RPC first and fall back to signalling the
pid only when nothing acks; the pid is matched to the executable the lock recorded, never to a
command line.

Project identity is daemon-global rather than session-owned. After registry bootstrap, the daemon's
project Git observer keeps one non-recursive watch on each lexically equivalent active project root
and listens only for the root `.git` entry, with a slow rescan as a missed-event fallback. It runs
for empty projects and without connected clients, then fans metadata changes through the WebSocket
server to capability-aware sessions. It deliberately does not use the broad recursive working-tree
watcher or the per-session Git observer: those are checkout/status mechanisms and intentionally do
not retain non-Git directories.

**Key modules:**

| Module                                                     | Responsibility                                                                              |
| ---------------------------------------------------------- | ------------------------------------------------------------------------------------------- |
| `internal/cli/main.go`                                     | Unified command dispatch and process entry points                                           |
| `internal/server/server.go`                                | HTTP/WebSocket entry, client sessions, and RPC dispatch                                     |
| `internal/server/lifecycle.go`                             | Server startup/shutdown order and owned background work                                     |
| `internal/server/agent_runtime.go`                         | Agent lifecycle owner, cold loads, and lifecycle gates                                      |
| `internal/server/provider_catalog.go`                      | Provider catalog snapshots, probes, and refresh schedule                                    |
| `internal/server/checkout_tracker.go`                      | Checkout observation, Git invalidation, diff and PR state                                   |
| `internal/server/access_control.go`                        | Versioned access changes and eviction ordering                                              |
| `internal/server/connection_registry.go`                   | Connection lifetime context and idempotent cleanup                                          |
| `internal/agent/providers/`                                | Provider adapters (see "Agent providers" below)                                             |
| `internal/workspace/directorysync/`                        | Latest-state sequences for projects, workspaces, and agents                                 |
| `internal/store/`                                          | File-backed JSON persistence: configuration, projects/workspaces, labels, Agents, schedules |
| `internal/server/agentenv.go`                              | The environment that gives an agent its CLI identity                                        |
| `internal/skills/`                                         | Bundled skill assets and shared install/upgrade code                                        |
| `internal/server/skills_embed.go`                          | Temporary extraction leases for bundled skills                                              |
| `internal/server/relay_runtime.go`                         | Relay endpoint list and per-endpoint outbound attachments                                   |
| `internal/relay/`                                          | Relay rooms and frame routing                                                               |
| `internal/schedule/`, `internal/server/schedule_runner.go` | Cron schedules and their daemon runner                                                      |
| `internal/mcphub/`                                         | The MCP Hub, served over stdio by `byspace mcp-hub serve`                                   |

### Checkout observation and diff delivery

Checkout facts move on events, not polls. `internal/filewatch` ([file-observation.md](file-observation.md)) reports a working-tree or git-directory change; `internal/server` classifies the git paths through `internal/workspace/gitmeta` and refreshes only the facts that kind of change can move. The old 1 s full-diff poll per open pane and the 2 s HEAD fingerprint are gone; a checkout whose watcher degrades is re-read on a slow tick until the watch is re-established. A mutation the daemon performs itself (commit, discard) invalidates directly, so the pane never depends on the watcher.

`internal/gitdiff` computes one comparison per key (cwd, base, committed, ignore-whitespace) and shares it between panes. Each result carries a `Revision` and a per-file identity: a file whose identity did not move keeps its parsed body, and only changed files are re-read. Delivered means a revision the pane has; cached means the body's identity is unchanged. Unchanged files are not resent because their identity — blob ids, attributes, modes, status and a hashed `git config --null --list` — is the comparison, not their mtime. A pane tracks the revision it has seen, the daemon sends only `Result.Changed` bodies plus files the pane has never seen, and the client retains the rest; a revision older than the pane's last one is discarded rather than rolling the pane back. An invalidation bumps a generation counter, and an in-flight computation whose generation moved is discarded instead of delivered. Invalidations coalesce over 150 ms so one commit's HEAD, ref and index writes cost one recomputation.

Every comparison of two working directories goes through `workspace.CanonicalCwd`. Windows reports the same checkout with either slash depending on whether the path came from the client or the watcher, and a raw string comparison silently keeps the invalidation away from the pane.

Measured on a 1000-file checkout, one edited file per operation, Windows/amd64, Ryzen AI 9 365 (`go test ./internal/gitdiff -run XXX -bench 'BenchmarkEngineOneFileEdit|BenchmarkFullWorkingDiff' -benchtime 5x`): the engine pays 1.44 s per update against 1.24 s for the full `git diff HEAD` the poller ran every second per pane, and 171 body bytes per update. The win is that the engine pays only after a change and shares it across panes, not that one computation is cheaper; the remaining cost is hashing every file, which is what keeps a same-path rewrite visible.

### `web/src/protocol` — Wire schemas and shared protocol types

The source of truth for WebSocket messages, binary frame codecs, endpoint parsing,
agent timeline types, provider config schemas, and other values shared by the daemon
and web client.

### `web/src/daemon` — Daemon connection layer and E2EE transport

Owns the low-level daemon WebSocket driver (`web/src/daemon/daemon-connection.ts`) and the E2EE relay channel primitives (`web/src/daemon/e2ee/`).
The connection owns the transport kernel and exposes narrow Agent, Workspace/Git, Terminal, Host, Schedules and MCP clients plus Access, Provider, daemon config and Chief entries; domain RPCs are not exposed directly on the connection.
Features reach a daemon through that layer; there is no separate SDK facade. Protocol capability ownership and subscription lifetimes follow
[the client contract](protocol-compatibility.md#client-capability-ownership).

### `web` — Web app

React, Vite, and shadcn/ui app that connects to one or more daemons. `web/src` is one tree with a
single `@/` alias and three shared homes: `ui/` is vendored shadcn (`npx shadcn add` writes here,
never restyled), `platform/` is the web stand-ins for the React Native and Expo APIs the app was
ported from, `lib/` is domain-free helpers, and `widgets/` is app components built on shadcn; every
other directory is a feature. `ui/` and `platform/` may import only npm packages and each other;
`widgets/` may import only `ui/`, `platform/`, `lib/`, other `widgets/`, `protocol/`, `styles/`, and
`constants/`; features are free to import anything. `scripts/web-layout.test.mjs` enforces those
rules, shared-bucket ownership, cross-layer directory cycles, and the alias.

- React Router routes at the Expo app's URLs (`/h/[serverId]/workspace/[workspaceId]`, `/h/[serverId]/agent/[agentId]`, etc.); see [routing.md](routing.md). The `workspaceId` URL segment is an opaque workspace id, not a directly meaningful filesystem path.
- `HostRuntimeController` manages saved host routes, reconnection, and per-host runtime state. One saved order covers every route, Relay and direct/local; dragging writes the Host's `connections` order. Selection is either automatic or one device-local pinned route (`pinnedConnectionId`). Automatic mode probes available routes in parallel on connect or reconnect and activates the first healthy route in saved order, then stops probing and never switches for latency; losing the active route reruns selection, and failed routes keep age-based backoff while offline. A pinned route bypasses selection, retries only itself with no fallback, and keeps its failure visible. Probe latency is last-known information refreshed by probes, reconnects, and the manual test action. Route edits and removals invalidate in-flight probes, clear removed route probe/backoff state, and clean up an active connection whose route disappeared. Direct TCP, socket/pipe, routed, and relay connections use the ordinary client transport; Remote SSH is not available in the web app; stored Remote SSH connections are marked unsupported and removable rather than dialed. Connection failures carry a structured classification (timeout/DNS/refused/TLS/relay/E2EE/hello refusal, close code/reason, phase/transport, best-effort relay health) with details across Add host, host rows/detail, workspace routes and diagnostics; the last failure stays visible through reconnect attempts and is cleared on online. Host refusals drive structured recovery actions inline and in an episode-scoped sheet, and diagnostics reports redact offer/connect/invite/route/preimage/grant/token secrets. The daemon-served Local Web injects a default-port bootstrap hint and does not fall back to SPA HTML for `/mcp`, `/.well-known/*` or `/_internal/*`.
- `runtime/replica-cache` is typed storage behind the directory and timeline owners. It never observes or mutates `SessionStore`.
- `runtime/directory-sync` owns directory cache selection and network reconciliation. On demand it paints accepted rows for one host, then passes the persisted per-entity cursor through `project.list`, `fetch_workspaces`, and `fetch_agents`; the daemon returns each entity's latest projection when its sequence is newer, plus tombstones.
- `workspace-labels` owns one sequenced catalog replica per connected host, the deterministic cross-host projection that surfaces spanning hosts use (the filter page, the manager), and the per-host resolution a workspace row's chips use. Two hosts may give one name different colors, so a row resolves against its own host's catalog and a merged answer would be wrong there. Catalogs never synchronize between hosts; assignment creates a missing definition only on the target host. On the daemon, catalog and assignment rewrites share a journaled commit boundary. The daemon completes recovery before publishing workspaces or the catalog. Opening a Store for a configuration read cannot replay the journal. Periodic backups copy the source files inside the daemon Store read transaction and compress them after releasing it.
- `SessionContext` wraps the daemon client for the active session
- Composer UI and submit/draft behavior live in `web/src/composer/`; screens and panels should integrate it from there instead of dropping composer internals into `components/`, `hooks/`, or `screens/workspace/`
- Timeline reducers in `timeline/session-stream-reducers.ts` handle compaction, gap detection, sequence-based deduplication
- Timeline sync correctness is documented in [docs/timeline-sync.md](timeline-sync.md): live streams are for immediacy, `agent.timeline.get.request` is authoritative, and catch-up is paged but complete.

Consumers request directory or timeline data without choosing memory, cache, or network. The owner
publishes an accepted cache hit and then reconciles it over the existing network path. A miss or an
invalid row uses that same path. Offline demand still publishes an accepted cache hit and defers
network reconciliation. Cache loading is demand-driven: opening a chat reads its agent row and
focused timeline row, plus the workspace and project rows needed by the route; opening a directory
reads directory rows for that host and establishes its live subscription when connected. Accepted
cached rows satisfy the same consumer-readiness projection as network rows. Host registry startup and
host connection do not create directory demand or install replicas. The directory owner retains
declared surface demand and re-establishes network reconciliation after reconnect; React does not
track connection generations. Late cache reads cannot replace state already advanced by live or
authoritative network data. Owners explicitly persist accepted commits; directory rows and their
checkpoint share one storage transaction. See
[data-model.md](data-model.md#replica-row-store)
for the storage shape and [timeline-sync.md](timeline-sync.md#client-replica-lifetime) for timeline
resume behavior.

The three directory entity types have independent monotonic sequences and share one daemon
generation. The daemon retains only the latest projection per entity and bounded tombstones, not an
event log. A missing, expired, or previous-generation cursor receives a full snapshot. Projects are
independent records; a project with no workspaces does not need a workspace placeholder.

Workspace label definitions use a separate, explicitly subscribed sequence. The list request both
fetches and grants live updates for that session. A current cursor receives an empty correlated
catch-up response when nothing changed; idle sessions and unsubscribed sessions receive no label
traffic. Workspace assignments stay on the workspace directory sequence.

### `internal/cli` — Command-line client

The Go CLI shares the `byspace` binary with the daemon and uses Docker-style commands. Common agent operations are also exposed at the top level (e.g. `byspace ls`, `byspace run`).

- `byspace agent ls/run/import/attach/logs/stop/delete/send/inspect/wait/archive/reload/update/mode`
- `byspace daemon start/stop/restart/status/pair/set-password`
- `byspace terminal ls/create/capture/send-keys/kill`
- `byspace script ls/start/stop`
- `byspace schedule create/ls/inspect/update/pause/resume/run-once/logs/delete`
- `byspace heartbeat create/update/delete`
- `byspace project create/ls/rename/delete`
- `byspace workspace create/ls/archive`
- `byspace permit allow/deny/ls`
- `byspace provider ls/models`
- `byspace worktree create/ls/archive`
- `byspace mcp-hub serve/config`

Communicates with the daemon via the same WebSocket protocol as the app, except `mcp-hub`, which never
calls the daemon.

### MCP Hub — `internal/mcphub`

The [MCP Hub](glossary.md) is the stdio MCP server `byspace mcp-hub serve`, started by the agent, not
the daemon. `internal/mcphub` holds the server and its tools, `internal/mcphub/config` the
`$BYSPACE_HOME/mcp-hub.json` settings file, `internal/server/ws_mcp_hub.go` the settings page's
`mcp_hub.config.*` RPCs, and `web/src/mcp-hub/` the settings page. Design and trade-offs:
[ADR-0004](adr/0004-mcp-hub-over-stdio.md).

### Relay — `internal/relay`, `workers/relay`

Enables remote access when the daemon is behind a firewall.

- Curve25519 establishes the relay-session secret; NaCl `box` protects each payload with XSalsa20-Poly1305
- The relay is zero-knowledge of frame contents — it routes encrypted bytes and cannot read them. It does see the WebSocket upgrade, so relay connections start with no authority and prove their credential in the encrypted `hello` (password, device key, invitation, or agent credential); a daemon with no password refuses anonymous relay sessions unless a device credential, invitation, or agent credential admits them under policy. Connected-host relay offers pin the offer key for the same E2EE and use v3 `routeId`/`minimumSecurityMode` identifiers when present.
- Client and daemon channels with identical API (`createClientChannel`, `createDaemonChannel`)
- Pairing via QR code transfers the daemon's public key and the Relay endpoint that link belongs to
- New homes materialize one ordinary official Relay endpoint, disabled, in `daemon.relayEndpoints`; an absent key materializes that entry and an explicitly empty list stays empty. Every enabled endpoint has its own supervisor and outbound attachment with `connected`/`reconnecting`/`error` status, last error, and connected-since; config writes reconcile endpoints live without restarting unchanged healthy endpoints. A launch override (`--relay`/`BYSPACE_RELAY_ENDPOINT`, with `--relay-use-tls`/`BYSPACE_RELAY_USE_TLS`) replaces the persisted set for that launch with one endpoint and never rewrites `config.json`.
- Each endpoint stores client-facing `address`/`useTls` for Pairing links plus an optional internal dial address/TLS; `daemon.get_pairing_offer.request` returns one self-contained Pairing link and QR per enabled endpoint using the endpoint label and canonical `app.baseUrl` Web base URL, independent of the endpoints.
- E2EE channels preserve application frame kind: text plaintext uses base64 ciphertext text frames, while binary plaintext uses raw ciphertext binary frames

The production relay is the Cloudflare Worker in `workers/relay`, deployed as `byspace-relay-go` at `app.byspace.cc.cd`. It serves the hosted web UI and the relay from that one origin (`assets` in `wrangler.jsonc`; `/ws` and `/health` stay on the worker via `run_worker_first`), and the Deploy App workflow deploys it on web releases. The separate `relay.byspace.cc.cd` hostname is retired — it was a second route to the same Durable Object namespace. `BYSPACE_RELAY_UPSTREAM` in the Worker env proxies all traffic to another relay instead; it is unset in production.

The routing logic lives in `internal/relay/protocol.go` — a `Peer`/`Room` interface plus the frame router — and two hosts serve it. Every client connection gets an id on a control channel and a matching data socket between the daemon and the relay; the relay reports connects/disconnects and buffers what a client sends to an absent daemon. The `v` query parameter is required and must be `2`; v1, which paired one socket per role, was removed. `byspace relay` runs it over a real socket. `workers/relay` runs it inside a Durable Object, compiled to wasm, deployed as `byspace-relay-go`; one object per room key (`relay-v<generation>:<serverId>`) owns that server's sockets and the buffer for a daemon that is away. A room is created with the `apac` location hint, so hosted rooms land near Asia; Cloudflare honours the hint only at creation and never moves a Durable Object afterwards, so moving a room means bumping the key generation and draining the old one. The Worker build is 2.1 MiB gzipped, inside the free plan's 3 MiB, which is what makes a free hosted relay possible.

The worker accepts sockets with the hibernation API. The runtime's tagged socket registry and each socket's serialized attachment survive eviction; a room-local peer map does not. Offline frame buffering remains best effort and in memory. Accept a replacement's new socket only after closing the old one, or the old-socket lookup finds the new socket itself.

The hosted worker also has a `RelayMeter` Durable Object bound as `RELAY_METER`. The outer Worker records each handshake in the same named meter after the socket is upgraded — the decision only logs, so its round trip must not delay the connection — and every room records each accepted message. Each check charges two DO requests: the outer or room trigger and the meter request. Its UTC daily counter has an observation threshold of 80,000 billable requests; `RELAY_DAILY_REQUEST_BUDGET` overrides it. Crossing the threshold or failing to reach the meter emits a Worker warning but never rejects a handshake or closes a live socket. Valid Tunnel traffic has no fixed frame-rate ceiling, and relay-side throttling cuts in-flight responses.

This meter is per Worker namespace: production and beta have independent counters, and other DO consumers are outside it. It observes usage rather than enforcing a quota. Cloudflare's account quota remains the hard platform limit; hibernation, daemon stream coalescing, and data-socket lifecycle keep ordinary usage below it. Self-hosted relays do not enable this Cloudflare-specific meter.

There is one Worker build (`workers/relay`). Client-side E2EE primitives live in `web/src/daemon/e2ee/`. See [protocol-compatibility.md](protocol-compatibility.md) for the wire contract.

See [SECURITY.md](../SECURITY.md) for the full threat model.

## WebSocket protocol

Every door — the app, the CLI, the tray — speaks the same WebSocket protocol over a single connection that mixes JSON text frames and a small binary framing for terminal streams. Wire schemas live under `web/src/protocol/` (`messages.ts` plus domain modules); client persistence schemas live with their state.

**Handshake:**

```
Connection → Daemon:  WSHelloMessage {
                    type: "hello",
                    clientId,
                    clientType?,
                    protocolVersion,
                    appVersion?,
                    clientInfo?,
                    auth?,
                    invite?,
                    device?,
                    capabilities?,
                    sessionPermissions?,
                    routed?,
                    hostLink?,
                    producer?,
                  }
Daemon → Connection:  status message with payload { status: "server_info",
                    serverId, hostname, version, features }
```

`hello.auth` carries either `{ kind: "password", password }` or `{ kind: "agentCredential", token }`. A device key starts a `hello.challenge` / `hello.proof` exchange whose proof also admits password enrollment or invitation redemption.

There is no dedicated welcome message; after an accepted `hello` the daemon emits a `status` session message with `server_info`, then begins streaming. A refused hello is answered with a `hello.rejected` frame carrying reason, accepted methods, optional message and safe recovery action, followed by the WebSocket close code.

**Top-level WS envelopes** are `hello`, `hello.rejected`, `ping`/`pong`, and `session` (which wraps the rich union of session messages).

Each connection has eight active handler slots and a shared queue bounded by count and bytes. Ordinary RPCs run concurrently. Uploads, terminal and file registrations, push changes and workspace archive or recovery operations run inline when later frames depend on the result. Timeline subscriptions replace the entire socket view and run in order. Diff operations are ordered per subscription ID, so a slow initial Git read leaves other panes free. Disconnect cancels both RPCs and queued Skills work through the connection registry. Shutdown cancels RPCs while connected Skills commands drain.

Connection liveness checks use the top-level JSON `ping`/`pong` envelope, not a session RPC or RFC6455 control ping. Connections ping every 10 seconds, beginning one interval after connecting. The first ping claims an application-ownership lease for that physical socket, all later inbound activity renews it, and the daemon forcibly terminates the socket if the lease expires. A raw socket that never sends an application ping never enters this lease and is not closed for omitting one. Session RPC timeouts are operation failures and must not be treated as proof that the socket is dead.

Every physical send path enforces an 8 MiB outbound high-water mark, including JSON broadcasts, binary terminal frames, and the encrypted relay adapter's asynchronous queue. This sits above the terminal stream's 4 MiB soft backpressure threshold, leaving room for snapshot catch-up before the hard cutoff. JSON is serialized once per broadcast after sockets already at the limit are removed, then its exact byte length is checked for every remaining socket. A frame that would cross the limit is not sent; that physical socket is forcibly terminated without disturbing other sockets attached to the same logical session. Multiple tabs and simultaneous direct and relay paths may legitimately share a connection id.

Client session RPC waits default to 60s so slow relay or mobile networks do not turn a live but delayed daemon response into a false operation failure. Keep connect timeouts, app-level grace windows, explicit diagnostic latency probes, liveness ping timers, and genuinely long-running RPCs separate from this default.

New session RPCs use dotted names with `.request` and `.response` suffixes, such as `checkout.forge.set_auto_merge.request` and `checkout.forge.set_auto_merge.response`. See [rpc-namespacing.md](rpc-namespacing.md) for the convention and migration rules for older flat RPC names.

**Notable session message types:**

- `agent_update` — Agent state changed (status, title, labels)
- `agent_stream` — New timeline event from a running agent
- `workspace_update`, `script_status_update`, `workspace_setup_progress` — Workspace state
- `agent.permission.requested` / `agent_permission_resolved` — Tool-call permission flow
- `agent_deleted`, `agent_archived`, `agent_list`
- `checkout_status_update`, `checkout_diff_update`, and the full `checkout.*` request/response set for git operations

Agent snapshots carry the daemon-owned active turn identity, and turn lifecycle
stream events carry the same `turnId`. The client normalizes status once at the
directory boundary rather than maintaining a second activity model.

- Terminal subscribe/input/capture commands
- Request/response pairs for fetch, list, create, etc., correlated by `requestId`; failures use `rpc_error`

`project.directory.suggest.request` is one daemon-owned filesystem search capability. The daemon
configures the same `searchDirectoryEntries` engine with a root, output format, path-query policy,
entry-kind filters, match mode, blank-query behavior, and hidden-directory traversal policy. A
request without `cwd` searches the host home for absolute project paths; a request with `cwd`
searches that workspace and returns relative entries. Clients may prepend their small host-scoped
recent-project list for bare queries, but must not parse filesystem query syntax or re-filter a
correlated daemon response. The `directories` response field carries the directory paths from the
typed `entries` list for autocomplete consumers.

**Binary frames (terminal stream protocol):**

Terminal I/O is sent as binary WebSocket frames decoded by `decodeTerminalStreamFrame` in `web/src/protocol/binary-frames/terminal.ts`. The layout is:

- 1-byte opcode: `Output (0x01)`, `Input (0x02)`, `Resize (0x03)`, `Snapshot (0x04)`
- 1-byte slot: terminal slot id
- variable payload: bytes for output/input, JSON-encoded `{ rows, cols }` for resize, terminal snapshot for snapshot

Terminal PTY size is last-interacting-client-wins. A client claims the PTY size only when its terminal viewport genuinely changes size or the user focuses/taps the terminal. Passive rendering work — attaching, restoring visibility, font settling, renderer refits, or just looking at a visible terminal — must not send a resize frame. The server does not broadcast resize ownership; the resized PTY redraws through normal output, and every attached client renders that output in its own local viewport.

There is also a separate file-transfer binary frame format in the same directory, used for download/upload streams.

Diff revisions use the same binary channel: `Begin (0x30)` carries the revision, comparison and entry list as JSON, `Bodies (0x31)` carries only the files whose identity changed, and `End (0x32)` carries the budgets and error. `web/src/daemon/diff-frame-assembler.ts` folds them into the same payload the JSON `checkout_diff_update` used to carry, retaining the bodies a revision did not resend.
File downloads keep the existing `FileBegin`/`FileChunk`/`FileEnd` framing and stream 256 KiB chunks
from one stable file handle. Each transfer awaits completion of its own physical WebSocket send before
reading the next chunk; it is scoped to the requesting physical socket and does not queue unrelated
messages or transfers.

### Compatibility rules

There are none to honor locally: app and daemon ship together, so a wire change lands on both sides in the same commit. [protocol-compatibility.md](protocol-compatibility.md) owns the rules and the reasoning.

Delivery follows subscription ownership as defined in
[protocol-compatibility.md](protocol-compatibility.md#subscription-ownership): directory, terminal,
label, and agent-stream events reach only their subscribed sockets. `broadcastSessionMsg` still
delivers its remaining broadcast types to every handshaked socket.
`session.events.set_subscription.request` is answered but not stored, so the subscription list a
client sends has no effect on delivery — do not add a gate there expecting it to be enforced.

## System notifications

Sidebar attention and in-app toasts are independent of OS delivery. For agent and terminal activity, `attention.ComputePlan` suppresses notifications if a present client is watching the target. Otherwise it selects the most recently active client, or Web Push when nobody is present. The two paths never compete for the same event.

The browser stores notification preferences for this device. Open tabs reload settings when another tab changes them, so reconnecting does not renew an old preview policy. By default it shows previews and notifies for permission requests, errors and terminals waiting for input. Both completion events are opt-in. The OS still controls permission, and each Host needs its own Web Push subscription. The daemon applies the [saved device policy](data-model.md#6-push-token-store) **before** encrypting for each recipient. When previews are hidden, no project name, command output or message text goes to that subscription. Notification clicks resolve the agent or terminal against the current Host records, not a cached workspace path.

## Agent lifecycle

The lifecycle states are defined in `web/src/protocol/agent-lifecycle.ts`:

```
initializing → idle ⇄ running
        ↓       ↓        ↓
              error
                ↓
              closed
```

- `initializing` — provider session is being created
- `idle` — has a live session, awaiting the next prompt
- `running` — provider is currently producing a turn
- `error` — last attempt failed; session is still attached
- `closed` — terminal state, no live session

Notes:

- **The agent runtime** (`internal/server/agent_runtime.go`) is the source of truth for live agent
  state and broadcasts updates to all subscribers
- Timeline sequence allocation is append-only with epochs (each run starts a new epoch). The one
  permitted in-place enrichment adds a provider message id to the manager-owned row for an accepted
  prompt; it preserves the row's sequence, content, and timestamp. Storage uses sequence numbers for
  client-side dedup; the default fetch page is 200 items.
- Timeline row `timestamp` values are canonical daemon-owned timestamps. Providers may supply original replay timestamps, but clients must not guess timestamp trust or hide time UI based on local clock heuristics.
- Events stream to connected clients in real time; correctness is backed by authoritative timeline fetches and paged-to-completion catch-up.
- Agent state persists to `$BYSPACE_HOME/agents/{cwd-with-dashes}/{agent-id}.json`. Timeline rows are runtime memory; provider history is the durable transcript authority and resumed agents rebuild from it. That storage path is derived from `cwd`, not from workspace id.

## Right-sidebar boundary: directory-backed vs workspace-owned

Each checkout directory or Git branch has at most one active ordinary Workspace per host (ADR-0001). Each scheduled local run that creates an Agent gets a separate Workspace on the same checkout. Archived records in History, Chief, or separate worktree checkouts can still point at or succeed an earlier checkout. Model B keeps directory-backed facts strictly separate from workspace-owned UI state along **what each piece of state is keyed by**:

**Directory-backed (shared by same-`cwd` workspaces) — keyed by `(serverId, cwd)`, never by `workspaceId`:**

| Surface                 | Key                                                      | Source                                               |
| ----------------------- | -------------------------------------------------------- | ---------------------------------------------------- |
| Git status              | `checkoutStatusQueryKey(serverId, cwd)`                  | `web/src/git/query-keys.ts`                          |
| Git diff                | `checkoutDiffQueryKey(serverId, cwd, mode, baseRef, ws)` | `web/src/git/query-keys.ts`                          |
| Forge change request    | `checkoutPrStatusQueryKey(serverId, cwd)`                | `web/src/git/query-keys.ts`                          |
| Change request timeline | `prPaneTimelineQueryKey({ serverId, cwd, prNumber })`    | `web/src/git/pull-request-panel/query-keys.ts`       |
| File preview content    | `(serverId, cwd, path)` of the live file model           | `web/src/file-pane/live-file/hook.ts`                |
| File explorer listings  | fetched via `listDirectory(workspaceRoot, path)`         | `web/src/file-explorer/use-file-explorer-actions.ts` |

**Workspace-owned (independent per workspace) — keyed by `workspaceId` (falling back to `cwd` only when no `workspaceId` exists):**

| State                        | Key builder / store                                | Source                                               |
| ---------------------------- | -------------------------------------------------- | ---------------------------------------------------- |
| Review draft comments        | `buildReviewDraftKey`                              | `web/src/review/store.ts`                            |
| Working diff comparison      | `workingDiffComparisonKey` (in-memory)             | `web/src/git/working-diff-comparison/state.ts`       |
| Composer attachments         | `buildWorkspaceAttachmentScopeKey`                 | `web/src/attachments/workspace-attachments-store.ts` |
| File explorer nav/open state | `fileExplorer` map keyed `workspace:{workspaceId}` | `web/src/file-explorer/use-file-explorer-actions.ts` |
| File explorer expanded paths | `expandedPathsByWorkspace[workspaceStateKey]`      | `web/src/stores/panel-store/state.ts`                |

`diff-pane.tsx` is the canonical wiring site: it passes `{ serverId, cwd }` to the git queries and `{ serverId, workspaceId, cwd }` to the draft/comparison/attachment scope keys.

**Do not "fix" the sharing away.** Re-keying a directory-backed query by `workspaceId` makes same-`cwd` workspaces diverge (two windows onto the same git tree showing different diffs). Re-keying owned state (drafts, expanded paths) by `cwd` makes them leak between distinct workspaces on the same folder. The `workspaceId`-keyed builders carry a `// workspaceId is opaque; do not parse this key back into a path.` comment — the opaque-id fallback to `cwd` exists only for old payloads without a `workspaceId`, not as a content-sharing mechanism.

One deliberate non-violation: `AgentFileExplorerState.directories`/`files` cache directory listings inside the `workspaceId`-keyed explorer map. Same-`cwd` workspaces therefore keep duplicate caches, but they can never diverge — both fetch the identical directory via `listDirectory(workspaceRoot, …)`. This is duplication, not leakage, and is left as-is.

## Agent providers

Each provider session implements the `ManagedSession` interface in `internal/agent/providers/driver.go`. Provider implementations live in `internal/agent/providers/` (Pi in `internal/agent/pi/`).

The built-in, user-facing providers are Claude Code, Codex, OpenCode, and Pi. Every other agent connects through the generic ACP host (`acp.go`), not a built-in adapter:

| Provider       | Wraps                                | Session format                                     |
| -------------- | ------------------------------------ | -------------------------------------------------- |
| Claude         | Anthropic Agent SDK                  | `~/.claude/projects/{cwd}/{session-id}.jsonl`      |
| Codex          | Codex AppServer (`codex app-server`) | `~/.codex/sessions/{date}/rollout-{ts}-{id}.jsonl` |
| OpenCode       | OpenCode server / CLI                | Provider-managed                                   |
| Pi             | Local Pi RPC process                 | Provider-managed                                   |
| Generic ACP    | ACP host (Copilot, Cursor, custom)   | Provider-managed                                   |
| Mock load test | In-process fake (dev only)           | In-memory                                          |

All providers:

- Handle their own authentication (BySpace does not manage API keys)
- Support session resume via persistence handles
- Map tool calls to a normalized `ToolCallDetail` type
- Expose provider-specific modes (plan, default, full-access)

Agents reach the daemon's own capabilities with the `byspace` CLI, not with provider-delivered tool definitions. `internal/server/agentenv.go` puts the binary on the agent's `PATH` and names the daemon and the agent, so the same CLI works for every provider and there is no per-provider tool adapter to keep in sync.

Tool scope is the calling agent's, not the daemon's. `byspace ls` defaults to the caller's `cwd` and matches that directory and its descendants, so it answers "what else is running here", not "what exists on this host". An orchestrator that needs to see another project must pass an explicit `cwd`; treat the listing as workspace-scoped discovery, never as a global agent registry.

## Data flow: running an agent

1. Client sends `CreateAgentRequestMessage` with config (prompt, cwd, provider, model, mode)
2. Session routes to the agent command port in the daemon
3. The agent runtime creates the agent record and initializes its provider session
4. Provider runs the agent → emits `AgentStreamEvent` items
5. Events append to the agent timeline, broadcast to all subscribed clients
6. Tool calls are normalized to `ToolCallDetail` (shell, read, edit, write, search, etc.)
7. Permission requests flow: agent → server → client → user decision → server → agent

## Storage

`$BYSPACE_HOME` defaults to `~/.byspace`. The most important files:

```
$BYSPACE_HOME/
├── agents/{cwd-with-dashes}/{agent-id}.json   # Agent record
├── projects/projects.json                      # Project registry
├── projects/workspaces.json                    # Workspace registry
├── projects/icons/                             # Custom project icon images
├── schedules/                                  # Scheduled-agent definitions and runs
├── config.json                                 # Daemon config (mutable)
├── access.json                                 # Access policy, accounts, credentials, invitations
├── hosts.json                                  # Connected-host registry (targets stay daemon-side)
├── mcp-server-credentials.json                 # MCP Server credential hashes and metadata
├── agent-mcp-tokens.json                       # Per-agent MCP capability token hashes
├── mcp-server-oauth-key.json                   # MCP OAuth client-ID signing key (lazy)
├── mcp-hub.json                                # MCP Hub settings and credentials (owner-only)
├── daemon-keypair.json                         # Daemon identity for relay/E2EE
├── push-tokens.json                            # Leased Web Push subscriptions and device preferences
├── byspace.sock / byspace.pid                      # Local IPC socket and pidfile
└── daemon.log                                  # Daemon trace logs (rotated)
```

## Deployment models

1. **Local daemon** (default): `byspace daemon start` on `127.0.0.1:6777`.
2. **LAN daemon**: `listen` on a LAN address; the bundled web UI serves `http://daemon-host:6777` same-origin.
3. **Remote + relay**: Daemon behind firewall, relay bridges with E2E encryption
