# BySpace TypeScript SDK

Connect a standalone Node 22+ ESM program to one BySpace Host over its direct WebSocket endpoint. Build and pack from a BySpace checkout with the repository dependencies installed, then install the archive in your project.

```sh
# From the BySpace checkout
npm pack ./sdk

# From your Node project
npm install --offline /path/to/byspace/bytetrue-sdk-0.38.1.tgz
```

```ts
import { BySpaceClientError, createBySpaceClient } from "@bytetrue/sdk";

const client = createBySpaceClient({ url: "ws://127.0.0.1:6777/ws", reconnect: false });
const unsubscribe = client.subscribeConnectionStatus(console.log);

try {
  await client.connect();
  const { serverId, pid } = await client.getDaemonStatus();
  console.log({ serverId, pid });
} catch (error) {
  if (error instanceof BySpaceClientError) {
    console.error(error.code, error.reason ?? error.message);
  } else {
    throw error;
  }
} finally {
  unsubscribe();
  await client.close();
}
```

Use `password` when the Host's direct endpoint requires daemon password authentication. Pass it as a separate option and use a trusted direct endpoint.

The SDK reconnects by default. An interrupted status request rejects with `DAEMON_STATUS_FAILED`. Issue a fresh request after the next `connected` notification. A hello refusal rejects `connect()` with `HELLO_REJECTED` and an allowlisted reason, or `unknown` for an unrecognized reason. Status notifications arrive asynchronously. The unsubscribe function and `close()` release observers, and `close()` also settles pending work and releases the transport. Create a new client to connect after closing.

## Integration contract

Use the package root for the standalone lifecycle and status request. The package builds against the checked-out BySpace daemon protocol. The status result exposes `requestId`, `serverId`, `pid`, and the optional `version` from the canonical daemon status response. The Web app and SDK both use the existing `DaemonConnection`, WebSocket adapter, schemas and validator. The package tarball bundles the required runtime code and ships TypeScript declarations. Keep changes for future domain clients behind the package root.

Run `npm --prefix sdk test` from the repository root to pack the private package, install it offline into a fresh Node project, typecheck the installed declarations, and run the in-memory peer fixture in a separate Node process.

## Drive one Agent

Pass the known Host `serverId` alongside `url` to pin the handshake across reconnects. Use the Workspace ID returned by that Host. An Agent ID belongs to that Host, and a provider child ID belongs to its parent Agent.

```ts
const client = createBySpaceClient({ url, serverId });
try {
  await client.connect();
  const { agent } = client;
  const created = await agent.create({
    workspaceId,
    cwd,
    provider: "codex",
    initialPrompt: "Return the branch name",
    outputSchema: { type: "object", properties: { branch: { type: "string" } } },
  });
  const result = await agent.wait(created.id, { signal });
  if (result.status === "idle" && result.lastMessage) {
    const output: unknown = JSON.parse(result.lastMessage);
    console.log(output);
  }
} finally {
  await client.close();
}
```

The provider must support the schema. The Host does not apply per-Agent tool policies to ordinary creation, so the SDK rejects them. Validate the returned JSON before use. Aborting a wait releases its local listener and timer. The Host may continue waiting until its deadline. Use `agent.interrupt(id)` to stop the turn.

- Discover sessions with `agent.sessions({ cwd, providers: ["pi"] })`. Pass the chosen entry's `providerId`, `providerHandleId`, and `cwd` together with `workspaceId` to `agent.import`. Save the returned ID and use `agent.get(id)` after reconnect. A repeated import can be refused.
- Inspect `requiresAttention`, `currentModeId` and `pendingPermissions` on the latest snapshot. Use `agent.answer(id, request.id, response)` with the current action or question answers. A stale answer or unsupported `agent.setMode(id, modeId, expectedProvider)` rejects. Refetch before deciding again. Use `agent.clearAttention(id)` to mark attention read.
- Persist a fresh message ID **before** calling `agent.send(id, text, { messageId, activeTurnBehavior: "steer" })`. On `UnconfirmedDelivery`, query `agent.receipt(id, messageId)` on the same Host. An accepted receipt confirms admission. Pending and unknown leave the outcome unresolved. Never replay an uncertain send.

## Follow committed history

```ts
const page = await client.agent.timeline(id, { limit: 50 });
render(page);
const stream = client.agent.follow(
  id,
  page.endCursor ?? { epoch: page.epoch, seq: 0 },
  (next) => {
    if (next.reset || next.gap) clearHistory();
    render(next);
  },
  console.error,
);
await stream.ready;
// Dispose when leaving this Agent.
stream.dispose();
```

Use `direction: "before"` with the page's `startCursor` for older rows. Save the exact `endCursor` after applying a page. The follower subscribes before catching up and rechecks canonical history on reconnect. It reports replacement pages on epoch changes. Dispose on scope changes and restart from the last applied cursor after a failure. A child has a separate history. Use `children(id)`, `childTimeline(id, childId, options)` and `observeChild(id, childId, listener)` on the Agent client. Child callbacks are live updates. Repage on reconnect with the child epoch and row sequence.

Run `npm --prefix sdk run test:agent` to exercise the offline installation against an isolated Go Host with a disposable provider.
