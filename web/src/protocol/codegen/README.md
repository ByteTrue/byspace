# Protocol Validator Codegen

This directory is build-time only. `ws-outbound.compile.ts` is the zod-aot discovery entry for the inbound WebSocket validator.

Production domain DTO and validator generation lives in `scripts/generate-protocol-domain.mjs`; see `docs/protocol-validation.md`. Its generated TypeScript files live under `../generated/domains/*.gen.ts` and are checked in with drift guards.

The validator compiles pure structural schemas only. Defaults, `catch`/`preprocess`/`transform` repairs, and unknown-value degradation are outside codegen: the shipped validation boundary runs the explicit post-validation normalizer (`web/src/protocol/normalize.ts` / `normalizeWSOutboundMessage`) after `safeParse`. Keep schemas pure so runtime Zod and generated validation stay equivalent.

The generated runtime file is written to `../src/generated/validation/ws-outbound.aot.ts` and is not committed. The protocol package owns every generation trigger through its npm lifecycle scripts.

`zod-aot` is exact-pinned, and the protocol generator applies the small compiler patches it requires before generation. Treat changes to those patches like compiler changes: regenerate, inspect the output, and run the protocol validation regression tests before shipping.
