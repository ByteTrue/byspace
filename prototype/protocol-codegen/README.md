# Issue #403 H2 — Protocol codegen prototype (throwaway, not production coverage)

> **Prototype only.** This branch answers one question and is not a production migration.
> Question: **can one pure structural contract generate a compilable Go DTO and a TypeScript
> validator that are equivalent to the current real contracts for `server_info`,
> `workspace.worktree.create.request`, and `providers_snapshot_update`?**

Base: `168d8b1e1cbe1a7e5bb2c3feea97d0724ac670d1` (H1 initial protocol submodule resolver).
Branch: `prototype/protocol-codegen`. No UI, daemon, credentials, `node_modules` edits, zod-aot
patches, PR, push, or mainline changes are part of this prototype.

## One-click run

```bash
npm run prototype:protocol-codegen
```

Equivalent direct command:

```bash
node prototype/protocol-codegen/run.mjs
```

This regenerates the artifacts three times in separate processes (determinism check), writes the
snapshot under `generated/`, type-checks the TypeScript validator, compiles the Go DTO, runs the
corpus against the current Zod schemas and the generated validators, runs the Go DTO harness, and
rewrites `evidence/report.json` + `evidence/report.md`.

Focused test suite (contract guards, deterministic generation, TypeScript structural equivalence,
Go compile/harness):

```bash
node --test prototype/protocol-codegen/codegen.test.mjs
```

## What is in the prototype

| File                                  | Role                                                                                                                                                                                                                                        |
| ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `contract.json`                       | One language-neutral, pure structural contract: 3 message roots + nested named types, optional/nullable/default-leaf/unknown-key policy, constraints and a discriminated union.                                                             |
| `generate.mjs`                        | Self-contained generator (no npm imports, no zod-aot, no patches): contract -> standalone TypeScript validator and Go DTO. Validates the contract (defaults only on primitive leaves, refs, union discriminators).                          |
| `cases.json`                          | 64 real-shape cases (positive and negative) covering real nested declarations, optional/nullable fields, defaults, passthrough/strip, error paths, and the three messages' current semantics.                                               |
| `generated/protocol_validator.gen.ts` | Deterministic generated TypeScript validator exporting `prototypeSchemas.{server_info,workspace.worktree.create.request,providers_snapshot_update}` (`safeParse` with `{path, code, message}` issues + `parse` throwing `ValidationError`). |
| `generated/protocol_dto.go`           | Deterministic generated Go DTO (`protocoldto` package) including `Nullable[T]` presence-aware wrapper and a flattened discriminated-union DTO.                                                                                              |
| `harness/main.go`                     | Real Go `encoding/json` decode + re-marshal harness over `cases.json`.                                                                                                                                                                      |
| `run.mjs`                             | One-click evidence runner (generation determinism, Source-of-truth alignment with H1 `scripts/protocol-source.mjs`, TS/Go compile timing, TS vs Zod equivalence, Go DTO behavior, artifact size, report writer).                            |
| `codegen.test.mjs`                    | `node:test` behavioral checks.                                                                                                                                                                                                              |
| `evidence/report.json`                | Machine-readable evidence: per-case results, error paths, diffs, measurements.                                                                                                                                                              |
| `evidence/report.md`                  | Human-readable summary generated from the same run.                                                                                                                                                                                         |

## Verdict (measured on this worktree)

**Full equivalence to the current real contracts: YES for this 64-case corpus.**

- **Structural cases: 64/64 equivalent** for acceptance, parsed output, and error paths.
- **All corpus cases: 64/64 equivalent.**

| Message                             | Full corpus | Pure structural | Acceptance | Output on mutual accept | Error paths on mutual reject |
| ----------------------------------- | ----------- | --------------- | ---------- | ----------------------- | ---------------------------- |
| `server_info`                       | 18/18       | 18/18           | 18/18      | 8/8                     | 10/10                        |
| `providers_snapshot_update`         | 21/21       | 21/21           | 21/21      | 5/5                     | 16/16                        |
| `workspace.worktree.create.request` | 25/25       | 25/25           | 25/25      | 7/7                     | 18/18                        |

The contract was checked against the H1 real declaration resolver for 21 named types
(`scripts/protocol-source.mjs` `analyzeProtocol().schemaMap()`) and matched fields, optional sets,
nullable sets and enums. `DAEMON_PERMISSIONS` was also checked at runtime against exported values.

### Measured cost, determinism, size

Exact numbers are in `evidence/report.json` (`determinism`, `compile`). From the checked-in run:

- **Determinism:** 3/3 separate generator processes produced byte-identical TS and Go outputs
  (SHA-256 recorded); no timestamps in generated content.
- **TypeScript compile:** strict `tsc --noEmit` clean. The exact median is recorded in
  `evidence/report.json`.
- **Go compile:** `go build ./prototype/protocol-codegen/generated` clean; cold with empty
  `GOCACHE` **6227.66 ms** (includes stdlib), warm median **186.09 ms** (runs 193.96 / 183.12 /
  186.09 ms).
- **Artifact size and timings:** exact values are recorded in `evidence/report.json`. Go is gofmt
  clean.
- **Go DTO alone is not equivalent**: across the same corpus, Go `encoding/json` decode accepted
  missing required fields, invalid enums, bad ranges, and dropped unknown keys; its error messages
  use Go field names instead of JSON paths. On mutual accept, output also differs where defaults
  (`enabled`, `forge`), passthrough unknown keys, or transform outputs apply. See
  `goDto.messages` in `evidence/report.json`.

## Boundaries and follow-up work

1. **Go DTOs are not validators.** A production path needs generated Go strict decode/validation
   (required presence, enum/literal/range checks, unknown-key policy, JSON paths) and a
   union-aware/unmarshal layer; flattened union DTOs cannot enforce per-variant required fields.
   `server_info` passthrough unknown keys cannot be preserved by a plain struct. Defaults and
   trim normalization are not applied by the DTO.
2. **Different shipped validation entry point.** The shipped zod-aot `WSOutboundMessageSchema`
   validates `status` via `StatusMessageSchema` (`payload.status: z.string().passthrough()`);
   `server_info` payload validation happens separately in `parseServerInfoStatusPayload`. This
   experiment compares against `ServerInfoStatusPayloadSchema` and does not use or patch zod-aot.
3. **Scope:** this remains a three-message prototype. It does not claim coverage for other message
   domains, daemon/WebSocket integration, persistence, or production CI wiring.

## Production integration recommendations

1. Keep one language-neutral contract as the source. Generate deterministic Go DTOs + Go
   validators/strict decoders + TypeScript validators; check in artifacts or verify golden hashes
   in CI.
2. For Go, generate presence-aware required/optional/nullable handling, JSON-path diagnostics,
   enum/literal/range checks, unknown-key policy, and union-aware unmarshal (do not rely on
   `encoding/json` struct tags alone; do not flatten discriminated unions without validation).
3. Keep the generator self-contained. Do not patch zod-aot or write `node_modules`. Measure compile
   cost and artifact size per domain as migration lands.
4. Retire manual Go/TS parity checks domain-by-domain only after generated validators detect the
   same mismatches on the real corpus and negative fixtures (H6a/H6b).

## Evidence locations

- `prototype/protocol-codegen/evidence/report.json` — full per-case TS vs Zod and Go DTO evidence,
  error paths, output diffs, timings, hashes, source alignment.
- `prototype/protocol-codegen/evidence/report.md` — generated summary table.
- `prototype/protocol-codegen/generated/protocol_validator.gen.ts`
- `prototype/protocol-codegen/generated/protocol_dto.go`
