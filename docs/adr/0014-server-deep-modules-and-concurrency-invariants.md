# Assign Server state to the module that owns its lifetime

Moving handlers between files leaves the same coordination problem when every caller must know which locks, caches and subscriptions to update. Keep the Go package flat and put transitions behind the module that can make them atomic.

| Owner               | Responsibility                                                                                                                                                        |
| ------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Connection registry | Register a [session context](0013-unified-principal-and-fail-closed-authz.md) and its subscriptions. Detach once on close or eviction, including virtual connections. |
| Agent runtime       | Serialize loading, prompt admission, turn settlement, switching, archive and idle cleanup for an Agent.                                                               |
| Provider catalog    | Give discovery, cached models and snapshot versions one source keyed by the [resolved Provider](0012-provider-layered-seam-and-capability-model.md).                  |
| Checkout tracker    | Coordinate file observation, Git invalidation and change request refresh for a checkout.                                                                              |
| Access control      | Order policy changes by version and apply evictions through the registry.                                                                                             |

WebSocket and MCP adapters use the same command or query and return results to the requester. A broadcast is a notification, not an RPC result. Chief and Schedules ask for the operations they need through narrow host interfaces. Shared Skills and tray contracts must not import the entire Server.

Bound work per connection without blocking cancellation. Every background task belongs to an owner that cancels and drains it. Follow the [lock rules](../coding-standards.md#go-state-and-lifetimes). Confirm a lifecycle or configuration change only after persistence succeeds. High-frequency telemetry such as usage and last activity may coalesce writes, with observable failures.
