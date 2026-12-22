# Daemon permissions

The daemon authorizes principals with semantic permissions. RPC names and protocol namespaces are not authority.

## Model

```text
principal -> grants
    |
    +-- authenticated by a device or service credential
    `-- opens a session with equal or narrower authority
```

A principal is the durable identity the daemon authorizes. A credential proves that a device or service represents it. Keep them separate so you can rotate credentials, attach more than one device, and revoke a linked service without inventing daemon user accounts.

A pairing invitation is neither. It is an expiring, single-use exchange that creates a principal and credential with the permissions selected by its issuer.

A connection that arrives through the relay starts with no permissions. The relay data socket is dialed by the daemon, so it never passes the HTTP bearer check, and the pairing offer that opens it carries the server id and public key but not the password. The connection proves the password inside the encrypted channel (`auth.password.submit.request`) before it can send anything else; a daemon with no password set refuses the socket. A daemon opening a tunnel proves its identity with its own key instead, and the target allows it only through a local grant (`tunnel-grants.json`) that is never synced.

## Permissions

| Permission          | Authority                                                                  |
| ------------------- | -------------------------------------------------------------------------- |
| `daemon.read`       | Daemon status, diagnostics, configuration, update state, and provider data |
| `daemon.manage`     | Restart, update, configuration changes, providers, skills, and plugins     |
| `tunnel.manage`     | Relay, service tunnel, public endpoint relationships, and daemon tunnels   |
| `access.manage`     | Pairing invitations, principals, credentials, grants, and revocation       |
| `workspace.read`    | Projects, workspaces, agents, timelines, files, diffs, and terminal output |
| `workspace.write`   | Prompts, agent control, files, terminals, git operations, and scripts      |
| `workspace.manage`  | Create, rename, archive, and remove projects and workspaces                |
| `automation.manage` | Schedules, heartbeats, and loops                                           |

An Agent profile summary is available to callers who can launch Agents (`workspace.write`) or read configuration (`daemon.read`). It includes selection notes and launch options. The daemon keeps the creation-only prompt out of the summary.

Provider and model catalog reads (`byspace provider ls`, `byspace provider models`) are available to callers holding either `workspace.read` or `daemon.read`: launched agents need them to choose a provider or model, while the responses carry only catalog metadata and never provider `env` or daemon configuration.

Provider quota lists are cached reads under `daemon.read`. An explicit quota refresh requires
`daemon.manage` before dispatch because configured native readers can execute commands. A denied
refresh returns a permission error; it never falls back to executing with read authority.

Agents and terminals use workspace authority. Both can execute code and mutate the workspace, so separate write permissions would claim an isolation boundary the daemon cannot enforce.

Owner, operator, and viewer are UI presets expanded into explicit permissions. Do not persist them as roles. Adding a permission must not silently widen an existing principal.

Permissions are additive allows. Missing authority denies the operation. Do not add deny precedence.

## Resources

Permissions are daemon-wide today. Future grants may select workspaces or agents, but operation classification remains inside the authorization module:

```ts
type Grant = {
  permission: Permission;
  resource: { kind: "daemon" } | { kind: "workspace"; ids: string[] };
};
```

A delegating principal can grant only authority it already possesses. A session may attenuate its principal's grants but cannot widen them.

Workspace-scoped grants require every resource-bearing operation and outbound observation to enforce the same workspace boundary. File preview currently accepts any daemon-readable regular file, so it must gain resource enforcement before workspace-specific access ships.

Inbound classification is exhaustive by test, not by type: `InboundPermission` is a runtime map (`internal/authz/table.go:12`), and `TestEveryWSRouteIsClassified` (`internal/server/authz_coverage_test.go`) walks the dispatcher's routes and fails if any is missing. An unclassified operation is denied (`internal/authz/authz.go:82`), so a new RPC fails closed until someone classifies it. Classify what the operation actually touches; do not add an entry that is merely convenient.
