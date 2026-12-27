# Architecture audit: decisions and verification

Use [architecture.md](architecture.md) for the current system. The decisions below describe the target. [#356](https://github.com/ByteTrue/byspace/issues/356) closed the research and decisions; [#376](https://github.com/ByteTrue/byspace/issues/376) tracks implementation. Its blocking links describe execution order within one delivery.

## Reading the baseline

The audit measured commit `79f4bda8b` after [#348](https://github.com/ByteTrue/byspace/pull/348). Its six investigations covered eight areas, including process ownership, automation and CI. The 91 evidence identifiers overlap and include deliberate design choices. Use the measurements to locate coupling, then reproduce the behaviour on the branch under review.

- The Server had 38 connection-keyed tables. The 24 identity-related tables are a subset, not another 24 connections.
- The Provider audit counted 189 ID branches and four lists of known Providers. Equivalent behaviour under an override matters more than the number of branches.
- The outbound checker fully verified 47.4% of message types. That figure measures static coverage, not the proportion of valid messages.
- One dependency cycle connected 64 of 75 top-level Web directories. Recompute the graph with the current import rules before comparing changes.

[Multi-relay routing](adr/0011-multiple-relay-endpoints-and-route-priority.md) landed after the audit. Preserve endpoint selection and verify shutdown against multiple endpoints. [#375](https://github.com/ByteTrue/byspace/pull/375) corrected backup coverage, worktree naming, label write errors and configuration persistence, including a Provider switch failure path. Reuse those regressions. Recovery after process interruption remains a separate storage requirement.

### Wave 0 integration checkpoint

[PR #375](https://github.com/ByteTrue/byspace/pull/375) is merged into the integration history at `663da2999`; its reviewed branch head `aeff2abd8` has the same tree as that merge. The public data and contract fixes are closed in [#371](https://github.com/ByteTrue/byspace/issues/371)–[#374](https://github.com/ByteTrue/byspace/issues/374). The personal-project compatibility rule from `bd5f25ee8` stays in [AGENTS.md](../AGENTS.md) as one bullet; the broader workflow rewrite is not in the integration history.

On a clean Windows worktree at integration commit `4597980e9`, the Wave 0B behavior and recovery selection passed:

```text
go test ./internal/home/... ./internal/store ./internal/chief -count=1 -timeout=10m
ok  github.com/ByteTrue/byspace/internal/home
ok  github.com/ByteTrue/byspace/internal/home/backup
ok  github.com/ByteTrue/byspace/internal/store
ok  github.com/ByteTrue/byspace/internal/chief

go test ./internal/server -run '^Test(CreateBySpaceWorktree|Label|DaemonConfig|StartAtLogin|ReloadAppliesTheLifecycle|ChiefTelegram|ChiefHarnessSwitch|ChiefNativeSessionRPC|ChiefReloadUsesMoved|NoReentrant)' -count=1 -timeout=6m
ok  github.com/ByteTrue/byspace/internal/server  111.410s
```

The backup round trip uses real files in an isolated home. The selection covers damaged-catalog preservation, failed-write rollback and retry, invalid worktree requests, and configuration or Chief persistence failures; those regression tests guard the fixed behavior, and no ADR or confirmed boundary changed. Three backup symlink cases skip on this Windows host because symlink creation is unavailable; Linux, macOS and Docker results remain CI evidence and are not replaced by this local run.

Wave 0A was checked separately in the maintainer's controlled local delivery environment. The focused Server selection and protocol audits passed on its delivery tree; details stay in the restricted local record. This result-only receipt does not place the change in the public integration history, and the local delivery gate remains a maintainer-held record.

### Integration evidence by revision

[Issue #376](https://github.com/ByteTrue/byspace/issues/376) tracks the implementation in [#378](https://github.com/ByteTrue/byspace/issues/378)–[#434](https://github.com/ByteTrue/byspace/issues/434). [Issue #435](https://github.com/ByteTrue/byspace/issues/435) records the acceptance evidence for the integration checkpoints. Closed tickets carry their focused behavioural tests, guard results and any platform limits. The reviews leading up to `352f934b8` prompted fixes for credential admission and revocation, label lock and query errors, atomic directory projection, generated validation wiring, type casts and documentation consistency. The full GitHub CI matrix then exposed contract-drift fixtures and two production gaps: Provider options are now validated before catalog probes, and background terminal control rechecks live permissions. Skill wire responses strip internal targets, catalogue resolution includes Muse and OMP probes, and the affected browser fixtures preserve their assertions. Those fixes are included in the checkpoint.

On Windows at `352f934b8`, `npm run verify:parity -- --keep-going` passed all 16 steps: Go/Web builds, daemon binary, typecheck, lint, format, protocol parity and emit audits, repository guards, platform fixtures, targeted Go server/packages/CLI suites, web unit tests (6,219 passed, 1 skipped), browser tests (308 passed) and the five pairing E2E specs. Protocol generation checks cover 16 domains and 448 generated messages with no drift. The three `project.config` messages with custom `.refine()` port predicates remain on canonical Zod/zod-aot fallback and are guarded as explicit exceptions. [CI run 52116401245](https://github.com/ByteTrue/byspace/actions/runs/52116401245) passed 35 jobs on `f39269f57`, including the platform matrix and race detector. [Docker run 52116401329](https://github.com/ByteTrue/byspace/actions/runs/52116401329) passed on that same revision. Changes after that revision need their own verification.

Retained implementation boundaries:

- Generated validation covers every migrated TypeScript session message in both directions. Go generated DTOs and the generated contract cover all domains, and all 42 requests in `access`, `chief-messages`, `daemon-config`, `hosts-messages`, `mcp-server` and `tunnels` decode through their generated DTOs. The other ten Go request domains still use local handler structs, and most Go response/event payloads still use `map[string]any` with outbound emit parity. This is the remaining Go generated-code scope, not completed coverage.
- The Web transport keeps a stable domain-client facade over one shared connection implementation. The forwarding layer remains the public boundary; removing that layer is a future cleanup.
- Wave 0A remains a result-only local receipt. No public security details or recovery bundle are included in the repository or CI.

## Decision map

| Area                  | Decision or contract                                                   | Evidence to collect                                                                                             |
| --------------------- | ---------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------- |
| Existing work         | [Integration checks](https://github.com/ByteTrue/byspace/issues/378)   | Compare the merged revision with the reviewed behaviour.                                                        |
| Process and CI        | [ADR-0008](adr/0008-one-executable-owns-its-lifecycle.md)              | Competing starts, owned shutdown, isolated test processes and guard counterexamples.                            |
| Provider              | [ADR-0012](adr/0012-provider-layered-seam-and-capability-model.md)     | Resolve an alias, launch it, switch, fail a write and resume the original history.                              |
| Sessions              | [ADR-0013](adr/0013-unified-principal-and-fail-closed-authz.md)        | Independent sessions observe only the state allowed by their current grants.                                    |
| Server and automation | [ADR-0014](adr/0014-server-deep-modules-and-concurrency-invariants.md) | Exercise commands through their real callers and close the owner during a slow operation.                       |
| Protocol and storage  | [ADR-0015](adr/0015-protocol-ssot-and-persistence-boundaries.md)       | Compare both validators on the same inputs. Restore a snapshot and reopen an interrupted write.                 |
| Web                   | [ADR-0016](adr/0016-web-transport-state-layering-and-hygiene.md)       | Switch workspaces and reconnect on desktop and compact layouts. Check cache isolation and the dependency graph. |

## Implementation index

Use the ticket links for current status. The letters group related work; an earlier letter does not block a later one by itself.

- **Integration:** [A8](https://github.com/ByteTrue/byspace/issues/378)
- **Process, tests and documentation:** [B1](https://github.com/ByteTrue/byspace/issues/379) · [B2](https://github.com/ByteTrue/byspace/issues/380) · [B4](https://github.com/ByteTrue/byspace/issues/381) · [B5](https://github.com/ByteTrue/byspace/issues/382) · [B7](https://github.com/ByteTrue/byspace/issues/383) · [B3](https://github.com/ByteTrue/byspace/issues/385) · [B6](https://github.com/ByteTrue/byspace/issues/386) · [B8](https://github.com/ByteTrue/byspace/issues/387)
- **Concurrency and shutdown:** [C1](https://github.com/ByteTrue/byspace/issues/388) · [C2](https://github.com/ByteTrue/byspace/issues/389) · [C3](https://github.com/ByteTrue/byspace/issues/390) · [C4](https://github.com/ByteTrue/byspace/issues/391) · [C5](https://github.com/ByteTrue/byspace/issues/392) · [C6](https://github.com/ByteTrue/byspace/issues/398)
- **Sessions and access:** [D6](https://github.com/ByteTrue/byspace/issues/393) · [D1](https://github.com/ByteTrue/byspace/issues/399) · [D2](https://github.com/ByteTrue/byspace/issues/405) · [D3](https://github.com/ByteTrue/byspace/issues/406) · [D5](https://github.com/ByteTrue/byspace/issues/407) · [D7](https://github.com/ByteTrue/byspace/issues/408) · [D4](https://github.com/ByteTrue/byspace/issues/410)
- **Providers:** [E1](https://github.com/ByteTrue/byspace/issues/400) · [E2](https://github.com/ByteTrue/byspace/issues/409) · [E3](https://github.com/ByteTrue/byspace/issues/411) · [E4](https://github.com/ByteTrue/byspace/issues/412)
- **Server owners and callers:** [F3](https://github.com/ByteTrue/byspace/issues/401) · [F1](https://github.com/ByteTrue/byspace/issues/413) · [F2](https://github.com/ByteTrue/byspace/issues/414) · [F4](https://github.com/ByteTrue/byspace/issues/417) · [F5](https://github.com/ByteTrue/byspace/issues/418) · [F6](https://github.com/ByteTrue/byspace/issues/420)
- **Web:** [G3](https://github.com/ByteTrue/byspace/issues/384) · [G1](https://github.com/ByteTrue/byspace/issues/394) · [G2](https://github.com/ByteTrue/byspace/issues/395) · [G8](https://github.com/ByteTrue/byspace/issues/402) · [G4a](https://github.com/ByteTrue/byspace/issues/415) · [G4b](https://github.com/ByteTrue/byspace/issues/419) · [G4c](https://github.com/ByteTrue/byspace/issues/421) · [G5](https://github.com/ByteTrue/byspace/issues/424) · [G6](https://github.com/ByteTrue/byspace/issues/427) · [G7](https://github.com/ByteTrue/byspace/issues/429)
- **Protocol:** [H1](https://github.com/ByteTrue/byspace/issues/396) · [H2](https://github.com/ByteTrue/byspace/issues/403) · [H3](https://github.com/ByteTrue/byspace/issues/404) · [H5](https://github.com/ByteTrue/byspace/issues/416) · [H4](https://github.com/ByteTrue/byspace/issues/425) · [H6a](https://github.com/ByteTrue/byspace/issues/431) · [H6b](https://github.com/ByteTrue/byspace/issues/433) · [H6c](https://github.com/ByteTrue/byspace/issues/434)
- **Storage:** [I1](https://github.com/ByteTrue/byspace/issues/397) · [I2](https://github.com/ByteTrue/byspace/issues/422) · [I3](https://github.com/ByteTrue/byspace/issues/426) · [I4](https://github.com/ByteTrue/byspace/issues/428)
- **Cleanup and verification:** [J2](https://github.com/ByteTrue/byspace/issues/423) · [J1](https://github.com/ByteTrue/byspace/issues/430) · [J3](https://github.com/ByteTrue/byspace/issues/432) · [J4](https://github.com/ByteTrue/byspace/issues/435)

For [final acceptance](https://github.com/ByteTrue/byspace/issues/435), record the integration commit and evidence for each item: implemented, already satisfied on main, or deliberately retained with a decision. Record skipped checks separately. A prototype result alone does not establish production coverage. See [regression checks](lessons.md) and [QA](qa.md).
