# Issue #403 H2 protocol codegen prototype evidence

> Prototype only, not production coverage.

- Base commit: `168d8b1e1cbe1a7e5bb2c3feea97d0724ac670d1`
- Contract SHA-256: `668d84ebc59b92c33b0112fb31df28bd8b08889b4b92d33145560b6b4e481838`
- Generated TS SHA-256: `0d71b5b3a1ccd4e3532c26df136d43d45541c690221bb702c55ce0324eeb1da4`
- Generated Go SHA-256: `7af92086d7466ebc53bab3f0dbca50267a547305c6891c4d317ebad9c49d403b`

## Verdict

- Full equivalence to current contracts: **yes**
- Pure structural cases: **64/64** equivalent
- All corpus cases: **64/64** equivalent

| Message                         | Equiv | Acceptance | Output (both accept) | Error paths (both reject) | Pure cases |
| ------------------------------- | ----- | ---------- | -------------------- | ------------------------- | ---------- |
| server_info                     | 18/18 | 18/18      | 8/8                  | 10/10                     | 18/18      |
| providers_snapshot_update       | 21/21 | 21/21      | 5/5                  | 16/16                     | 21/21      |
| create_byspace_worktree_request | 25/25 | 25/25      | 7/7                  | 18/18                     | 25/25      |

## Determinism, compile, size

- Generation identical across 3 runs: **true**
- Generation median: 115.51 ms (runs: 141.06, 114.81, 115.51 ms)
- TypeScript compile median: 930.28 ms (runs: 930.28, 1007.28, 868.89 ms)
- Go compile cold/warm: 9334.71 ms / 216.09 ms median warm
- Artifact size: TS 127474 B (3394 lines, gzip 7694 B); Go 15328 B (326 lines, gzip 2816 B)

## TypeScript mismatches vs current Zod schemas

## Go DTO behavior

- `server_info`: decode acceptance 12/18; output equal on mutual accept 5/8; decode mismatches: server_info-serverId-whitespace-only, server_info-webPushPublicKey-whitespace-only, server_info-bad-status, server_info-missing-serverId, server_info-bad-permissions-item, server_info-missing-currentAccount-avatarRevision
- `providers_snapshot_update`: decode acceptance 13/21; output equal on mutual accept 2/5; decode mismatches: snapshot-bad-type, snapshot-missing-generatedAt, snapshot-bad-entry-status, snapshot-bad-entry-source, snapshot-bad-model-missing-label, snapshot-bad-mode-permissionTier, snapshot-bad-compact-thinkingSet-negative, snapshot-bad-thinkingSets-options
- `create_byspace_worktree_request`: decode acceptance 16/25; output equal on mutual accept 6/7; decode mismatches: worktree-attachment-missing-mimeType, worktree-attachment-bad-number, worktree-bad-type, worktree-missing-cwd, worktree-missing-requestId, worktree-bad-action, worktree-empty-refName, worktree-checkoutSource-bad-kind, worktree-checkoutSource-number-zero

## Uncovered / not production coverage

- This prototype covers only three messages and does not establish parity for other protocol domains, daemon/WebSocket integration, persistence, or production CI wiring.
- Go DTOs alone are not validators: encoding/json accepts missing required fields, invalid enum values, out-of-range numbers, and drops unknown keys; error messages name Go struct fields rather than wire JSON paths. server_info passthrough unknown keys cannot be preserved by a plain struct. Defaults (enabled/forge) and trim normalization are not applied. A generated Go decoder/validator or custom unmarshal layer is required for acceptance/rejection and diagnostic parity.
- Go union flattening for AgentAttachment is lossy by design: it merges variant fields into one struct and cannot enforce per-variant required fields or preserve variant-specific semantics without a custom UnmarshalJSON/validator.
- The shipped zod-aot WSOutboundMessageSchema validates status payloads through StatusMessageSchema (status:z.string().passthrough()); server_info payload validation happens separately in parseServerInfoStatusPayload. This prototype compares against ServerInfoStatusPayloadSchema, not the shipped zod-aot wrapper, and does not use or patch zod-aot.
- No runtime performance benchmark (beyond compile and artifact size) was run; no daemon, credentials, node_modules edits, PR, push, or mainline changes were made.

## Production integration recommendations

- Keep one language-neutral contract module as the single source. Generate deterministic Go DTOs plus strict Go decode/validation and TypeScript validators into checked-in or CI-verified artifacts, with golden regeneration/hash checks.
- For Go, generate required-field presence tracking, enum/literal/range checks, unknown-key policy (strip/passthrough/strict), and JSON paths in errors. Generate union-aware unmarshal for discriminated unions instead of flattening.
- Keep generated generators self-contained. Do not patch zod-aot or write node_modules. Compare generation against committed hashes in CI and measure compile time and artifact size per domain.
- Retire existing manual parity checks domain-by-domain (H6a/H6b) only after generated validators detect the same mismatches on the real corpus and negative fixtures the current audit covers.
