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

## Operate one Workspace

Use the returned Workspace ID for edits, scripts, Terminal selection and recovery. `workspace.addProject(cwd)` registers a Project. `workspace.openProject(cwd)` opens or resolves its ordinary Workspace. Scheduled local runs can own separate Workspace records on the same directory, so use their recorded IDs from `schedules.scheduleLogs({ id })`.

```ts
const { workspace, error } = await client.workspace.openProject("/path/to/project");
if (!workspace || error) throw new Error(error ?? "Workspace unavailable");

await client.workspace.setWorkspaceLabel({
  workspaceId: workspace.id,
  label: { name: "Integration", color: "teal" },
  assigned: true,
});

const { terminalId, error: startError } = await client.workspace.startWorkspaceScript(
  workspace.id,
  "check",
);
if (!terminalId || startError) throw new Error(startError ?? "Script Terminal unavailable");

const decoder = new TextDecoder();
const unsubscribeOutput = client.terminal.onOutput(terminalId, (bytes) =>
  process.stdout.write(decoder.decode(bytes, { stream: true })),
);
try {
  const attachment = await client.terminal.attach(terminalId);
  if (attachment.error) throw new Error(attachment.error);
  // Keep the observer until the caller is done following this session.
  const { lines } = await client.terminal.capture(terminalId, { start: -10, stripAnsi: true });
  console.log(lines);
} finally {
  unsubscribeOutput();
  client.terminal.detach(terminalId);
}
```

An attachment or captured rows confirm a server Terminal session. A session can retain output after a script stops. Read the script lifecycle to determine whether the script is running. `detach(id)` releases the stream for this client. `close(id)` closes the selected Host Terminal. The outer `client.close()` releases the connection and its observers. After reconnect, attach again by ID and use `capture` to read retained rows.

Archive by reviewing `previewWorkspaceArchive(id)` and passing the review revision to `archiveWorkspace(id, revision)`. Before restoring, call `inspectWorkspaceRecovery(id)` and pass its current `restore` or `unarchive` action to `restoreWorkspace` with the same ID.

## Manage a schedule

Use an explicit target when creating a schedule and the returned schedule ID for later operations. `scheduleResume({ id })` and `schedulePause({ id })` control future cadence. `scheduleRunOnce({ id })` requests an extra run and returns its recorded outcome. The Host continues runs it already admitted when you pause the cadence.

```ts
const { schedule } = await client.schedules.scheduleCreate({
  name: "Weekly review",
  prompt: "Review the latest changes",
  cadence: { type: "cron", expression: "0 9 * * 1", timezone: "America/New_York" },
  target: { type: "agent", agentId },
  runOnCreate: false,
});
if (!schedule) throw new Error("Schedule unavailable");
await client.schedules.schedulePause({ id: schedule.id });
```

The SDK preserves daemon refusal codes and request IDs on `DaemonRpcError` and retains operation-specific response fields such as `error`, `success` and `archivedAt`. A new domain request made while disconnected fails with `NOT_CONNECTED`. After an interrupted edit or run, reconnect and inspect the resource or its run history. Retry a desired label assignment if needed. For a run once, use the recorded run outcome before making another request.

To verify these domains against a real local Host, run `npm run build:daemon-web-ui`, `npm run build:daemon`, then `npm --prefix sdk test -- --workspace`. The test installs the package offline, uses a disposable daemon and synthetic Agent, and verifies cleanup.
