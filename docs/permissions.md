# Daemon permissions

The daemon authorizes principals with semantic permissions. RPC names and protocol namespaces are not authority. The completed parity boundaries are recorded in [ADR-0010](adr/0010-parity-completion-boundaries.md).

## Identity and admission

- **Account** — A durable identity the daemon authorizes. The built-in `owner` account owns the daemon; additional accounts are created by invitations or external account upserts. Accounts carry a role (`owner` or `collaborator`), explicit permissions, optional avatar, and metadata.
- **Credential** — Proof material attached to an account or device: a device public key enrolled through a password or invitation, a static MCP Server bearer token, or an OAuth-issued MCP token. Credentials have stable IDs, explicit permissions, creation/last-used/expiry timestamps, and can be revoked individually. Stored secrets are only hashes/fingerprints.
- **Invitation** — An expiring, single-use token issued by a manager. It is stored as a SHA-256 hash and exchanged during `hello` for a new account, device credential, or an additional device on an existing account. Redemption re-checks that the issuer still holds every granted permission.
- **Host password** — The daemon-wide secret set in Devices or `daemon.auth.password` (bcrypt in config, or managed by `BYSPACE_PASSWORD`). Changing it bumps the password version and disconnects sessions and credentials bound to the old version. The minimum policy is 8 characters, non-whitespace, at most 72 UTF-8 bytes, valid UTF-8.
- **Owner IPC** — The local CLI and tray connect through an OS-authenticated owner socket (`0700` directory, `0600` Unix socket, or Windows named pipe DACL) published in the daemon PID record. OS ownership is the credential; no local credential file is created.
- **Agent MCP capability token** — Each launched agent may receive an injected `byspace` HTTP MCP entry for `/_internal/mcp/agents` carrying a per-agent 256-bit token. The registry stores only SHA-256 hashes, binds a valid token to its agent id, rejects a mismatched `callerAgentId` query, requires the agent to be launching or loaded and unarchived, and revokes on close/archive/delete. Local owner IPC and the daemon password remain owner fallbacks (the password path shares the daemon verification limiter and returns 429 when throttled).
- **Agent CLI credential** — Each launched agent receives a per-agent 256-bit credential in `BYSPACE_AGENT_CREDENTIAL` for the WebSocket `agentCredential` door (`workspace.read`, `workspace.write`). Only the SHA-256 digest is persisted; a valid token binds to one active, unarchived agent and is revoked on runtime close/exit, archive and delete, and cleared when the daemon stops. If a revocation cannot delete the credential file, a digest-only tombstone keeps that credential rejected across restarts until startup or a successful retry removes it. Restoring or resuming issues a fresh credential and rejects the old one. It remains separate from the Agent MCP capability token while sharing the same semantic authorization table.
- **Session permission ceiling** — A `hello` may carry `sessionPermissions`. Admission intersects that ceiling with the credential's permissions (and, for a routed or host-link channel, with the parent channel's ceiling); account updates re-apply the ceiling instead of widening the session. A routed session also carries a producer server/source identity, and a caller cannot spoof another caller's source.
- **Access policy** — The daemon is `open` or `protected`. A configured password makes the effective policy protected. `relayRequiresAuth` can additionally require authentication over relay while LAN/Tailscale/direct access stays open. Turning on protection or relay auth from a remote connection without a proven device key is refused (the way-back-in guard) so the caller cannot lock itself out. Policy, permission, account, credential and password changes evict sessions and pending handshakes and revoke affected host channels, host routes, host links and network tunnel tickets/sessions. Committed access changes carry a monotonic revision and apply to live connections and evictions in revision order, so a stale update cannot restore superseded permissions; handshake admission revalidates the principal, policy, password version and agent credential state before registration.
- **Device authentication** — Remote devices generate an Ed25519 keypair in the browser (`byspace-device-auth/1` transcript), request a challenge in `hello`, and answer with a signature covering the challenge, nonce, server ID, password version, and device label. Password admission enrolls the device key; later connections use `device_key` without resending the password. Revoking a credential or account evicts its sessions immediately.
- **Host links and routed sessions** — Host-link channels intersect their permissions with the parent caller and carry a flow-control handshake with bounded queues (32 MiB per channel, 4096 pending frames, 256 MiB shared, acknowledgment sequence and 64 MiB parent backpressure). Per-caller, global and per-link route/channel caps bound fan-out; downstream `server_info` and rejection frames are verified; child channels inherit the parent's credential, proved device and session scope; routed `tunnel_hello` is admitted only with `workspace.write`, a matching caller identity and no scope, and revalidates the live session, account, credential, policy and password version. Host-target parsing rejects duplicate or unknown query keys, malformed ports and malformed values across TCP/WebSocket/relay/SSH targets (including unspecified addresses), and the web client rejects `ssh://` input while keeping stored Remote SSH profiles marked unsupported.

Direct loopback and owner-IPC sessions are owned by the local user. Remote direct, relay, and routed sessions use the same admission rules: relay starts with no authority and must prove its credential in the encrypted `hello` inside the transport; a host with no password refuses anonymous relay sessions unless a device credential, invitation, or agent credential admits the session under policy.

## Permissions

| Permission          | Authority                                                                                                                      |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `daemon.read`       | Daemon status, diagnostics, configuration, update state, and provider data                                                     |
| `daemon.manage`     | Restart, update, configuration changes (including Relay endpoints and Web base URL), providers, skills, Tailscale, and plugins |
| `tunnel.manage`     | Tunnel providers/exposures and connected host network settings                                                                 |
| `access.manage`     | Accounts, credentials, invitations, Pairing links/QR, sessions, access policy, and MCP Server auth                             |
| `workspace.read`    | Projects, workspaces, agents, timelines, files, diffs, and terminal output                                                     |
| `workspace.write`   | Prompts, agent control, files, terminals, git operations, and scripts                                                          |
| `workspace.manage`  | Create, rename, archive, and remove projects and workspaces                                                                    |
| `automation.manage` | Schedules, heartbeats, and loops                                                                                               |

An Agent profile summary is available to callers who can launch Agents (`workspace.write`) or read configuration (`daemon.read`). Provider and model catalog reads (`byspace provider ls`, `byspace provider models`) are available to callers holding either `workspace.read` or `daemon.read`.

Provider quota lists are cached reads under `daemon.read`. An explicit quota refresh requires
`daemon.manage` before dispatch because configured native readers can execute commands. A denied
refresh returns a permission error; it never falls back to executing with read authority.

Agents and terminals use workspace authority. Both can execute code and mutate the workspace, so separate write permissions would claim an isolation boundary the daemon cannot enforce.

Access presets are UI/API conveniences expanded into explicit permissions before they are stored. The MCP Server presets are `read` (`daemon.read`, `workspace.read`), `orchestrate` (adds `workspace.write`), and `full` (adds `workspace.manage`, `automation.manage`). Accounts store only the expanded permissions, so growing a preset never widens an existing grant. UI presets (owner/operator/viewer, collaborator) follow the same rule.

Permissions are additive allows. Missing authority denies the operation. Do not add deny precedence.

A delegating principal can grant only authority it already possesses. Creating tokens, invitations, approval codes, and approving OAuth sign-ins assert that the granted permissions are a subset of the caller's permissions. MCP Server configuration is split: network fields (`enabled`, tunnel, public URL) need `tunnel.manage`; authentication fields need `access.manage`; exposing the default permissions to unauthenticated requests requires the grantor to hold those default permissions.

## Session scopes

An account session can be narrowed with a `SessionScope`: `projectIds`, `workspaceIds`, and `pathPrefixes`. Operation classification still decides what an operation needs; scope checking runs after the permission check and rejects resource-bearing messages whose IDs, paths, agent/workspace/terminal/schedule lookups, or file/config/clone/directory targets fall outside the scope. Scope also filters outbound session events and directory/list entries to in-scope resources, and unknown resource-bearing outbound message types fail closed for scoped sessions. Scope cannot widen permissions, and `access.manage` session-scope changes themselves are checked against the caller's authority.

## MCP Server

MCP Server access is a separate credential surface with the same permission model:

- Static bearer tokens and OAuth-issued tokens are stored as credential records with explicit permissions, optional expiry, auth kind, redirect host for OAuth, and last-used timestamps.
- The `/mcp` catalog exposes 40 top-level tools with precise input schemas and structured output shapes; tool definitions are filtered by permission before exposure, and every invocation calls the same Go command/query port as the corresponding WebSocket operation under the credential's permissions. The tool result comes directly from the command/query; broadcasts stay notifications and never serve as RPC results.
- Per-agent MCP capability tokens authenticate `/_internal/mcp/agents` with the same agent authority as the WebSocket `agentCredential` door (`workspace.read`, `workspace.write`); both doors use the same semantic authorization table. A token binds to one active/unarchived agent, rejects a mismatched `callerAgentId`, and is revoked on close/archive/delete. Owner IPC and the daemon password are owner fallbacks, with password checks sharing the throttled limiter (429 when throttled).
- OAuth 2.1 sign-in uses PKCE, signed stateless client registration, short-lived single-use authorization codes, owner approval decisions, and owner-minted approval codes. Approval codes are single-use, expiring, and bounded; pending sign-ins are bounded and expire; approval-expiry removals are pushed on timers.
- With both bearer tokens and OAuth off, requests receive `auth.defaultPermissions`. A tunnel exposure refuses to open while both methods are off.
- Tunnel-exposed MCP uses a loopback-only listener with only MCP/OAuth routes and the same auth checks; it never exposes daemon APIs, WebSocket, or the web UI. The configured public URL accepts and normalizes a trailing slash and case before exposure.

## MCP Hub and plugin authentication

Two areas stay outside this model by decision ([ADR-0009](adr/0009-pairing-and-authorization-match-upstream.md), [ADR-0010](adr/0010-parity-completion-boundaries.md)): the **MCP Hub** remains BySpace's own stdio tools server configured hosts-wide, and **plugin authentication/runtime** is not ported (built-in Cloudflare Tunnel and Tailscale Funnel providers are native Go registrations, not plugins). Plugin tools/resources that need external credentials continue to own their auth configuration; they do not gain Hub integration or upstream plugin-authentication RPCs.

## Resources and enforcement

Permissions are daemon-wide today; session scopes cover the workspace/project/path attenuation described above. Future resource grants may select workspaces or agents, but operation classification remains inside the authorization module.

Inbound classification is exhaustive by test, not by type: `InboundPermission` and `InboundUnrestricted` are runtime maps (`internal/authz/table.go`), and `TestEveryWSRouteIsClassified` (`internal/server/authz_coverage_test.go`) walks the dispatcher routes and fails if any is missing. An unclassified operation is denied (`internal/authz/authz.go`), so a new RPC fails closed until someone classifies it. Classify what the operation actually touches; do not add an entry that is merely convenient.

The parity checklist against the upstream reference, including the permanent exclusions above, is in [pairing-parity.md](pairing-parity.md).
