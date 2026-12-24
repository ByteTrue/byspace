# Protocol Validation

The client validates inbound WebSocket messages with a zod-aot generated validator instead of runtime Zod on the hot path. Zod remains the authoring source of truth for schemas and TypeScript types.

The reason is mobile performance. A captured 353 KB provider snapshot cost about 10.9 ms and 5.9 MB allocated per message for `JSON.parse` plus Zod on Hermes. After moving provider-model normalization out of the schema so zod-aot could compile the hot subtree, the generated validator path measured about 2.5 ms and 1.2 MB allocated.

## Runtime Path

`web/src/protocol/validation/ws-outbound.ts` is the shipped boundary. It calls the generated `WSOutboundMessageSchema.safeParse` and returns the validated data. It does not normalize, repair, or re-validate the generated result.

Generated validators preserve unknown keys where Zod object parsing strips them. The client dispatch path uses known `type` and payload fields, so this passthrough behavior is accepted for inbound messages. The wire format is unchanged.

Keep normalization at the consumer boundary. For example, an unusable display hostname or version becomes null without discarding the daemon identity. Attachment validation preserves the wire context kind; the composer and daemon client decide which kinds to keep.

## Codegen Ownership

`web/src/protocol` and `scripts/` own generation.

- `web/src/protocol/codegen/ws-outbound.compile.ts` is the build-time zod-aot discovery entry.
- `scripts/generate-validation-aot.mjs` runs the exact-pinned compiler and applies the small local compiler patches before generation.
- `scripts/watch-validation-aot.mjs` reruns generation while editing protocol sources.
- `web/src/protocol/generated/validation/ws-outbound.aot.ts` is generated runtime code and is gitignored.
- `web/src/protocol/validation/ws-outbound-schema-metadata.ts` is runtime schema metadata for zod-aot fallback/default references.

Generation runs automatically before `web`'s `dev`, `build`, `typecheck`, and `pretest` scripts (plus root `npm run generate:validators` and `npm run watch:validators`).

## Regression Tests

zod-aot is exact-pinned and young enough that compiler patches are treated as part of the protocol tree. `web/src/protocol/validation/ws-outbound.test.ts` keeps small regression tests for the patched cases:

- discriminated-union branch output must propagate `.default()` fields
- nested checkout variants must accept boolean tags, reject string lookalikes and require both roots for a BySpace worktree. The pinned compiler builds a string-keyed switch for direct literal tags and drops nested branches. The generator uses sequential validation for non-string or nested discriminators.
- current sequential item routing must accept `tool_call`-like status branches
- generated runtime imports must keep `.js` extensions for packaged Node ESM
- the generated WebSocket envelope accepts a minimal valid message and rejects a corrupted one

## Schema Purity

Message schemas are structural declarations. Do not put `.transform()`, `.catch()`, or `.preprocess()` on WebSocket message schemas. If parsed data needs normalization, put it in an explicit consumer or post-validation pass.

Use `z.discriminatedUnion()` when every branch has a shared literal tag. Plain `z.union()` is acceptable only when there is no shared literal discriminator or when a generated-code regression test proves that specific shape is miscompiled.

Defaults are allowed only on primitive leaves. Do not place `.default()` on large arrays, item schemas, or big containers in inbound message schemas.
