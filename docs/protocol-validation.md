# Protocol Validation

The client validates inbound WebSocket messages with generated domain validators instead of runtime Zod on the hot path. Zod remains the authoring source of truth for schemas and TypeScript types.

The reason is mobile performance. A captured 353 KB provider snapshot cost about 10.9 ms and 5.9 MB allocated per message for `JSON.parse` plus Zod on Hermes. After moving provider-model normalization out of the schema so zod-aot could compile the hot subtree, the generated validator path measured about 2.5 ms and 1.2 MB allocated.

## Runtime Path

`web/src/protocol/validation/ws-outbound.ts` is the shipped boundary. For a `{ type: "session", message }` envelope whose message type is one of the 448 generated session messages, it validates `message` with `generatedOutboundProtocolSchemas`, wraps the validated message back into the session envelope, and runs the explicit post-validation normalizer `normalizeWSOutboundMessage` from `web/src/protocol/messages.ts`. The zod-aot compiled `WSOutboundMessageSchema` remains the fallback for the transport-level control envelopes (`pong`, `hello.challenge`, `hello.rejected`, `tunnel_ready`, `tunnel_error`) and the three explicitly non-generatable `project.config` messages. It never repairs invalid data or re-validates the generated result. Both the runtime Zod schemas and the generated validator compile the same pure structural declarations; defaults, fallbacks, and unknown-value degradation run once after validation through `web/src/protocol/normalize.ts` and the domain normalizers.

Generated validators follow each schema's declared unknown-key policy: default strip objects drop unknown keys, passthrough objects keep them, catchall objects validate their catchall schema, and strict objects reject unknown keys. The wire format is unchanged.

Keep normalization at the consumer boundary. Wire schemas preserve raw values: for example an unusable display hostname or version stays on the wire and becomes null in `parseServerInfoStatusPayload`, and unknown mergeability or metadata values are preserved until their domain normalizer degrades them. Attachment validation preserves the wire context kind; the composer and daemon client decide which kinds to keep. Direct schema `.parse()` calls return the structural wire shape, not consumer defaults.

## Codegen Ownership

`web/src/protocol` and `scripts/` own generation.

- `web/src/protocol/codegen/ws-outbound.compile.ts` is the build-time zod-aot discovery entry.
- `scripts/generate-validation-aot.mjs` runs the exact-pinned compiler and applies the small local compiler patches before generation.
- `scripts/watch-validation-aot.mjs` reruns generation while editing protocol sources.
- `web/src/protocol/generated/validation/ws-outbound.aot.ts` is generated runtime code and is gitignored.
- `web/src/protocol/validation/ws-outbound-schema-metadata.ts` is runtime schema metadata for zod-aot fallback/default references.
- `scripts/generate-protocol-domain.mjs` extracts the production structural contract from the canonical Zod declarations through `scripts/protocol-source.mjs` and generates the checked-in Go DTOs (`internal/protocol/protocoldto/*.gen.go`), the embedded Go structural contract (`internal/protocol/protocoldto/contract.gen.go`), and TypeScript validator/types (`web/src/protocol/generated/domains/*.gen.ts`, `shared.gen.ts`, plus the `index.gen.ts` registries) for every production protocol domain declared in `PROTOCOL_DOMAINS`. The canonical Zod schemas stay the single authoring source; no second handwritten contract is stored. All domains are generated except the three `project.config.{write.request,read.response,write.response}` messages whose `BySpaceConfigRaw` schema uses custom `.refine()` port-range predicates; `UNSUPPORTED_PROTOCOL_MESSAGES` records those non-generatable messages explicitly and stays guarded against stale entries, while they remain on the canonical Zod/zod-aot path. TypeScript shared types and validation runtime live once in `shared.gen.ts`, and domain files import and re-export them instead of redeclaring them; protocol modules re-export generated wire types (normalized consumer types are explicitly documented exceptions). The generated registries separate inbound requests and outbound responses/events, and the client send path validates every migrated request through `generatedInboundProtocolSchemas`. In Go, `internal/protocol/protocoldto/validate.go` evaluates the generated contract for `ValidateProtocolMessage`, `ValidateProtocolType`, `DecodeProtocolMessage` and the handler-boundary `DecodeProtocolRequest`; the `access`, `chief-messages`, `daemon-config`, `hosts-messages`, `mcp-server` and `tunnels` request domains now decode all request messages through their generated DTOs and consume the decoded fields. The remaining Go request domains (`agent-messages`, `agent-payloads`, `checkout-messages`, `daemon-messages`, `file-messages`, `mcp-hub-rpc`, `provider-messages`, `schedule-rpc`, `terminal-messages`, `workspace-messages`) still decode local handler structs, and most Go response/event constructors still build `map[string]any` payloads; the generated response DTO types exist, and Go outbound emit parity stays on its existing audit. `internal/server/workspace_first_agent.go` validates `firstAgentContext` through the generated `FirstAgentContext` contract rather than a second hand-written attachment schema.
- Domain generation supports pure structural objects (strip, passthrough, strict and catchall), discriminated and plain unions (including boolean or enum discriminator tags and intersection metadata fields), string enums/literals, scalar literals, nullability/optionality, primitive-leaf defaults, arrays, records with key constraints, `z.json()`, GUID strings, regex patterns/flags, trim, numeric and length bounds, recursive references and all string/number constraints present in the migrated schemas; unsupported modifiers such as custom refinements or transforms fail explicitly instead of approximating them. `npm run generate:protocol` regenerates these artifacts, `npm run check:protocol-generated` verifies them, and `npm run generate:validators` runs both zod-aot and domain generation.

Generation runs automatically before `web`'s `dev`, `build`, `typecheck`, and `pretest` scripts for zod-aot (plus root `npm run generate:validators` and `npm run watch:validators`). Committed domain artifacts are guarded against drift by `scripts/protocol-domain-codegen.test.mjs`.

## Regression Tests

zod-aot is exact-pinned and young enough that compiler patches are treated as part of the protocol tree. `web/src/protocol/validation/ws-outbound.test.ts` keeps small regression tests for the patched cases:

- discriminated-union branch output must propagate `.default()` fields
- nested checkout variants must accept boolean tags, reject string lookalikes and require both roots for a BySpace worktree. The pinned compiler builds a string-keyed switch for direct literal tags and drops nested branches. The generator uses sequential validation for non-string or nested discriminators.
- current sequential item routing must accept `tool_call`-like status branches
- generated runtime imports must keep `.js` extensions for packaged Node ESM
- the generated WebSocket envelope accepts a minimal valid message and rejects a corrupted one
- the generated and runtime validators agree on pure structural schemas, including omitted containers, open future values, and rejected malformed containers
- the shipped validation boundary applies the explicit normalizer after validation without repairing invalid input
- `scripts/protocol-domain-codegen.test.mjs` keeps generation deterministic, rejects stale committed artifacts, guards every union message as generated or explicitly unsupported, compares generated TypeScript validators with the canonical Zod schema on boundary inputs and minimal/full valid samples across all 448 migrated messages, rejects generated domain files that redeclare a type across domains, rejects protocol modules that redeclare a generated type name unless the type is an explicit normalized-consumer exception, tracks completed and remaining Go request-decoder domains explicitly, checks the first-agent contract wiring, and registers any script-level complexity suppression with its reason. `web/src/protocol/workspace-worktree-create.test.ts` covers defaults, nullable fields, every attachment variant, malformed inputs and issue paths at the consumer boundary; `internal/protocol/protocoldto/generated_contract_test.go` covers generated Go DTO decoding across domains and `internal/protocol/protocoldto/validate_test.go` covers generated Go contract validation and normalization.

## Schema Purity

Message schemas are pure structural declarations. Do not put `.transform()`, `.catch()`, `.preprocess()`, `.prefault()`, or `.pipe()` on WebSocket message schemas, and do not put `.default()` on container or item schemas (objects, arrays, records, unions, or nested models). If parsed data needs normalization, put it in an explicit post-validation pass (`web/src/protocol/normalize.ts` and its domain normalizers) or a consumer parser such as `parseServerInfoStatusPayload`.

`scripts/go-parity-audit.test.mjs` enforces this with synthetic counterexamples for every impure method and container default, plus a scan of every non-test protocol module. Add new normalization to the explicit pass rather than tuning schemas.

Use `z.discriminatedUnion()` when every branch has a shared literal tag. Plain `z.union()` is acceptable only when there is no shared literal discriminator or when a generated-code regression test proves that specific shape is miscompiled.

Defaults are allowed only on primitive leaves. Do not place `.default()` on any container or item schema, including arrays, records, unions, or inbound payloads.
