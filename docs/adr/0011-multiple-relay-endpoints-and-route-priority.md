# Multiple relay endpoints and per-device route priority

A daemon attaches to every enabled **Relay endpoint** at once: the hosted relay and any self-hosted relays are a daemon-wide list managed from the Host's Relay settings. Each enabled endpoint produces its own **Pairing link** carrying the same daemon identity and that endpoint's address and label; pasting a link adds or merges that **Relay route** into the same Host. Route selection lives per device as one manually ordered list covering every Host connection: on connect or reconnect the client probes routes in parallel and takes the first healthy route in the saved order, then stops probing and never switches for RTT while connected; a pinned route overrides the order and never falls back to another route. There is no compatibility or migration code for the old single-relay config or saved host profiles — this is a single-maintainer project, so devices re-pair after the shape changes.

## Considered options

- **One active relay endpoint per daemon** — rejected: a daemon behind NAT cannot be woken into the relay a client selects, and each device would need to reconfigure the daemon.
- **Automatic latency ordering with adaptive RTT switching** — rejected: it fights an explicit manual order and a pinned route; latency is shown as last-known information only.
- **One pairing link listing every relay endpoint** — rejected: it needs discovery or a daemon round trip to refresh and goes stale when endpoints change; per-endpoint links are self-contained.
- **One invite token shared by every relay link** — rejected: an Invitation is single-use, so the inviter picks one endpoint per invitation instead of issuing sibling links that die after the first use.

## Consequences

- Priority and pin cover all saved connection types, including direct and local IPC routes. The previous hard local-IPC tier and RTT-based auto-selection disappear; default order keeps local routes first.
- Managing Relay endpoints and the pairing link's independent Web base URL requires `daemon.manage`; viewing or copying pairing links requires `access.manage`. No new permission is added.
- Losing the endpoint that carries the current session warns but never blocks the save. Auto mode reconnects through the next available saved route; a pinned route stays down with its failure reason.
- Connected hosts, tunnels, the MCP Server, and tunnel providers keep their single-target or session-path behavior.
- Self-hosted relay TLS and the zero-knowledge E2EE model are unchanged; an arbitrary static web host works by parsing the offer in a pasted Pairing link.
