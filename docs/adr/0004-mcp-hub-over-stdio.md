# MCP Hub Is a Stdio Subcommand the User Connects by Hand

BySpace absorbs the Satchel capability toolbox (image understanding, image and video generation, web search and fetch) as the **MCP Hub**: an MCP server run as a stdio subcommand of the `byspace` binary, configured in the host's settings, and connected to each agent by the user from a copyable MCP server entry and a setup prompt. This does not reverse the retirement of BySpace's own MCP tools (agent, workspace, and schedule control stay with the bundled skill and CLI): the Hub is a capability toolbox the user opts into, not BySpace's control surface, and BySpace never injects it into the agents it launches.

## Considered Options

- **Streamable HTTP at `/mcp` on the daemon**: rejected. The daemon cannot see the calling agent's working directory, so relative `path` and image arguments would break; a password-protected daemon would force a bearer token into every copied entry; and a tunnel forwarding the daemon port would expose the tools off-host. Its one advantage, configuration changes applying immediately, the stdio server keeps by rereading its configuration on every tool call.
- **Inject the Hub into launched agents automatically**: rejected for the same reason the BySpace MCP tools were retired: per-provider injection paths that drift apart, and tools the user never asked for.
- **Keep Satchel as a separate binary**: rejected. Configuration belongs in BySpace's settings, and a second binary means a second install and update channel.

## Consequences

- Hub credentials live in their own owner-only file under `BYSPACE_HOME`, not in the daemon config, because the daemon config is sent whole to clients and host sync refuses credential fields. Clients can set or clear a secret but never read it back.
- Turning a capability on or off changes the tool list, so it applies when the agent's next session starts its MCP process; vendor, model, and credential changes apply on the next call.
- The parity surface guard (`scripts/parity-surface.test.mjs`) must name the Hub's tools explicitly rather than assert that Go serves no MCP.
