# Protocol Compatibility

The app and the daemon ship together from this repo and are updated together. There is one maintainer and a fixed set of devices, all kept current. Version drift is not a supported scenario: no compatibility shims, no feature gates for old hosts, no legacy wire names kept alive. A wire change lands on both sides in the same change.

This replaced the old "always compatible" policy (2026-11-17). If the product ever ships to users who update the app and daemon independently, that decision has to be revisited before any release — the wire has no backward-compatibility guarantees.

The contract binds BySpace to BySpace. The repo is a hard fork of Paseo and the
identity migration renamed the wire names (`isPaseoOwnedWorktree` →
`isBySpaceOwnedWorktree`, the `paseo_worktree_*` RPCs, the `paseo.bearer.*`
subprotocol, the old package scope), so a daemon released before that migration
is not a supported peer. There is no shim for it.

## Schema rules

Wire protocol schemas live under `web/src/protocol/` — `messages.ts` plus domain modules. The parity audits parse those modules with the TypeScript compiler AST and resolve imports, re-exports, `.shape` access and `schemaRef` payloads, so splitting a declaration into a domain module does not require changing an audit list. Client-local persistence schemas belong in their state homes (`web/src/stores/`, `web/src/panels/`, `web/src/runtime/replica-cache/`, `web/src/types/host-connection.ts`), not the wire protocol. `scripts/web-layout.test.mjs` enforces this boundary and allows domain-split wire schemas under `web/src/protocol/`; Protocol module guards in `scripts/go-parity-audit.test.mjs` reject import cycles and re-export barrels. New RPC names follow [rpc-namespacing.md](rpc-namespacing.md).

- Change both sides in the same commit. Removing a field, narrowing a type, and flipping optional to required are all allowed — the daemon and app that parse the new shape ship together.
- Wire schemas are pure structural declarations. No `.transform()`, `.catch()`, `.preprocess()`, `.prefault()`, or `.pipe()` on WebSocket message schemas, and no container/item `.default()` - normalization happens in an explicit pass after validation (`web/src/protocol/normalize.ts` and the shipped validation boundary). The reason is in [protocol-validation.md](protocol-validation.md): inbound validators are generated, and the generator only compiles pure schemas; `scripts/go-parity-audit.test.mjs` rejects new impure declarations.
- Plain `z.union()` is forbidden when every branch shares a literal tag. Use `z.discriminatedUnion()`.
- `.default()` belongs on primitive leaves only, never on item schemas, containers, or large inbound payloads.
- A `.strict()` object still rejects unknown keys. That is a design choice about the message's shape, not a compatibility constraint; when the container has to change, change it on both sides.

## server_info.features

`features` on `server_info` carries what the host offers, not which version it is:

- Runtime-state gates stay: `webPush` (VAPID keys configured), `daemonPasswordManagement`, `daemonAccounts`, and `piToolRestrictions` (the built-in Pi bridge is selected). These vary per host at the same version, and WS `server_info` and HTTP `/api/status` publish the same map from one server-owned source. Always-on capabilities have no flag.
- Restricted Agent creation requires `piToolRestrictions: true`. The Host also checks the resolved Pi RPC provider and verifies the generated guard in each session. A custom `BYSPACE_PI_EXTENSION_PATH` disables this capability.
- Version gates don't exist. Don't add a flag to detect an old daemon; there are no old daemons, no `COMPAT(...)` shims, and no legacy pairing/auth/connection-password/host-sync/tunnel fields.
- Pairing, access, Tailscale, connected-host, network-tunnel, and MCP Server message schemas have one shape; fields are required when both sides always send them (for example MCP Server auth/credential/access fields). Access presets are expanded on the client and stored as explicit permissions. `hello` carries the optional `sessionPermissions` ceiling and routed/host-link `producer` identity; `hello.rejected` carries reason, accepted methods, optional message and safe recovery action, and the socket closes with the refusal close code.

## Subscription ownership

The hello names the connection, protocol version, app version, optional device identity/proof,
and optional client capabilities. A schema accepting a message does not establish support for its delivery semantics, so
implement the subscription or decoding behavior where the message is consumed.

Connecting creates no timeline or event demand. Subscriptions own their network membership,
release it on unsubscribe, and restore it after reconnect. Raw message observers inspect traffic
without requesting streams. Application caches and which agents are visible remain caller-owned.

A directory subscription is the `subscribe` object on `agent.list.request` or
`workspace.list.request` (`{}` or `{ subscriptionId? }`, never a boolean); it gates
`agent_update` and `workspace_update`/`project.update` delivery for that socket. Terminal list
events (`terminals_changed`) follow the socket's `terminal.list.subscribe.request` scopes
(`cwd` + optional `workspaceId`, released by `terminal.list.unsubscribe.request`); individual terminal
output streams follow `terminal.subscribe.request` and close on unsubscribe or disconnect. Label
catalog events (`workspace.label.update`) follow the `subscribe` object on
`workspace.label.list.request` (`{ subscriptionId }` with a non-empty id).

An Agent created with `background: true` keeps its own identity in an ordinary Workspace.
The active Agent directory omits background Agents and Agents in background Workspaces
unless `includeBackground: true` is set. Each view has its own cursor. A new subscription
selects the view for that socket. A one-time read leaves its subscription unchanged.
History includes background Agents. Private helpers are excluded from both views and History.

## Relay wire contract

The relay is a separate deployable (hosted Cloudflare Worker, self-hosted Go container), so its wire contract has to be explicit. It is v2 only; v1 (one socket per role) was removed. The relay deploys with the daemon; there is no mixed-version support.

- Endpoint: `GET /ws` upgrade with `role` (`client` | `server`), `serverId`, and `v=2`. `/health` returns `{"status":"ok"}`.
- Missing/invalid params are rejected with HTTP 400 and fixed message strings (`Missing or invalid role parameter`, `Missing serverId parameter`, `Invalid v parameter (expected 2)`).
- One control socket per server (`server-control`), one data socket per connection id (`server:{connectionId}`), many clients per connection id. Clients get `connected`/`disconnected` control notifications; buffered frames (cap 200) flush when the server data socket attaches.
- Frame type is part of the contract: text must arrive as text, binary as binary. Inferring frame kind from payload bytes silently converts the plaintext hello and the daemon rejects the handshake.
- The relay never inspects message payloads beyond plaintext handshake frames; E2EE applies to everything after `e2ee_hello`/`e2ee_ready`.

Behavioral spec: `internal/relay/protocol.go` (the frame router) with two hosts — `internal/relay/relay.go` for the self-hosted relay subcommand and `workers/relay` for the hosted Worker. Both run the same router, so the Worker and the self-hosted relay cannot drift.

## Connected-host offers and host links

- Host targets accept the BySpace connection grammar: TCP/WebSocket, Unix socket, `pipe://`/Windows named pipe, `ssh://` (preserving username, SSH port and `daemonPort`) and relay offers (`#offer=`, `#connect=`, `relay://`) including v2 and v3 offers. Target parsing rejects duplicate or unknown query keys (TCP/WebSocket/relay/SSH), malformed/out-of-range ports and ambiguous forms.
- Relay host links pin the offer's daemon public key and run the same E2EE handshake as client relay connections. V3 offers carry `routeId` (`rt-<base32>`) and optional `minimumSecurityMode: "protected"`; the relay sees the route identifier in place of the plain server id, while the offer key stays local.
- Host links negotiate `flowControl: true` on `hosts.link.open.request`; the responder returns `routeId` plus `flowControl`, and the sender awaits `hosts.link.ack.request` sequence acknowledgments. Channels bound pending bytes/frames (32 MiB / 4096), a physical link shares a 256 MiB pending window, and parent output keeps 64 MiB headroom. Routed sessions carry verified downstream `server_info` identity and producer/source fields, close with structured route codes, and route limits and authority changes close owned routes/channels.
- `/_internal/mcp/agents` is the agent MCP endpoint with `/mcp` remaining the external client endpoint; the retired `/mcp/agents` alias returns 404 and never falls through to SPA HTML.

## QA

If you touched `web/src/protocol`, the question is not "does an old peer still parse this" — it's "did both sides land in the same change, and does `npm run audit` pass". See [qa.md](qa.md).
