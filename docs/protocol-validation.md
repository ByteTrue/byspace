# Protocol Validation

The client validates inbound WebSocket messages with a zod-aot generated validator instead of runtime Zod on the hot path. Zod remains the authoring source of truth for schemas and TypeScript types.

The reason is mobile performance. A captured 353 KB provider snapshot cost about 10.9 ms and 5.9 MB allocated per message for `JSON.parse` plus Zod on Hermes. After moving provider-model normalization out of the schema so zod-aot could compile the hot subtree, the generated validator path measured about 2.5 ms and 1.2 MB allocated.

## Runtime Path

`web/src/protocol/validation/ws-outbound.ts` is the shipped boundary. It calls the generated `WSOutboundMessageSchema.safeParse` and, after a successful parse, runs the explicit post-validation normalizer `normalizeWSOutboundMessage` from `web/src/protocol/messages.ts`. It never repairs invalid data or re-validates the generated result. Both the runtime Zod schemas and the generated validator compile the same pure structural declarations; defaults, fallbacks, and unknown-value degradation run once after validation through `web/src/protocol/normalize.ts` and the domain normalizers.

Generated validators preserve unknown keys where Zod object parsing strips them. The client dispatch path uses known `type` and payload fields, so this passthrough behavior is accepted for inbound messages. The wire format is unchanged.

Keep normalization at the consumer boundary. Wire schemas preserve raw values: for example an unusable display hostname or version stays on the wire and becomes null in `parseServerInfoStatusPayload`, and unknown mergeability or metadata values are preserved until their domain normalizer degrades them. Attachment validation preserves the wire context kind; the composer and daemon client decide which kinds to keep. Direct schema `.parse()` calls return the structural wire shape, not consumer defaults.

## Codegen Ownership

`web/src/protocol` and `scripts/` own generation.

- `web/src/protocol/codegen/ws-outbound.compile.ts` is the build-time zod-aot discovery entry.
- `scripts/generate-validation-aot.mjs` runs the exact-pinned compiler and applies the small local compiler patches before generation.
- `scripts/watch-validation-aot.mjs` reruns generation while editing protocol sources.
- `web/src/protocol/generated/validation/ws-outbound.aot.ts` is generated runtime code and is gitignored.
- `web/src/protocol/validation/ws-outbound-schema-metadata.ts` is runtime schema metadata for zod-aot fallback/default references.
- `scripts/generate-protocol-domain.mjs` extracts the production structural contract from the canonical Zod declarations through `scripts/protocol-source.mjs` and generates the checked-in Go DTOs (`internal/protocol/protocoldto/*.gen.go`) and TypeScript validator/types (`web/src/protocol/generated/domains/*.gen.ts`). The canonical Zod schemas stay the single authoring source; no second handwritten contract is stored. The first production domain is `workspace.worktree.create.request`: its generated Go DTO decodes the daemon request (keeping the existing first-agent policy as the strict gate), and its generated TypeScript validator/types guard the client request send path. The response, other messages and zod-aot envelope validation remain on their existing paths.
- Domain generation supports pure structural objects, discriminated unions, string enums/literals, primitive-leaf defaults, nullability/optionality, arrays, records and the string/number constraints present in the migrated schemas; it fails explicitly on unsupported modifiers instead of approximating them. `npm run generate:protocol` regenerates these artifacts, `npm run check:protocol-generated` verifies them, and `npm run generate:validators` runs both zod-aot and domain generation.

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
- `scripts/protocol-domain-codegen.test.mjs` keeps generation deterministic, rejects stale committed artifacts and compares the generated TypeScript validator with the canonical Zod schema on success, failure and boundary inputs. `web/src/protocol/workspace-worktree-create.test.ts` covers defaults, nullable fields, every attachment variant, malformed inputs and issue paths at the consumer boundary.

## Schema Purity

Message schemas are pure structural declarations. Do not put `.transform()`, `.catch()`, `.preprocess()`, `.prefault()`, or `.pipe()` on WebSocket message schemas, and do not put `.default()` on container or item schemas (objects, arrays, records, unions, or nested models). If parsed data needs normalization, put it in an explicit post-validation pass (`web/src/protocol/normalize.ts` and its domain normalizers) or a consumer parser such as `parseServerInfoStatusPayload`.

`scripts/go-parity-audit.test.mjs` enforces this with synthetic counterexamples for every impure method and container default, plus a scan of every non-test protocol module. Add new normalization to the explicit pass rather than tuning schemas.

Use `z.discriminatedUnion()` when every branch has a shared literal tag. Plain `z.union()` is acceptable only when there is no shared literal discriminator or when a generated-code regression test proves that specific shape is miscompiled.

Defaults are allowed only on primitive leaves. Do not place `.default()` on any container or item schema, including arrays, records, unions, or inbound payloads.
