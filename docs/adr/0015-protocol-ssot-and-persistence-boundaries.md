# Use one wire contract and one home layout

The daemon and Web app [ship together](../protocol-compatibility.md). Maintaining independent TypeScript validators, Go payloads and file-name lists makes a missed field or moved file hard to detect. Wire shapes and local storage have different owners; sharing one schema between them would couple unrelated changes.

## Wire contracts

Keep pure structural schemas in domain modules. Normalize defaults and transform values outside validation. Make [parity checks](../go-parity-audit.md) follow references across modules before moving declarations. Migrate request and response pairs together by domain under the [RPC naming convention](../rpc-namespacing.md). Keep dynamic features and remove constant version flags.

The production generator depends on [a three-message experiment](https://github.com/ByteTrue/byspace/issues/403): `server_info`, `workspace.worktree.create.request` and `providers_snapshot_update`. Require matching acceptance and rejection, useful diagnostics, reproducible Go DTOs and TypeScript validators, a clean compile and measured build cost without modifying installed dependencies. If the experiment fails, retain the current checks and revise the design. Retire each manual check only when its replacement detects the same mismatches.

## Home data

Keep human-readable [JSON records](../data-model.md). Store and Backup share one home layout, with an explicit allow-list for backup. The storage operation owns coordination across configuration, projects and workspaces, labels, Agents and schedules. For label assignments, a recoverable commit must cover both the catalog and affected workspaces. If recovery cannot establish a consistent state, preserve the evidence and report the error rather than replacing the catalog. Ordinary write rollback alone cannot recover a process interruption.
