# Data Model

## Project identity

Projects are allocated for the exact root selected by the caller, normalized lexically with `path.resolve` (never `realpath`). New project IDs are opaque `prj_<16 hex>` values. Existing IDs are stable and are never rekeyed. An active exact root is idempotent; archived-only matches do not resurrect an old project. Workspace `projectId` is stable membership: reconciliation may update git-derived kind and branch metadata, but never rehomes a workspace or changes a project's root, ID, or default name.

`projectKey` is a persisted, opaque equivalence key used only to group the same logical project
across hosts. It is separate from the host-local `projectId`; today's producer prefers a normalized
Git remote and otherwise uses the local project root. Consumers never derive it from live Git.
Creation persists it with the project.

`kind` and `projectKey` are mutable metadata, not identity. Workspace reconciliation watches active project roots and
updates those fields and `updatedAt` when Git facts change, preserving the project's ID, root path,
names, and workspace foreign keys. Attached workspaces are independently refreshed
from their own cwd, so an explicit project root never implies a workspace checkout. Empty projects
are observed too.

The workspace registry model defines placement once: initial directory/worktree construction,
mutable reconciliation fields, and the persisted-to-wire checkout projection. Its update policy
preserves `baseBranch` while deriving `displayName` from runtime Git/directory state (`branch` ->
detached-HEAD short SHA -> basename; Chief keeps its Home identity). Directory opens, Agent imports, and worktree creation must enforce the same
[one active Workspace per branch and directory](adr/0001-one-workspace-per-branch.md) rule when registering a checkout. The workspace record is the durable placement authority: `cwd` is the exact
execution directory, while `worktreeRoot` is the backing checkout root. They intentionally differ for
an exact subproject inside a worktree. Archive, restore, branch auto-name, and descriptor flows
consume those persisted facts rather than rediscovering ownership from a directory that may already
be gone. Reconciliation refreshes mutable placement facts (`kind`, `branch`, `displayName`,
`worktreeRoot`), but never changes `projectId`, `cwd`, or `baseBranch`.
Workspace archive runs lifecycle teardown from the exact `cwd` but removes only the backing
`worktreeRoot` after its last active reference disappears. Worktree recovery recreates that backing
checkout from `mainRepoRoot`, then restores the relative path from `worktreeRoot` to `cwd`.

BySpace uses **file-based JSON persistence** instead of a traditional database. `internal/store` owns five responsibility domains — configuration, projects/workspaces, labels, Agents, and schedules — exposed as embedded services on `Store` and sharing one lock and JSON persistence path. Records decode and encode through `internal/home` (`ReadJSONFile`, `EncodeJSON`, `WriteJSONFile`): reads strip an optional UTF-8 BOM, writes produce indented newline-terminated JSON through an atomic temp-file rename, and unreadable data propagates to the caller instead of being overwritten. There is no schema-versioning or migration framework.

All server-side stores live under `$BYSPACE_HOME` (defaults to `~/.byspace`).

## Pairing, access and connectivity storage

- `config.json`: `daemon.listen` persists the main listener plus any extra (including Tailscale) listeners as a comma-separated list; `daemon.auth.password` stores the bcrypt hash on disk (the config RPC view omits `auth`; `server_info` exposes only `passwordConfigured`/`passwordManagedByEnv`); `daemon.mcpServer` stores `enabled`, `tunnelProviderId`, `publicUrl` (trailing slash/case normalized), and `auth.{bearerTokens,oauth,defaultPermissions}`.
- `access.json`: access policy (`mode`, `relayRequiresAuth`, `updatedAt`), accounts (built-in `owner` plus invitations/external upserts, labels, roles, explicit permissions, metadata, avatar revision, revocation), credential records with hashed public material and metadata, and invitations storing only the SHA-256 token hash and target. Account avatars are stored under `accounts/avatars/`.
- `hosts.json`: daemon-side connected-host registry keyed by registration IDs with source keys for idempotent adds; connection targets stay daemon-side and are not echoed to clients.
- `mcp-server-credentials.json`: MCP Server bearer/OAuth credentials. Only the SHA-256 hash of each secret is persisted (plaintext tokens are returned once at creation), with explicit permissions, timestamps, auth kind, redirect host, and expiry. Last-used updates are throttled; malformed/unreadable entries grant nothing and are omitted.
- `agent-mcp-tokens.json`: per-agent MCP capability tokens for `/_internal/mcp/agents`, indexed by agent id with only the SHA-256 token hash and issue time persisted. Plaintext exists only in daemon memory long enough to inject the launch config; revoked on close/archive/delete and cleared when the daemon stops. Malformed entries grant nothing.
- `agent-credentials/{sha256(agentId)}.json`: per-agent WebSocket CLI credentials (mode 0600 files in a 0700 directory), storing only the agent id and SHA-256 token digest. Plaintext exists only in daemon memory and the launched agent's environment; revoked on runtime close/exit, archive and delete, and cleared when the daemon stops. When deletion fails, a digest-only `{sha256(agentId)}.revoked` tombstone keeps the old token rejected across restarts and is removed by startup cleanup or a successful retry. Restoring or resuming the agent issues a fresh credential and rejects the old one. Malformed entries grant nothing.
- `mcp-server-oauth-key.json`: created on first OAuth use; a damaged key makes OAuth sign-in unavailable instead of being silently replaced, because a replacement signs every registered client out.
- Browser device keys live in browser local storage (`@byspace:device-keypair-v1`), never in the daemon home. The owner IPC endpoint lives in the OS runtime directory (0700) and is published in the daemon PID lock; Windows uses a per-run named pipe with an owner-only protected DACL. It is not stored in `$BYSPACE_HOME`.

## Store Surface Rules

Store APIs own persistence atomicity and should not make services coordinate raw reads and writes. A good store method maps cleanly to one SQL statement or one SQL transaction, even when the current implementation is JSON files. If a caller needs a queue, lock, read-merge-write loop, or uniqueness race workaround, that behavior belongs behind the store surface.

All five domains share one mutex. Create, reactivate, restore and label commits serialize, and create/restore paths recheck active workspace constraints inside that lock rather than trusting a caller's earlier check. Mutation paths repair an orphaned workspace `projectId` when they touch its directory instead of leaving the directory blocked by a dangling foreign key. Cross-file writes snapshot the files they change and restore earlier files when a later synchronous write fails, returning the original error joined with any rollback failure. Label catalog and workspace assignment commits also write a durable journal so a process exit between files completes on startup; see [Workspace label catalog](#workspace-label-catalog).

Agent IDs are validated single path segments. A move to another cwd writes the new record and removes stale copies of that ID; if the write or cleanup fails the previous files are restored and the error is returned. Listings skip corrupt or filename-mismatched agent records and deduplicate by ID (newest `updatedAt` wins), while targeted reads and writes surface a corrupt target instead of treating it as missing. Targeted lookups scan filenames rather than parsing unrelated agent records; full-record scans remain for listings and blast-radius-sensitive cascades.

---

## Directory layout

```
$BYSPACE_HOME/
├── config.json                          # Daemon configuration (listen, auth.password bcrypt, mcpServer, providers, ...)
├── config.lock                          # Cross-process lock for config.json writers
├── server-id                            # Stable daemon identifier (plain text, "srv_<base64url>")
├── daemon-keypair.json                  # E2EE keypair for relay (mode 0600)
├── web-push-keys.json                   # Web Push VAPID keypair (mode 0600)
├── access.json                          # Access policy, accounts, credential hashes, invitations (mode 0600)
├── accounts/
│   └── avatars/
│       └── {sha256(accountId)}.bin      # Account avatar image (mode 0600)
├── hosts.json                           # Outbound connected-host registrations (mode 0600; never stores target secrets in responses)
├── mcp-server-credentials.json          # MCP Server token/OAuth credential metadata and secret hashes only (mode 0600)
├── agent-mcp-tokens.json                # Per-agent MCP capability token hashes only (mode 0600)
├── agent-credentials/                   # Per-agent CLI credential records (mode 0700; files 0600)
│   ├── {sha256(agentId)}.json           # Agent id and SHA-256 token digest only
│   └── {sha256(agentId)}.revoked        # Digest-only tombstone after a failed deletion, removed on cleanup
├── mcp-server-oauth-key.json            # 32-byte OAuth client-ID signing key, base64url JSON (created lazily, mode 0600)
├── mcp-hub.json                         # MCP Hub settings and credentials (owner-only)
├── provider-catalog.json                # Cached provider catalog snapshots
├── byspace.pid                          # Daemon PID lock file
├── daemon.log                           # Default log file (path configurable)
├── agents/
│   └── {sanitized-cwd}/
│       └── {agentId}.json               # One file per agent
├── agent-inputs/
│   └── {sha256(agentId)}.json           # Recent accepted agent message references (bounded)
├── deliveries/
│   └── {sha256(agentId)}/
│       └── {sha256(messageId)}.json     # Durable message delivery receipt
├── chief-inbox.json                     # Chief delegation receipts and pending inbox events
├── chief/                               # Chief workspace; see "Chief workspace"
├── schedules/
│   └── {scheduleId}.json                # One file per schedule
├── terminal-sessions.json               # Terminal tab identity and loss reporting
├── terminal-workers/                    # Owner-only transfer and cleanup capabilities
├── projects/
│   ├── projects.json                    # Project registry
│   ├── workspaces.json                  # Workspace registry
│   ├── labels.json                      # Shared host-local label catalog
│   ├── labels-commit.json               # Transient recovery journal for a cross-file label commit
│   └── icons/
│       └── {sha256(projectId)}.bin      # Host-local custom project icon image
├── workspaces/                          # Managed workspace directories
├── worktrees/                           # Default root for new BySpace worktrees
├── push-tokens.json                     # Web Push subscriptions
└── backups/
    ├── byspace-backup-*.tar.gz          # Rolling snapshots of core home data
    └── .last-sha256                     # Deduplication digest of the last snapshot
```

The `agents/{sanitized-cwd}/` directory name is derived from the agent's `cwd` by stripping the filesystem root and replacing path separators with `-` (Windows drive letters become a `C-` style prefix). Persistent stores write atomically by writing a temp file in the target directory and then renaming it into place.

---

## 1. Agent Record

**Path:** `$BYSPACE_HOME/agents/{project-dir}/{agentId}.json`

Each agent is stored as a separate JSON file, grouped by project directory. The directory name derived from `cwd` is only a layout bucket: distinct directories that sanitize to the same name stay separate records because every operation keys by validated agent ID and stores `cwd` in the record.

| Field                | Type                                     | Description                                                                                                                                                                                                                                   |
| -------------------- | ---------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `id`                 | `string`                                 | UUID, primary key                                                                                                                                                                                                                             |
| `provider`           | `string`                                 | Agent provider (`"claude"`, `"codex"`, `"opencode"`, etc.)                                                                                                                                                                                    |
| `cwd`                | `string`                                 | Working directory the agent operates in                                                                                                                                                                                                       |
| `workspaceId`        | `string?`                                | Owning workspace id — the single source of ownership. Every agent is stamped with one at create time. Runtime code never infers ownership or status from cwd: status is computed per `workspaceId`, and same-cwd siblings are independent.    |
| `createdAt`          | `string` (ISO 8601)                      | Creation timestamp                                                                                                                                                                                                                            |
| `updatedAt`          | `string` (ISO 8601)                      | Last update timestamp                                                                                                                                                                                                                         |
| `lastActivityAt`     | `string?` (ISO 8601)                     | Last activity timestamp                                                                                                                                                                                                                       |
| `lastUserMessageAt`  | `string?` (ISO 8601)                     | Last user message timestamp                                                                                                                                                                                                                   |
| `title`              | `string?`                                | User-visible title                                                                                                                                                                                                                            |
| `manualTitleSet`     | `boolean?`                               | True when the user explicitly supplied or edited the title; prevents async auto-title from overwriting it                                                                                                                                     |
| `autoTitleApplied`   | `boolean?`                               | True once the background naming pipeline has written an auto-generated title                                                                                                                                                                  |
| `labels`             | `Record<string, string>`                 | Key-value labels (default `{}`). BySpace uses the persisted `byspace.parent-agent-id` for parentage and client-scoped `byspace.open-agent-tab.*` labels while managed subagent tabs are open — see [agent-lifecycle.md](./agent-lifecycle.md) |
| `metadata`           | `Record<string, unknown>?`               | Agent-owned JSON values. A patch replaces each supplied top-level value and null deletes the key. Independent of labels and Provider persistence.                                                                                             |
| `lastStatus`         | `AgentStatus`                            | One of: `"initializing"`, `"idle"`, `"running"`, `"error"`, `"closed"`. `closed` means the record is resumable but has no live provider runtime; archive remains represented separately by `archivedAt`.                                      |
| `lastModeId`         | `string?`                                | Last active mode ID                                                                                                                                                                                                                           |
| `config`             | `SerializableConfig?`                    | Agent session configuration (see below)                                                                                                                                                                                                       |
| `runtimeInfo`        | `RuntimeInfo?`                           | Live runtime state (see below)                                                                                                                                                                                                                |
| `features`           | `AgentFeature[]?`                        | Provider-reported features (toggles/selects)                                                                                                                                                                                                  |
| `persistence`        | `PersistenceHandle?`                     | Handle for resuming sessions                                                                                                                                                                                                                  |
| `lastError`          | `string?` (nullable)                     | Last error message, if any                                                                                                                                                                                                                    |
| `requiresAttention`  | `boolean?`                               | Whether the agent needs user attention                                                                                                                                                                                                        |
| `attentionReason`    | `"finished" \| "error" \| "permission"?` | Why attention is needed                                                                                                                                                                                                                       |
| `attentionTimestamp` | `string?` (ISO 8601)                     | When attention was flagged                                                                                                                                                                                                                    |
| `internal`           | `boolean?`                               | Whether this is a system-internal agent                                                                                                                                                                                                       |
| `archivedAt`         | `string?` (ISO 8601)                     | Soft-delete timestamp                                                                                                                                                                                                                         |
| `background`         | `boolean?`                               | Hides the agent from default listings without archiving it                                                                                                                                                                                    |

### Nested: SerializableConfig

| Field              | Type                       | Description                                                    |
| ------------------ | -------------------------- | -------------------------------------------------------------- |
| `title`            | `string?`                  | Configured title                                               |
| `modeId`           | `string?`                  | Configured mode                                                |
| `model`            | `string?`                  | Configured model                                               |
| `thinkingOptionId` | `string?`                  | Thinking/reasoning level                                       |
| `featureValues`    | `Record<string, unknown>?` | Feature preference overrides                                   |
| `extra`            | `Record<string, any>?`     | Provider-specific config                                       |
| `systemPrompt`     | `string?`                  | Custom system prompt                                           |
| `env`              | `Record<string, string>?`  | Extra environment for the agent process; BySpace identity wins |

### Nested: RuntimeInfo

| Field              | Type                       | Description                    |
| ------------------ | -------------------------- | ------------------------------ |
| `provider`         | `string`                   | Active provider                |
| `sessionId`        | `string?`                  | Active session ID              |
| `model`            | `string?`                  | Active model                   |
| `thinkingOptionId` | `string?`                  | Active thinking option         |
| `modeId`           | `string?`                  | Active mode                    |
| `extra`            | `Record<string, unknown>?` | Provider-specific runtime data |

### Nested: PersistenceHandle

| Field          | Type                   | Description                                                           |
| -------------- | ---------------------- | --------------------------------------------------------------------- |
| `provider`     | `string`               | Provider that owns the session                                        |
| `sessionId`    | `string`               | Session ID for resumption                                             |
| `nativeHandle` | `any?`                 | Provider-specific handle (Codex thread ID, Claude resume token, etc.) |
| `metadata`     | `Record<string, any>?` | Extra metadata                                                        |

### Nested: AgentFeature (discriminated union on `type`)

**Toggle:**

| Field         | Type       |
| ------------- | ---------- |
| `type`        | `"toggle"` |
| `id`          | `string`   |
| `label`       | `string`   |
| `description` | `string?`  |
| `tooltip`     | `string?`  |
| `icon`        | `string?`  |
| `value`       | `boolean`  |

**Select:**

| Field         | Type                  |
| ------------- | --------------------- |
| `type`        | `"select"`            |
| `id`          | `string`              |
| `label`       | `string`              |
| `description` | `string?`             |
| `tooltip`     | `string?`             |
| `icon`        | `string?`             |
| `value`       | `string \| null`      |
| `options`     | `AgentSelectOption[]` |

---

## Runtime-only Terminal Sessions

Terminals are live daemon state, not persisted JSON records. A terminal carries a `workspaceId` while it is running; workspace-scoped terminal lists include only terminals with the matching `workspaceId`. Legacy live terminals without an owner remain visible to unscoped terminal reads but contribute to no workspace status.

Terminal activity contributes to the workspace status bucket **per `workspaceId`**: a working terminal drives `running` onto the workspace it carries only. Same-`cwd` siblings are untouched; terminal visibility is likewise `workspaceId`-scoped.

A user Terminal has two separate records under the daemon home. `terminal-sessions.json` stores tab identity, directory, Workspace, name and title. It is never a launch recipe. A tab without a verified live session appears as a loss with an explicit New terminal action.

`terminal-workers/` holds short-lived private credentials. Keep this directory out of exports, logs and support bundles. The active daemon keeps only cleanup authority on disk until a graceful same-image handoff. A successful claim retires the transfer secret. See [ADR 0008](adr/0008-one-executable-owns-its-lifecycle.md#transfer-contract) for the ownership boundary.

---

## 2. Daemon Configuration

**Path:** `$BYSPACE_HOME/config.json`

Single file, decoded as JSON and validated by `internal/store/config_validation.go` before writes.
In Go, `store.LoadDaemonConfig()` returns the unwrapped `daemon` map directly (never index
`cfg["daemon"]`; `internal/store/daemon_config_guard_test.go` checks this), and
`store.SaveDaemonConfig(patch)` merges patches into `daemon`.

### Project configuration filenames

Projects use `byspace.json`. There is no fallback filename and no conflict case: a project has at
most one config file.

`agents.skills.selection` is the daemon host's orchestration-skill preference. Missing means
`{ mode: "all" }`. Installed state is not persisted; the daemon derives it from its three managed
skill directories and keeps config plus filesystem convergence behind one serialized owner.

`byspace reload` reads and validates this file once inside the daemon. That snapshot drives resolution,
classification, application, and reload bookkeeping. `DaemonConfigStore` owns applying runtime-safe
fields and their removal/default semantics; session handlers and the CLI only relay the structured
result. Normal config patches persist only the requested fields, so launch overrides and resolved
defaults never leak into the file. Startup-only fields remain compared with the daemon's launch
snapshot so a mixed edit can apply its live subset and still name the paths that require restart.

```
{
  version: 1,
  daemon: {
    listen: "127.0.0.1:6777",
    hostnames: true | string[],
    trustedProxies: true | string[], // defaults to ["loopback"]
    git: { maxProcessesPerSecond: number, maxProcessConcurrency: number },
    appendSystemPrompt: string,    // appended to supported provider system/developer prompts
    agentProfiles: AgentProfile[],        // named agent launch bundles; omitted means none
    cors: { allowedOrigins: string[] },
    relayEndpoints: RelayEndpoint[], // ordered daemon-wide list; pre-populated official entry disabled by default
    update: {                      // the daemon's own update cadence; read on every pass
      autoCheck: boolean,          // look the newest release up on a schedule; default true
      autoDownload: boolean,       // a scheduled check installs what it finds; default true
      idleAutoRestart: boolean,    // relaunch into an installed update once nothing is busy; default true
      checkIntervalMinutes: number // default 360
    },
    auth: { password: string }    // bcrypt hash, optional
  },
  app: {
    baseUrl: string                  // canonical Web base URL that Pairing links open; independent of relayEndpoints
  },
  worktrees?: {
    root?: string            // optional root for new worktrees; defaults to $BYSPACE_HOME/worktrees
    servicePorts?: {         // optional dynamic service port allocation policy
      range?: string         // inclusive range, e.g. "3000-4000"
      portScript?: string    // executable that receives service/workspace context and prints one TCP port
    }
  },
  agents: {
    skills?: {
      selection?: { mode: "all" } | { mode: "custom", skills: string[] }
    },
    // ProviderOverrideSchema. Custom provider IDs must declare `extends` (a built-in, an
    // opt-in native provider, another configured provider, or `"acp"`) and `label`. See `provider-config.ts`.
    providers: Record<providerId, ProviderOverride>,
    metadataGeneration: {
      providers: [{ provider, model?, thinkingOptionId? }],
      instructions?: string          // host-wide guidance; trimmed, removed when blank
    },
    idleRuntimeCleanup: boolean   // close idle provider runtimes; default true
  },
  chief: {
    workspace?: string,             // defaults to $BYSPACE_HOME/chief
    provider?: string,
    providerOptions?: object,
    model?: string,
    thinkingOptionId?: string,
    modeId?: string,
    timezone?: string,              // IANA name; only schedules use it
    timezoneMode?: "auto" | "manual",
    sessionTtlMinutes?: number,     // idle archive window; 0 disables
    telegram?: { enabled, token, allowFrom, defaultChatId, defaultSessionKey, groupReplyAll, showThinking, showTools },
    heartbeat?: { enabled: boolean, intervalMins: number },
    dream?: { enabled: boolean, intervalHours: number, cron?: string, modelOverride?: string }
  },
  log: {
    level, format,
    console: { level, format },
    file: { level, path, rotate: { maxSize, maxFiles } }
  }
}
```

`relayEndpoints` entries carry `id`, `label`, `address`, `useTls`, `internalAddress`, `internalUseTls`, and `enabled`. Addresses normalize to a lowercase `host:port` with the port implied by TLS; invalid entries and duplicate normalized addresses are rejected. An absent key materializes the disabled official entry, and an explicitly empty list stays empty.

All fields are optional with sensible defaults. `internal/store/config_validation.go` validates the
flat config: it rejects a non-boolean `idleRuntimeCleanup`, and `validateChiefConfig` rejects an
unknown `chief.timezone`, a `chief.timezoneMode` outside `auto`/`manual`, a negative
`chief.sessionTtlMinutes`, and non-positive heartbeat or Dream intervals. `agents.idleRuntimeCleanup`
is persisted under `agents` and read as the flat `idleRuntimeCleanup` key.

### Profile lists

`agentProfiles` is a whole-list field: a config patch replaces the
array, never merges entries, so a client sends the complete next list on every add, edit, reorder
and remove. List order is the display order.

Agent profiles have no defaults, so absent and empty both mean none.

Validation covers fields the daemon acts on. Unknown keys are preserved on write so one component
does not erase configuration owned by another.

`agents.metadataGeneration.providers` sets the model order for daemon-side metadata tasks such as workspace titles, branch names, commit messages, and PR drafts. A non-empty list is Manual: only those entries are tried, in order. An empty list is Automatic: BySpace picks a model itself. `agents.metadataGeneration.instructions` is the host-wide guidance edited under Settings → Host → Workspaces → Metadata generation; it is trimmed on save, removed when blank, and added to every metadata prompt alongside per-project instructions.

### Git process limits

Git process limits are global to one daemon. The start-rate limit defaults to `64` processes per
second, and the concurrency limit defaults to `8`:

```json
{
  "daemon": {
    "git": {
      "maxProcessesPerSecond": 64,
      "maxProcessConcurrency": 8
    }
  }
}
```

`maxProcessesPerSecond` limits Git process starts in any one-second interval. The allowance can
start as a burst; it does not wait for earlier processes to exit. `maxProcessConcurrency` limits
the number of Git processes that have started but not exited. Every Git command uses both limits,
including initial workspace reads, filesystem-triggered refreshes, background checks, and explicit
requests.

Environment variables override `config.json`:

| Environment variable                   | Setting                 |
| -------------------------------------- | ----------------------- |
| `BYSPACE_GIT_MAX_PROCESSES_PER_SECOND` | `maxProcessesPerSecond` |
| `BYSPACE_GIT_MAX_PROCESS_CONCURRENCY`  | `maxProcessConcurrency` |

Run `byspace reload`
after changing `config.json`. Environment changes require a daemon restart; the launch environment
remains authoritative during reload.

---

## 3. Schedule

**Path:** `$BYSPACE_HOME/schedules/{id}.json`

One file per schedule. ID is 8 hex characters. Listing skips corrupt files and files whose stored `id` does not match the filename so one bad record cannot stop the remaining schedules from ticking; a targeted read surfaces the parse error, and saving refuses to overwrite a damaged or mismatched file.

| Field       | Type                                  | Description                      |
| ----------- | ------------------------------------- | -------------------------------- |
| `id`        | `string`                              | 8-char hex ID                    |
| `name`      | `string?`                             | Human-readable name              |
| `prompt`    | `string`                              | The prompt to send               |
| `cadence`   | `ScheduleCadence`                     | Timing (see below)               |
| `target`    | `ScheduleTarget`                      | What to run (see below)          |
| `status`    | `"active" \| "paused" \| "completed"` | Current state                    |
| `createdAt` | `string` (ISO 8601)                   |                                  |
| `updatedAt` | `string` (ISO 8601)                   |                                  |
| `nextRunAt` | `string?` (ISO 8601)                  | Next scheduled execution         |
| `lastRunAt` | `string?` (ISO 8601)                  | Last execution time              |
| `pausedAt`  | `string?` (ISO 8601)                  | When paused                      |
| `expiresAt` | `string?` (ISO 8601)                  | Auto-expire time                 |
| `maxRuns`   | `number?`                             | Max executions before completing |
| `runs`      | `ScheduleRun[]`                       | Execution history                |

### Nested: ScheduleCadence (discriminated union on `type`)

- `{ type: "cron", expression: string, timezone?: string }` — canonical cadence for new writes; absent `timezone` means UTC
- `{ type: "every", everyMs: number }` — fixed rolling interval

The `--every` flag is sugar over five-field cron, so it cannot express anything cron cannot: the duration must be whole minutes, and it must land on a cron-representable step — below an hour it divides 60 evenly (`2m` → `*/2 * * * *`; `7m` fails), at or above an hour it is whole hours dividing 24 evenly (`6h` → `0 */6 * * *`; `90m` and `5h` fail). Anything else exits with `UNREPRESENTABLE_CADENCE` and asks for `--cron`. The floor is one minute — there is no sub-minute schedule.

### Nested: ScheduleTarget (discriminated union on `type`)

- `{ type: "agent", agentId: string }` — send to existing agent
- `{ type: "new-agent", config: { provider, cwd, modeId?, model?, thinkingOptionId?, title?, providerOptions?, featureValues?, systemPrompt? } }` — create a new agent

### Nested: ScheduleRun

| Field          | Type                                   | Description             |
| -------------- | -------------------------------------- | ----------------------- |
| `id`           | `string`                               | Run ID                  |
| `scheduledFor` | `string` (ISO 8601)                    | Intended execution time |
| `startedAt`    | `string` (ISO 8601)                    |                         |
| `endedAt`      | `string?` (ISO 8601)                   |                         |
| `status`       | `"running" \| "succeeded" \| "failed"` |                         |
| `agentId`      | `string?` (UUID)                       | Agent used for this run |
| `output`       | `string?`                              | Agent output text       |
| `error`        | `string?`                              | Error message if failed |

---

## 4. Project Registry

**Path:** `$BYSPACE_HOME/projects/projects.json`

Array of project records.

| Field                | Type                        | Description                                                                                                                                |
| -------------------- | --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| `projectId`          | `string`                    | Host-local primary key; new records use opaque `prj_<16 hex>` IDs                                                                          |
| `projectKey`         | `string \| null`            | Persisted opaque cross-host grouping key, assigned when the project is created                                                             |
| `rootPath`           | `string`                    | Exact lexically normalized selected root; never realpathed                                                                                 |
| `kind`               | `"git" \| "non_git"`        | Mutable Git observation about `rootPath`, never a membership key                                                                           |
| `displayName`        | `string`                    | Selected-root basename, stable across remote and Git changes                                                                               |
| `customName`         | `string \| null`            | User-set override layered over `displayName`. Null means "use the derived name".                                                           |
| `customIconRevision` | `string \| null`            | Identifies the host-local custom icon stored under `projects/icons/`. Null means the icon is discovered by scanning the project directory. |
| `createdAt`          | `string` (ISO 8601)         |                                                                                                                                            |
| `updatedAt`          | `string` (ISO 8601)         |                                                                                                                                            |
| `archivedAt`         | `string \| null` (ISO 8601) | Soft-delete timestamp; required nullable                                                                                                   |

Uploading a file and pasting a website or image URL are two ways of _acquiring_ the same custom
icon. The client fetches URL imports and sends their bytes through the upload RPC. The daemon never
receives or fetches the URL; it validates the uploaded bytes, stores them, and records a new
`customIconRevision`. Going back to automatic deletes the stored image, as does removing the
project. The icon bytes and the project record commit together: if the registry write fails, the
previous icon bytes (or absence) are restored.

Active exact roots are idempotent using lexical platform-equivalence semantics. Existing IDs
remain stable, including duplicate roots; reconciliation never
merges them, transfers names, archives them, or moves workspace foreign keys. An explicit
workspace `projectId` is authoritative when it names an active project, regardless of cwd
containment. Archived-only exact-root records are not resurrected by explicit add/open; a fresh
opaque project is allocated instead. Agent restore is separate and restores the agent's existing
workspace together with its owning project.

---

## 5. Workspace Registry

**Path:** `$BYSPACE_HOME/projects/workspaces.json`

Array of workspace records. A Workspace can belong to a Project or use a standalone directory allocated by the daemon. The No project group exists only in the sidebar.

| Field                          | Type                                                         | Description                                                                                                                                                                                   |
| ------------------------------ | ------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `workspaceId`                  | `string`                                                     | Opaque stable identifier (`wks_<hex>`), generated independently of the directory. MUST NOT be treated as a path; compare by exact equality. Use the `cwd` field for directory access.         |
| `projectId`                    | `string`                                                     | FK to Project.projectId, empty for standalone managed directories                                                                                                                             |
| `cwd`                          | `string`                                                     | Exact execution directory selected for agents, files, scripts, and setup                                                                                                                      |
| `kind`                         | `"local_checkout" \| "worktree" \| "directory"`              | Mutable checkout classification                                                                                                                                                               |
| `displayName`                  | `string`                                                     | Derived display name from runtime state: current Git `branch`, short commit SHA (detached HEAD), or directory/project name (Chief keeps its dedicated Home label)                             |
| `branch`                       | `string \| null`                                             | The current Git branch for git-backed workspaces (`null` when detached or non-Git); placement reconciliation updates both `branch` and `displayName`                                          |
| `branchAutoNameEligible`       | `boolean?`                                                   | True on a fresh prompt-created branch-off worktree that started with a generated slug (no explicit branch) until renamed or manually touched                                                  |
| `initialAutoBranch`            | `string?`                                                    | Initial slug branch name captured at creation so async branch auto-naming skips checkouts that already moved elsewhere                                                                        |
| `worktreeRoot`                 | `string \| null`                                             | Backing checkout/worktree root. May differ from `cwd` for exact subprojects and remains persisted after the worktree is deleted so restore can reproduce the placement.                       |
| `baseBranch`                   | `string \| null`                                             | Normalized branch the BySpace worktree was created from; null for directories, local checkouts, and checkout-branch worktrees                                                                 |
| `isBySpaceOwnedWorktree`       | `boolean`                                                    | Whether BySpace owns and may remove/recreate the backing `worktreeRoot`                                                                                                                       |
| `mainRepoRoot`                 | `string \| null`                                             | Main repository root for worktree checkouts, independent of both exact `cwd` and backing `worktreeRoot`                                                                                       |
| `createdAt`                    | `string` (ISO 8601)                                          |                                                                                                                                                                                               |
| `updatedAt`                    | `string` (ISO 8601)                                          |                                                                                                                                                                                               |
| `archivedAt`                   | `string \| null` (ISO 8601)                                  | Soft-delete; required nullable                                                                                                                                                                |
| `archiveRequestId`             | `string?`                                                    | Request that archived this workspace. Undo must match it before canceling or restoring. Restore clears it.                                                                                    |
| `autoArchivedChangeRequestUrl` | `string \| null`                                             | Change request whose merged state triggered auto-archive. Restore replaces it with the current merged change request, when present, so repeated snapshots cannot archive the workspace again. |
| `labels`                       | `string[]?`                                                  | Normalized display names assigned from this host's shared label catalog. Missing means unlabelled.                                                                                            |
| `pinnedAt`                     | `string \| null` (ISO 8601)                                  | Pinned-to-top-of-sidebar timestamp; null means "not pinned"                                                                                                                                   |
| `untrustedSource`              | `{ kind: "change_request", forge, number, headRepository }?` | Provenance captured when a cross-repository change request creates the workspace. Missing means repository automation is allowed; explicit setup removes the field.                           |
| `title`                        | `string?`                                                    | User-visible workspace title layered over the derived `displayName`                                                                                                                           |
| `metadata`                     | `Record<string, unknown>?`                                   | Structured JSON workspace metadata map, patched by MCP/workspace tools                                                                                                                        |
| `background`                   | `boolean?`                                                   | Hides the workspace from default listings and the sidebar without archiving it                                                                                                                |
| `isBySpaceOwnedDirectory`      | `boolean?`                                                   | Standalone managed workspace directory created without a project                                                                                                                              |
| `parentWorkspaceId`            | `string?`                                                    | Creation ancestry, independent of placement                                                                                                                                                   |

> **Opaque-ID invariant:** `workspaceId` is opaque identity, never a filesystem path. Filesystem and git operations take `cwd`/`workspaceDirectory` only — never the id.

### Workspace label catalog

**Path:** `$BYSPACE_HOME/projects/labels.json`

The catalog is shared by every workspace on one host. A definition contains a display name and one
of the ten identity colour names (`WORKSPACE_LABEL_COLORS` in
`web/src/protocol/workspace-labels.ts`); trimmed, collapsed, case-insensitive name identity is
unique within that file. Definitions have no portable ID or principal owner and remain after their
last assignment. Editing a label takes a new name, a new colour, or both in one commit, so the two
fields cannot land half-applied. Workspaces store label names, so a rename and a delete rewrite
workspace assignments through one serialized compound commit while a recolour is catalog-only; a
rename onto a name the host already has is refused rather than merged.

Only a missing catalog starts a new sequence. Repair an unreadable or malformed catalog before
retrying. Each catalog revision and its definitions share one atomic write. A cross-file assignment
commit first writes `labels-commit.json` with the target catalog, target workspace records, and
before/after digests, then updates workspaces and catalog and removes the journal. Clients receive
label updates only after both files hold the target revision; workspace broadcasts follow the same
commit. Store startup completes a valid journal before any workspace or catalog is published,
including when the process exits between the two file writes or after both writes but before
journal removal. Recovery rejects a malformed journal or a live file whose digest matches neither
the before nor the after image, preserving the journal and both files as evidence and reporting the
uncertain-storage error on label and workspace reads until repaired. The recovered catalog keeps the
target generation and sequence, so a restarted daemon starts its label update journal at the
recovered head and older client cursors fall back to a snapshot. If a synchronous catalog write
fails, the store restores the previous assignments. If that restore also fails, the next label
operation retries it after storage is repaired and refuses to overwrite intervening workspace edits.

`projectId` is still a real FK: workspace records should have a matching project record. Read-only
history surfaces tolerate transient orphaned workspaces by omitting those rows so one bad FK cannot
blank the whole History screen, but mutation paths should repair or remove the orphaned state rather
than treating it as valid.

---

## 6. Push Token Store

**Path:** `$BYSPACE_HOME/push-tokens.json`

Each array entry holds a serialized browser subscription (`token`), its `preferences`, `locale` and a 48-hour `expiresAt` lease. Registration replaces the entry for that endpoint and acknowledges the atomic write. A browser reconnect renews the lease with the device’s saved preferences. Entries without a current lease or preview policy receive nothing. A permanent 404 or 410 removes only the matching registration, not a replacement that arrived during delivery.

---

## 7. Daemon meta files

These small files are persisted under `$BYSPACE_HOME` for daemon identity and runtime coordination.

| Path                  | Format                                                         | Notes                                                                             |
| --------------------- | -------------------------------------------------------------- | --------------------------------------------------------------------------------- |
| `server-id`           | Plain text, e.g. `srv_<base64url>`                             | Stable per-`$BYSPACE_HOME` daemon ID. Overridable via `BYSPACE_SERVER_ID`.        |
| `daemon-keypair.json` | `{ v: 2, publicKeyB64, secretKeyB64 }` (libsodium box keypair) | E2EE relay identity. Written with mode `0600`. Regenerated if file is unreadable. |
| `byspace.pid`         | JSON `{ pid, startedAt, ... }`                                 | PID lock; prevents two daemons sharing one `$BYSPACE_HOME`.                       |
| `daemon.log`          | Go `log/slog` output                                           | Default location; path/rotation configurable via `log.file` in `config.json`.     |

---

## Chief workspace

The daemon keeps [delegation receipts](agent-lifecycle.md#relationships) in `chief-inbox.json` under the daemon home, outside the editable Chief workspace. Entries refer to the original Agent and turn or request. Dream and memory restore leave them alone.

**Path:** `$BYSPACE_HOME/chief` (`store.HomeWorkspaceDirName`), or `chief.workspace` when set.

Chief runs in this directory. `chief.EnsureWorkspace` creates missing files from bundled templates,
repairs obsolete ByChief commands and paths, and refreshes the [context region](adr/0004-chief-context-region-in-agents-md.md)
in `AGENTS.md`.

New workspaces keep the assistant's identity in `SOUL.md`, outreach preferences in `USER.md` and local tool notes in the Wiki. Existing custom `IDENTITY.md`, `PROACTIVITY.md` and `TOOLS.md` still apply. Update a fact where it already lives. Reopening the workspace preserves user instructions and only upgrades recognized bundled skills.

Use the Journal to find decisions by archive date. The event itself may have happened earlier. Journal retention keeps checkpoints that Dream has not processed or a registered Chief session has not received. Existing daily notes remain readable. For an exact quote, check the original conversation.

| Path                               | Written by           | Notes                                                                                            |
| ---------------------------------- | -------------------- | ------------------------------------------------------------------------------------------------ |
| `AGENTS.md`                        | BySpace              | The region between the `BYCHIEF:CONTEXT` markers is generated; the rest is the user's.           |
| `SOUL.md`                          | Chief session, Dream | Identity, voice and standing rules. An existing custom identity takes precedence.                |
| `USER.md`                          | Chief session, Dream | User facts and preferences, including when to reach out. A preference does not schedule work.    |
| `HEARTBEAT.md`                     | User, Chief session  | Heartbeat prompt file; never in the context region.                                              |
| `memory/MEMORY.md`                 | Chief session, Dream | Long-term memory; in the context region unless it still equals the template.                     |
| `memory/wiki/`                     | Chief session, Dream | Reference pages; never in the context region.                                                    |
| `memory/scratchpad.md`             | Chief session        | Session notes; never journalled, committed, or in the context region.                            |
| `memory/history.jsonl`             | Runtime only         | Journal of checkpoints; a session write is blocked.                                              |
| `memory/.cursor`                   | Runtime only         | Cursor the next checkpoint takes.                                                                |
| `memory/.dream_cursor`             | Runtime only         | Last cursor Dream processed; also tracked by the memory repository.                              |
| `memory/.archive_position.json`    | Runtime only         | Per provider timeline, the last position the archiver consumed.                                  |
| `memory/.checkpoint_delivery.json` | Runtime only         | Per Chief session, the last journal cursor delivered to a provider turn that started.            |
| `.agents/skills/<name>/SKILL.md`   | Chief session, Dream | Workspace skills; summarised in the context region.                                              |
| `prompts/dream.md`                 | User                 | Optional Dream prompt override.                                                                  |
| `.git/`                            | Runtime              | Tracks `SOUL.md`, `USER.md`, `memory/MEMORY.md`, `memory/wiki/` and `memory/.dream_cursor` only. |

---

## Client-side stores (App)

These live in the browser's `localStorage` (through `@/platform/local-storage-async`) or `IndexedDB`, not on the daemon filesystem.

### Keying convention: directory-backed vs workspace-owned

Right-sidebar client state splits on whether it is determined by the directory or owned by the workspace (two workspaces can share one `cwd`). The split is enforced by the cache key, so changing a key changes the sharing semantics — see [architecture.md](architecture.md#right-sidebar-boundary-directory-backed-vs-workspace-owned) for the full table.

- **Directory-backed** (shared by same-`cwd` workspaces): keyed by `(serverId, cwd)`. Git status/diff, GitHub PR status, PR timeline, file preview content. These are TanStack Query caches, not persisted stores.
- **Workspace-owned** (independent per workspace): keyed by `workspaceId`, with `cwd` used only as a fallback when no `workspaceId` is present. Review draft comments (`@byspace:review-draft-store`), diff-mode overrides (in-memory), workspace composer attachments, and file-explorer nav/expand state. The `workspaceId` part of these keys is **opaque** — never parse it back into a path.

### Replica row store

The durable client replica uses IndexedDB. Rows use the
compound key `(serverId, kind, id)`; kinds are `agent`, `workspace`, `project`, `timeline`, and
`checkpoint`. Directory entities have individual rows, timelines use the agent id, and the checkpoint
uses the singleton id.

The store is a typed persistence boundary. It returns values to directory and timeline owners and
accepts their explicit commits; it never reads or writes UI state. Reads are scoped to the requested
host, kinds, and ids. Opening a cached workspace uses exact workspace and project keys rather than a
directory scan. One invalid row is deleted and returned as a miss without affecting other rows.
An invalid directory row and its affected checkpoint cursor are repaired in one transaction, so a
later launch cannot accept a checkpoint for a partial baseline. Directory changes and their
checkpoint are also applied in one transaction.

The cache is capped at 32 MiB and evicts whole hosts in least-recently-written order. Budget
bookkeeping may scan opaque row sizes during a deferred write, never during host registry startup or
before a requested cache row can paint. The row store is not encrypted. A cached timeline can contain
source code, prompts, and tool output; encrypted-at-rest storage is a separate security decision.

### Browser host registry

The browser host registry is `@byspace:daemon-registry`, an array of `HostProfile` records validated against `StoredHostRegistrySchema` and normalized on load. Each Host stores its label, appearance, shared host password, `connections` array in device-local priority order (Relay routes with an optional label plus direct/socket/pipe/SSH/routed routes), and `pinnedConnectionId` (`string | null`). Relay route identity uses the normalized endpoint and TLS setting; pasting a Pairing link appends or updates a Relay route in place while preserving host metadata and the shared credential. There is no legacy host parser, unreadable-entry backup, or migration path: a registry that fails validation is discarded and the device re-pairs.

### Draft Store

**localStorage key:** `byspace-drafts` (version 2)

```typescript
{
  drafts: Record<draftKey, {
    input: { text: string, images: AttachmentMetadata[] },
    lifecycle: "active" | "abandoned" | "sent",
    updatedAt: number,     // epoch ms
    version: number        // optimistic concurrency
  }>,
  createModalDraft: DraftRecord | null
}
```

### Attachment Store (Web)

**IndexedDB database:** `byspace-attachment-bytes`, object store: `attachments`

Stores binary attachment blobs keyed by attachment ID.

### AttachmentMetadata

| Field         | Type      | Description                    |
| ------------- | --------- | ------------------------------ |
| `id`          | `string`  | Unique attachment ID           |
| `mimeType`    | `string`  | MIME type                      |
| `storageType` | `string`  | Storage backend identifier     |
| `storageKey`  | `string`  | Key within the storage backend |
| `createdAt`   | `number`  | Epoch ms                       |
| `fileName`    | `string?` | Original filename              |
| `byteSize`    | `number?` | Size in bytes                  |
