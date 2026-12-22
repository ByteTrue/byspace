# Daemon permissions

The daemon authorizes principals with semantic permissions. RPC names and protocol namespaces are not authority.

## Identity and admission

- **Account** — A durable identity the daemon authorizes. The built-in `owner` account owns the daemon; additional accounts are created by invitations or external account upserts. Accounts carry a role (`owner` or `collaborator`), explicit permissions, optional avatar, and metadata.
- **Credential** — Proof material attached to an account or device: a device public key enrolled through a password or invitation, a static MCP Server bearer token, or an OAuth-issued MCP token. Credentials have stable IDs, explicit permissions, creation/last-used/expiry timestamps, and can be revoked individually. Stored secrets are only hashes/fingerprints.
- **Invitation** — An expiring, single-use token issued by a manager. It is stored as a SHA-256 hash and exchanged during `hello` for a new account, device credential, or an additional device on an existing account. Redemption re-checks that the issuer still holds every granted permission.
- **Host password** — The daemon-wide secret set in Devices or `daemon.auth.password` (bcrypt in config, or managed by `BYSPACE_PASSWORD`). Changing it bumps the password version and disconnects sessions and credentials bound to the old version. The minimum policy is 8 characters, non-whitespace, at most 72 UTF-8 bytes, valid UTF-8.
- **Owner IPC** — The local CLI and tray connect through an OS-authenticated owner socket (`0700` directory, `0600` Unix socket, or Windows named pipe DACL) published in the daemon PID record. OS ownership is the credential; no local credential file is created.
- **Agent MCP capability token** — Each launched agent may receive an injected `byspace` HTTP MCP entry for `/_internal/mcp/agents` carrying a per-agent 256-bit token. The registry stores only SHA-256 hashes, binds a valid token to its agent id, rejects a mismatched `callerAgentId` query, requires the agent to be launching or loaded and unarchived, and revokes on close/archive/delete. Local owner IPC and the daemon password remain owner fallbacks (the password path shares the daemon verification limiter and returns 429 when throttled).
- **Access policy** — The daemon is `open` or `protected`. A configured password makes the effective policy protected. `relayRequiresAuth` can additionally require authentication over relay while LAN/Tailscale/direct access stays open. Policy changes evict sessions that no longer qualify and revoke affected network tunnel tickets/sessions.
- **Device authentication** — Remote devices generate an Ed25519 keypair in the browser (`byspace-device-auth/1` transcript), request a challenge in `hello`, and answer with a signature covering the challenge, nonce, server ID, password version, and device label. Password admission enrolls the device key; later connections use `device_key` without resending the password. Revoking a credential or account evicts its sessions immediately.

Direct loopback and owner-IPC sessions are owned by the local user. Remote direct, relay, and routed sessions use the same admission rules: relay starts with no authority and must prove its credential in the encrypted `hello` inside the transport; a host with no password refuses relay sessions unless a device credential or invitation admits them under policy.

## Permissions

| Permission          | Authority                                                                         |
| ------------------- | --------------------------------------------------------------------------------- |
| `daemon.read`       | Daemon status, diagnostics, configuration, update state, and provider data        |
| `daemon.manage`     | Restart, update, configuration changes, providers, skills, Tailscale, and plugins |
| `tunnel.manage`     | Relay, tunnel providers/exposures, connected host network settings                |
| `access.manage`     | Accounts, credentials, invitations, sessions, access policy, and MCP Server auth  |
| `workspace.read`    | Projects, workspaces, agents, timelines, files, diffs, and terminal output        |
| `workspace.write`   | Prompts, agent control, files, terminals, git operations, and scripts             |
| `workspace.manage`  | Create, rename, archive, and remove projects and workspaces                       |
| `automation.manage` | Schedules, heartbeats, and loops                                                  |

An Agent profile summary is available to callers who can launch Agents (`workspace.write`) or read configuration (`daemon.read`). Provider and model catalog reads (`byspace provider ls`, `byspace provider models`) are available to callers holding either `workspace.read` or `daemon.read`.

Agents and terminals use workspace authority. Both can execute code and mutate the workspace, so separate write permissions would claim an isolation boundary the daemon cannot enforce.

Access presets are UI/API conveniences expanded into explicit permissions before they are stored. The MCP Server presets are `read` (`daemon.read`, `workspace.read`), `orchestrate` (adds `workspace.write`), and `full` (adds `workspace.manage`, `automation.manage`). Accounts store only the expanded permissions, so growing a preset never widens an existing grant. UI presets (owner/operator/viewer, collaborator) follow the same rule.

Permissions are additive allows. Missing authority denies the operation. Do not add deny precedence.

A delegating principal can grant only authority it already possesses. Creating tokens, invitations, approval codes, and approving OAuth sign-ins assert that the granted permissions are a subset of the caller's permissions. MCP Server configuration is split: network fields (`enabled`, tunnel, public URL) need `tunnel.manage`; authentication fields need `access.manage`; exposing the default permissions to unauthenticated requests requires the grantor to hold those default permissions.

## Session scopes

An account session can be narrowed with a `SessionScope`: `projectIds`, `workspaceIds`, and `pathPrefixes`. Operation classification still decides what an operation needs; scope checking runs after the permission check and rejects resource-bearing messages whose IDs, paths, agent/workspace lookups, or file/config targets fall outside the scope. Scope cannot widen permissions, and `access.manage` session-scope changes themselves are checked against the caller's authority.

## MCP Server

MCP Server access is a separate credential surface with the same permission model:

- Static bearer tokens and OAuth-issued tokens are stored as credential records with explicit permissions, optional expiry, auth kind, redirect host for OAuth, and last-used timestamps.
- Per-agent MCP capability tokens authenticate `/_internal/mcp/agents` with the same agent authority as the WebSocket `agentCredential` door (`workspace.read`, `workspace.write`); both doors use the same semantic authorization table.
- Every MCP tool invocation runs through the daemon's normal semantic authorization grammar, scoped to the permissions of the credential that proved the request. Tool definitions are filtered by permission before exposure.
- OAuth 2.1 sign-in uses PKCE, signed stateless client registration, short-lived single-use authorization codes, owner approval decisions, and owner-minted approval codes. Approval codes are single-use, expiring, and bounded; pending sign-ins are bounded and expire.
- With both bearer tokens and OAuth off, requests receive `auth.defaultPermissions`. A tunnel exposure refuses to open while both methods are off.
- Tunnel-exposed MCP uses a loopback-only listener with only MCP/OAuth routes and the same auth checks; it never exposes daemon APIs, WebSocket, or the web UI.

## MCP Hub and plugin authentication

Two areas stay outside this model by decision ([ADR-0009](adr/0009-pairing-and-authorization-match-upstream.md)): the **MCP Hub** remains BySpace's own stdio tools server configured hosts-wide, and **plugin authentication** is not ported. Plugin tools/resources that need external credentials continue to own their auth configuration; they do not gain Hub integration or upstream plugin-authentication RPCs.

## Resources and enforcement

Permissions are daemon-wide today; session scopes cover the workspace/project/path attenuation described above. Future resource grants may select workspaces or agents, but operation classification remains inside the authorization module.

Inbound classification is exhaustive by test, not by type: `InboundPermission` and `InboundUnrestricted` are runtime maps (`internal/authz/table.go`), and `TestEveryWSRouteIsClassified` (`internal/server/authz_coverage_test.go`) walks the dispatcher routes and fails if any is missing. An unclassified operation is denied (`internal/authz/authz.go`), so a new RPC fails closed until someone classifies it. Classify what the operation actually touches; do not add an entry that is merely convenient.

The parity checklist against the upstream reference, including the permanent exclusions above, is in [pairing-parity.md](pairing-parity.md).
