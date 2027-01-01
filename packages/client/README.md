# @byspace/client

TypeScript SDK for building integrations on top of a BySpace daemon.

```bash
npm install @byspace/client
```

For the first connection, ask the host owner for a single-use device invitation. Put the private JSON response’s `token` value in `BYSPACE_SDK_INVITE` for this process only. Clear the variable after pairing. The Node client below saves a device key per daemon in `~/.byspace-sdk`. Keep this directory private. Set `BYSPACE_SDK_URL` to use a different host or port.

```ts
import { homedir } from "node:os";
import { join } from "node:path";
import { createBySpaceClient } from "@byspace/client";
import { createFileDeviceKeyStore } from "@byspace/client/node";

const client = createBySpaceClient({
  url: process.env.BYSPACE_SDK_URL ?? "ws://127.0.0.1:6867/ws",
  deviceKeyStore: createFileDeviceKeyStore({ byspaceHome: join(homedir(), ".byspace-sdk") }),
  invite: process.env.BYSPACE_SDK_INVITE,
});
try {
  await client.connect();
  const agent = await client.agents.create({
    config: { provider: "codex/gpt-5.5" },
    cwd: process.cwd(),
    prompt: "Review the current diff and name the riskiest change.",
  });

  const result = await agent.waitForFinish();
  console.log(result.status, result.lastMessage);
} finally {
  await client.close();
}
```

Use the package root for the client API and `@byspace/client/node` for Node utilities. Imports under `@byspace/client/internal/*` are unsupported implementation details used by BySpace's own packages.

Read the [SDK documentation](../../public-docs/sdk/index.md) for agents, workspaces, terminals, provider discovery, events, recipes, and the API reference. Runnable TypeScript patterns also live in [`examples/`](./examples/README.md).

## Runtime

The client needs a WebSocket implementation. Modern browsers and Node.js 22 provide one globally.

Use a WebSocket URL ending in `/ws`, such as `ws://127.0.0.1:6867/ws`.

The client advertises its supported protocol capabilities by default. Optional `capabilities`
overrides extend or override that declaration; browser hosting must be supplied by the caller.
Connecting alone does not subscribe to agent timelines or catalog events. See the
[event guide](../../public-docs/sdk/providers-and-events.md) for subscription lifetimes and timeline replacements.

## Stability

Hub management and third-party plugin loading, execution, and configuration are excluded.

The high-level API exported from `@byspace/client` is the supported SDK surface. The SDK and daemon remain protocol-compatible across versions, but newly added capabilities can require a newer daemon.
