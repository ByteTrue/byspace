# BySpace Client SDK Examples

The examples use `@byspace/client` and its Node device store. For the first connection, ask the host owner for a single-use device invitation. Put the private JSON response’s `token` value in `BYSPACE_SDK_INVITE` for this process only. Clear the variable after pairing. The Node client below saves a device key per daemon in `~/.byspace-sdk`. Keep this directory private. Set `BYSPACE_SDK_URL` to use a different host or port.

The regular daemon defaults to `ws://127.0.0.1:6867/ws`. For the repository development daemon, use `ws://127.0.0.1:6868/ws`. Select an installed `provider/model` with `BYSPACE_SDK_PROVIDER` and a prompt with `BYSPACE_SDK_PROMPT`. The agent works in the directory where you run the example.

Build from `packages/client` after installing workspace dependencies. The last command below runs the example in that directory. To inspect another project, change to it first and pass the absolute path of the compiled script to Node.

```sh
npm run build
npx tsc -p tsconfig.examples.json --noEmit false --rootDir examples --outDir build/examples
node build/examples/quickstart.js
```

- `quickstart.ts` runs one agent and prints its reply. It uses the shared connection setup in `client.ts`. The other files export functions.
- `workspaces.ts` covers creating a fresh workspace, opening by directory, refreshing, and archiving.
- `agents-and-providers.ts` covers provider discovery, creating agents, and waiting for turns.
- `events-and-timeline.ts` covers subscribing to workspace, agent, and timeline events, plus refetching a timeline page.
- `issue-to-agent.ts` turns an issue record into a visible BySpace workspace and agent.
- `parallel-review.ts` launches several reviewers concurrently and cleans them up.
- `provider-settings.ts` covers provider settings that are currently daemon config-backed.

Provider profiles, provider env vars, custom binaries, and additional models are still raw daemon config behavior. The SDK exposes them through `client.config.get()` and `client.config.patch()` until first-class provider settings RPCs exist.
