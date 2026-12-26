# Share authorization semantics across distinct entry points

Keep the separate entry points in [ADR-0009](0009-pairing-and-authorization-match-upstream.md) and [ADR-0010](0010-parity-completion-boundaries.md). They establish identity in different ways, but the same actor performing the same operation on the same resource must get the same decision.

A session context associates the authenticated principal with the connection's lifetime. Evaluate each operation with an immutable snapshot of identity, permissions, ceiling, device proof and scope. An operation needs an explicit grant. A snapshot does not extend the lifetime of a grant: policy changes and revocation apply to active work and any dependent resources.

The [connection registry](0014-server-deep-modules-and-concurrency-invariants.md) owns the lifetime of those resources. Keep credential verification and permission parsing consistent without merging Agent CLI and Agent MCP credentials. Use the existing [access model](../permissions.md) for the policy and [ADR-0011](0011-multiple-relay-endpoints-and-route-priority.md) for device route selection; a route preference does not confer permissions.
