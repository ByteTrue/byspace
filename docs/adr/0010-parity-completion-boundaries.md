# Parity completion: native built-ins, web SSH, legacy storage, agent doors

## Context

The wholesale pairing/authorization alignment in [ADR-0009](0009-pairing-and-authorization-match-upstream.md) left several observable behaviors short of the upstream reference: the built-in Cloudflare and Tailscale tunnel providers were mistaken for plugin-runtime features, host-link flow control and several admission/scope checks were partial, and connection failure, refusal, device/access, and legacy-storage UX remained thinner than the reference. Completing the alignment requires a few hard-to-reverse boundary calls while retaining the permanent exclusions (Hub integration and plugin authentication/runtime).

## Decision

- **Built-in tunnel providers are native Go implementations.** `cloudflared` and `tailscale-funnel` ship as built-in tunnel providers with the upstream labels, availability probes, fix hints, URL parsing, process lifecycle, and port allocation. The third-party plugin runtime and plugin authentication stay out of scope; providers are registered by the daemon, not loaded as plugins.
- **Web/PWA hides Remote SSH; connected-host links keep transport parity.** The browser app no longer offers Remote SSH or parses `ssh://` in the direct connection UI, matching the reference web behavior. Existing stored Remote SSH profiles are preserved but clearly marked unsupported with a remove action. Daemon/CLI connected-host links support SSH and named-pipe targets, and relay host links use the same pinned E2EE offer security and v3 route identifiers as the reference.
- **Legacy host storage is salvaged without migrating passwords.** A legacy per-connection password record no longer causes the whole host registry to be discarded. Valid hosts stay; legacy hosts keep their host/connection metadata without the old password and show a dismissible one-time notice asking the owner to re-enter the host password. The old connection-password schema is not restored.
- **Agent doors stay separate by ingress.** The WS `agentCredential` remains the authenticated door for BySpace's agent CLI, and the reference agent MCP capability-token path (`/_internal/mcp/agents` plus injected MCP config) is added for MCP agent access. They serve different entrances and share semantic authorization; no compatibility shims are added.
- **Security and parity fixes are one suite.** Admission permission ceilings and revocation, session-scope inbound/outbound enforcement, host-link flow control and route limits, exposure readiness/final events, connection diagnostics, refusal recovery, and connection selection/failover are completed together so no "aligned" surface remains a placeholder.

## Consequences

- The daemon exposes two built-in tunnel providers without reviving the plugin runtime; third-party tunnel providers remain unavailable by decision.
- Old host registries are repaired in place without secrets; users must re-enter host passwords once.
- Web/PWA never shows a dead Remote SSH action; CLI/daemon host links gain SSH/pipe and protected relay support.
- Agent callers gain the reference MCP endpoint while existing agent CLI credentials continue to work.

## Amendment

[ADR-0011](0011-multiple-relay-endpoints-and-route-priority.md) removed the legacy host registry salvage and re-entry notice. The browser host registry is parsed strictly with no legacy-host parser or backup; devices re-pair after the shape change.
