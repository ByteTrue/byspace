# BySpace TypeScript SDK

Connect a standalone Node 22+ ESM program to one BySpace Host over its direct WebSocket endpoint or an authorized route. Build and pack from a BySpace checkout with the repository dependencies installed, then install the archive in your project.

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

Use a provider with structured output support, such as Codex or OpenCode v1. Validate the returned JSON before use. Aborting a wait releases its local listener and timer. The Host may continue waiting until its deadline. Use `agent.interrupt(id)` to stop the turn.

- Discover sessions with `agent.sessions({ cwd, providers: ["pi"] })`. Pass the chosen entry's `providerId`, `providerHandleId`, and `cwd` together with `workspaceId` to `agent.import`. Save the returned ID and use `agent.get(id)` after reconnect. A repeated import can be refused.
- Inspect `requiresAttention`, `currentModeId` and `pendingPermissions` on the latest snapshot. Use `agent.answer(id, request.id, response)` with the current action or question answers. A stale answer or unsupported `agent.setMode(id, modeId, expectedProvider)` rejects. Refetch before deciding again. Use `agent.clearAttention(id)` to mark attention read.
- Persist a fresh message ID **before** calling `agent.send(id, text, { messageId, activeTurnBehavior: "steer" })`. On `UnconfirmedDelivery`, query `agent.receipt(id, messageId)` on the same Host. An accepted receipt confirms admission. Pending and unknown leave the outcome unresolved. Never replay an uncertain send.

## Restrict Pi tool calls

On a connected client, pass an explicit execution limit when creating an Agent.

```ts
const reader = await client.agent.create({
  provider: "pi",
  workspaceId,
  cwd,
  toolPolicy: { execution: "read-only" },
});
```

- `"read-only"` permits only the exact Pi tool named `read` when it is already active. `"none"` blocks every tool call. Omitting `toolPolicy` keeps ordinary creation behavior.
- These limits govern Pi RPC tool calls. Existing filesystem and Workspace permissions still apply. They provide no process isolation or new access. The Host saves the limit with this Agent and verifies its built-in extension before sending work, including after restart. Restricted prompts keep a provisional title when no title is supplied.
- The client refuses a Host without the runtime capability. The Host resolves aliases and profiles and rejects other protocols, provider switches, custom bridge overrides, per-Agent MCP servers and environment overrides. A missing guard stops the session before a prompt.
- A request combining `toolPolicy` and `outputSchema` fails. Permission preapproval (native or MCP) and unmatched ask/deny rules concern permission requests that reach a daemon. They cannot guarantee tool execution limits and are unsupported here. Never retry a failed create with fewer restrictions.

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

Pass the current schedule’s `revision` as `expectedRevision` to `scheduleUpdate`. On `schedule_edit_conflict`, inspect the same ID again, review the winning edit and submit only the desired changes against the new revision. Never replay a stale update automatically.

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

The SDK preserves daemon refusal codes and request IDs on `DaemonRpcError` and retains operation-specific response fields such as `error`, `success` and `archivedAt`. A new Workspace, Terminal or schedule request made while disconnected fails with `NOT_CONNECTED`. After an interrupted edit or run, reconnect and inspect the resource or its run history. Retry a desired label assignment if needed. For a run once, use the recorded run outcome before making another request.

To verify these domains against a real local Host, run `npm run build:daemon-web-ui`, `npm run build:daemon`, then `npm --prefix sdk test -- --agent --workspace`. The test installs the package offline, uses a disposable daemon and synthetic Agent, and verifies cleanup.

## Select a Host and inspect its Providers

Keep one client per Host. Use the exact `serverId` from the saved Host record. A mismatch rejects `connect()` with `HOST_IDENTITY_MISMATCH`. Each client keeps its own connection, so two Hosts can use the same Provider ID without sharing a catalog or account report. For a Host already registered through an authorized bridge, pass `{ origin, serverId }` where `origin` is a connected SDK client. Closing a routed client releases its route while the origin can continue serving other clients.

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

To run the installed consumer against two disposable daemons and a local fault-injection proxy, build the Go executable at `.dev/bin/byspace` using `npm run build:daemon`, then run `npm --prefix sdk test -- --host`. The fixture configures synthetic quota sources and uses isolated homes and loopback ports. Run `npm --prefix sdk test -- --agent --workspace --host` to exercise all three consumers against one offline installation.
