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

## Select a Host and inspect its Providers

Keep one client per Host. Use the exact `serverId` from the saved Host record. Each client keeps its own connection, so two Hosts can use the same Provider ID without sharing a catalog or account report. For a Host already registered through an authorized bridge, pass `{ origin, serverId }` where `origin` is a connected SDK client. Closing a routed client releases its route while the origin can continue serving other clients.

```ts
const north = createBySpaceClient({ url: northUrl, serverId: northId });
const south = createBySpaceClient({ origin: north, serverId: southId });
await north.connect();
try {
  await south.connect();
  const selected = south;
  const release = selected.providers.subscribe(({ entries }) => {
    console.log(entries.filter((entry) => entry.status === "ready"));
  });
  try {
    const catalog = await selected.providers.snapshot({ cwd });
    const provider = catalog.entries.find((entry) => entry.status === "ready");
    if (provider) {
      const [models, modes] = await Promise.all([
        selected.providers.listModels(provider.provider, { cwd }),
        selected.providers.listModes(provider.provider, { cwd }),
      ]);
      console.log(
        await selected.providers.listControls({
          provider: provider.provider,
          cwd,
          model: models[0]?.id,
          modeId: modes[0]?.id,
        }),
      );
    }
    const { providers: reports } = await selected.usage.list();
    const source = reports.find((report) => report.refresh === "manual");
    if (source) console.log(await selected.usage.refresh(source.sourceId));
  } finally {
    release();
  }
} finally {
  await south.close();
  await north.close();
}
```

Catalog entries can be loading. Read a fresh snapshot after reconnect to pick up missed updates. Usage reads return the daemon's status, including `not_fetched`, `missing` and `unsupported`, and preserve reported percentages and available last-successful readings. Select an exact source ID for a manual refresh.

`client.config.get()` returns the Host ID, opaque Provider revision, and allowed Provider display settings. Credential presence is included when the daemon provides it. To rename a custom Provider, call `client.config.renameProvider({ serverId, provider, revision, label })` using the ID and revision from that read. Handle `STALE_CONFIG` by rereading and reconciling the edit. After `DELIVERY_UNCONFIRMED`, wait for the same Host to reconnect and read its current configuration before deciding whether to retry. `REQUEST_REFUSED` reports a definitive refusal. These calls use the existing Host grants.

To run the installed consumer against two disposable daemons and a local fault-injection proxy, build the Go executable at `.dev/bin/byspace` using `npm run build:daemon`, then run `BYSPACE_SDK_HOST_TEST=1 npm --prefix sdk test`. The fixture configures synthetic quota sources and uses isolated homes and loopback ports.
