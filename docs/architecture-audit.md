# Architecture audit: decisions and verification

Use [architecture.md](architecture.md) for the current system. The decisions below describe the target. [#356](https://github.com/ByteTrue/byspace/issues/356) closed the research and decisions; [#376](https://github.com/ByteTrue/byspace/issues/376) tracks implementation. Its blocking links describe execution order within one delivery.

## Reading the baseline

The audit measured commit `79f4bda8b` after [#348](https://github.com/ByteTrue/byspace/pull/348). Its six investigations covered eight areas, including process ownership, automation and CI. The 91 evidence identifiers overlap and include deliberate design choices. Use the measurements to locate coupling, then reproduce the behaviour on the branch under review.

- The Server had 38 connection-keyed tables. The 24 identity-related tables are a subset, not another 24 connections.
- The Provider audit counted 189 ID branches and four lists of known Providers. Equivalent behaviour under an override matters more than the number of branches.
- The outbound checker fully verified 47.4% of message types. That figure measures static coverage, not the proportion of valid messages.
- One dependency cycle connected 64 of 75 top-level Web directories. Recompute the graph with the current import rules before comparing changes.

[Multi-relay routing](adr/0011-multiple-relay-endpoints-and-route-priority.md) landed after the audit. Preserve endpoint selection and verify shutdown against multiple endpoints. [#375](https://github.com/ByteTrue/byspace/pull/375) corrected backup coverage, worktree naming, label write errors and configuration persistence, including a Provider switch failure path. Reuse those regressions. Recovery after process interruption remains a separate storage requirement.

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
