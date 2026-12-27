# Use one wire contract and one home layout

The daemon and Web app [ship together](../protocol-compatibility.md). Maintaining independent TypeScript validators, Go payloads and file-name lists makes a missed field or moved file hard to detect. Wire shapes and local storage have different owners; sharing one schema between them would couple unrelated changes.

## Wire contracts

Keep pure structural schemas in domain modules. Normalize defaults and transform values outside validation. Make [parity checks](../go-parity-audit.md) follow references across modules before moving declarations. Migrate request and response pairs together by domain under the [RPC naming convention](../rpc-namespacing.md). Keep dynamic features and remove constant version flags.

The generator proved the direction on the [three-message experiment](https://github.com/ByteTrue/byspace/issues/403) and now covers the landed production scope: 448 messages across 16 domains are generated from the canonical Zod schemas into TypeScript validators/types and Go DTOs plus the embedded Go structural contract; the three `project.config` messages with custom `.refine()` predicates remain explicitly unsupported rather than carrying a second hand-written contract. Client request, response and event validation uses the generated registries with zod-aot only as the documented fallback for transport control envelopes and those unsupported messages. Go request handlers decode through generated DTOs in the completed domains (`access`, `chief-messages`, `daemon-config`, `hosts-messages`, `mcp-server`, `tunnels`), while the remaining request domains and Go response/event constructors retain the local handlers and `map[string]any` payloads documented in [protocol-validation.md](../protocol-validation.md). Keep retiring manual checks only when the generated replacements detect the same mismatches; normalized consumer types and the rendering-only attachment fallback stay explicit exceptions with behavior tests.

## Home data

Keep human-readable [JSON records](../data-model.md). Store and Backup share one home layout, with an explicit allow-list for backup. The storage operation owns coordination across configuration, projects and workspaces, labels, Agents and schedules. For label assignments, a recoverable commit must cover both the catalog and affected workspaces. If recovery cannot establish a consistent state, preserve the evidence and report the error rather than replacing the catalog. Ordinary write rollback alone cannot recover a process interruption.
