# Pairing And Authorization Match The Upstream Project

Pairing and authorization are a single subsystem shared by the daemon, CLI, web app and relay, so partial divergence makes every connection failure ambiguous. This decision replaces BySpace's connection-level passwords, bearer-subprotocol admission, browser-carried host sync, and ad-hoc pairing screens with the upstream project's pairing and authorization model as one wholesale alignment: host-level passwords, `hello.auth` with structured `hello.rejected` refusals, host refusal and confirmation sheets, owner IPC for local CLI and desktop access, daemon password management without restart, devices and access control (accounts, credentials, device authentication, invitations, policy), connected hosts with routed connections, network tunnels, Tailscale support, and MCP Server authentication. Names and wire prefixes remain BySpace's, and the daemon and app ship together without compatibility shims or data migration.

Host sync is removed rather than kept beside the upstream model because two host registries with different ownership were the source of split truth: the daemon now owns connected-host records, and the browser keeps only saved device-side connections. MCP Hub stays as BySpace's agent tool surface; MCP Server is the daemon's own control surface and follows the upstream model.

The upstream Hub integration and upstream plugin authentication are deliberate permanent non-goals for this subsystem. The upstream Hub feature is not being built; plugin authentication will follow a different reference. Recording them here keeps future alignment audits from re-opening the question.

## Considered Options

- **Keep BySpace's connection-level passwords and bearer subprotocol beside the upstream hello authentication**: rejected because the two handshake paths disagree on where credentials live, when a refusal is structured, and which failures look like a timeout. One user on one version makes a second path pure maintenance.
- **Fix only the password prompt and timeout copy**: rejected because the missing host-level password model, devices/access management, connected hosts and owner IPC are the actual source of the broken flow; a copy change would leave the rest diverged.
- **Keep host sync alongside upstream connected hosts**: rejected because two registries would both claim authority over host identity and routes.
- **Migrate saved browser passwords and host-sync records**: rejected because BySpace has one user and no compatibility contract; migration code would outlive its value immediately.

## Consequences

- Every device and daemon path that touches pairing, authorization, connected hosts, tunnels, Tailscale or MCP Server access matches the upstream behavior; a future alignment audit can diff those areas directly.
- Once implemented, the owner IPC endpoint replaces the CLI credential file and the local-credential injection into Local Web; local browser sessions then prove the host password like any other browser session.
- The upstream Hub and plugin authentication are excluded from parity checks and need separate decisions if they ever ship.
- Existing development state (stored host passwords, host-sync records) is ignored rather than migrated.
