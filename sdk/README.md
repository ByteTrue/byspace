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
