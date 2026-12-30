import { once } from "node:events";
import assert from "node:assert/strict";
import { createBySpaceClient, UnconfirmedDelivery, DaemonRpcError } from "@bytetrue/sdk";
const [url, serverId, workspaceId, cwd] = process.argv.slice(2);
async function fixture(command) {
  const done = once(process.stdin, "data");
  process.stdin.resume();
  console.log(command);
  await done;
  process.stdin.pause();
}
let dropped = false;
// Drop only the first accepted reply at the socket boundary. The Host still commits the send.
globalThis.WebSocket = class extends WebSocket {
  constructor(...args) {
    super(...args);
    this.addEventListener("message", (event) => {
      const message = JSON.parse(event.data).message;
      if (!dropped && message?.type === "agent.message.send.response" && message.payload.accepted) {
        dropped = true;
        event.stopImmediatePropagation();
        this.close();
      }
    });
  }
};
const client = createBySpaceClient({ url, serverId });
try {
  await client.connect();
  assert.equal((await client.getDaemonStatus()).serverId, serverId);
  const agent = await client.agent.create({
    workspaceId,
    cwd,
    provider: "pi",
    title: "Disposable",
  });
  assert.equal(agent.workspaceId, workspaceId);
  assert.equal(agent.title, "Disposable");
  assert.equal((await client.agent.get(agent.id)).id, agent.id);
  await client.agent.clearAttention(agent.id);
  await assert.rejects(
    client.agent.create({ provider: "pi", cwd, workspaceId, toolPolicy: { preapproved: [] } }),
    /tool policy/i,
  );
  const scoped = { provider: "pi", cwd, workspaceId };
  for (const execution of ["none", "read-only"]) {
    const restricted = await client.agent.create({
      ...scoped,
      title: execution,
      toolPolicy: { execution },
    });
    assert.equal(restricted.workspaceId, workspaceId);
  }
  const toolPolicy = { execution: "none" };
  for (const overrides of [
    { toolPolicy: { ...toolPolicy, extra: true } },
    { toolPolicy: null },
    { provider: "codex", toolPolicy },
    { toolPolicy, initialPrompt: "Return JSON", outputSchema: { type: "object" } },
  ]) {
    await assert.rejects(client.agent.create({ ...scoped, ...overrides }), /tool policy/i);
  }
  console.log("Created and fetched Agent in exact Workspace and checked tool restrictions");
  const structured = await client.agent.create({
    workspaceId,
    cwd,
    provider: "codex",
    title: "JSON",
    initialPrompt: "Return JSON",
    outputSchema: { type: "object", properties: { ok: { type: "boolean" } } },
  });
  const result = await client.agent.wait(structured.id);
  assert.equal(result.status, "idle");
  assert.deepEqual(JSON.parse(result.lastMessage), { ok: true });
  const controller = new AbortController();
  const cancelled = assert.rejects(client.agent.wait("target", { signal: controller.signal }), {
    name: "AbortError",
  });
  controller.abort();
  await cancelled;
  console.log("Structured result and wait cancellation passed");
  const recent = await client.agent.sessions({ providers: ["pi"], cwd });
  const session = recent.entries[0];
  const input = {
    workspaceId,
    cwd,
    providerId: session.providerId,
    providerHandleId: session.providerHandleId,
  };
  const imported = await client.agent.import(input);
  assert.equal(imported.workspaceId, workspaceId);
  await assert.rejects(client.agent.import(input), /already imported/);
  assert.equal((await client.agent.get(imported.id)).id, imported.id);
  const before = await client.agent.get("question");
  assert.equal(before.requiresAttention, true);
  assert.ok(Array.isArray(before.availableModes));
  const permission = before.pendingPermissions[0];
  await client.agent.answer("question", permission.id, {
    behavior: "allow",
    updatedInput: { answers: { Release: "confirmed" } },
  });
  assert.equal((await client.agent.get("question")).requiresAttention, false);
  await assert.rejects(client.agent.answer("question", permission.id, { behavior: "deny" }));
  await assert.rejects(client.agent.setMode("target", "invalid", "pi"));
  console.log("Import, attention, answer, stale answer and mode refusal passed");
  const page = await client.agent.timeline("target", { limit: 1 });
  assert.deepEqual(page.endCursor, { epoch: page.epoch, seq: 3 });
  const older = await client.agent.timeline("target", {
    direction: "before",
    cursor: page.startCursor,
    limit: 1,
  });
  assert.equal(older.endCursor.seq, 2);
  const next = await client.agent.timeline("target", {
    direction: "after",
    cursor: older.endCursor,
  });
  assert.deepEqual(next.entries, page.entries);
  const reset = await client.agent.timeline("target", {
    direction: "after",
    cursor: { epoch: "old", seq: 3 },
    limit: 1,
  });
  assert.equal(reset.reset, true);
  const children = await client.agent.children("target");
  const child = await client.agent.childTimeline("target", children[0].id, { limit: 1 });
  assert.equal(child.parentAgentId, "target");
  assert.equal(child.subagentId, "child");
  assert.equal(child.rows.length, 1);
  console.log("Exact cursor, epoch reset and child owner passed");
  const delivered = [];
  const childrenSeen = [];
  const errors = [];
  const resumed = Promise.withResolvers();
  const stream = client.agent.follow(
    "target",
    older.endCursor,
    (update) => {
      delivered.push(...update.entries.map((entry) => entry.seqEnd));
      if (delivered.includes(4)) resumed.resolve();
    },
    (error) => errors.push(error),
  );
  await stream.ready;
  assert.deepEqual(delivered, [3]);
  const childStream = client.agent.observeChild("target", "child", (update) =>
    childrenSeen.push(update.parentAgentId),
  );
  await childStream.ready;
  const recovered = Promise.withResolvers();
  let offlineEvent;
  const release = client.subscribeConnectionStatus((status) => {
    if (status === "disconnected") offlineEvent = fixture("emit");
    if (dropped && status === "connected") recovered.resolve();
  });
  await assert.rejects(
    client.agent.send("target", "guide", { messageId: "stable", activeTurnBehavior: "steer" }),
    (error) =>
      error instanceof UnconfirmedDelivery &&
      error.code === "DELIVERY_UNCONFIRMED" &&
      error.agentId === "target" &&
      error.messageId === "stable",
  );
  await recovered.promise;
  release();
  await offlineEvent;
  assert.equal((await client.agent.receipt("target", "stable")).status, "accepted");
  assert.equal((await client.agent.receipt("question", "stable")).status, "unknown");
  console.log("Recovered a lost acknowledgement without a second steer");
  await client.agent.interrupt("target");
  assert.equal((await client.agent.get("target")).status, "idle");
  await resumed.promise;
  assert.deepEqual(delivered, [3, 4]);
  const seen = Promise.withResolvers();
  const live = [];
  const more = client.agent.follow(
    "target",
    { epoch: page.epoch, seq: 4 },
    (update) => {
      live.push(...update.entries.map((entry) => entry.seqEnd));
      seen.resolve();
    },
    (error) => errors.push(error),
  );
  await more.ready;
  stream.dispose();
  stream.dispose();
  await fixture("emit");
  await seen.promise;
  assert.deepEqual(delivered, [3, 4]);
  assert.deepEqual(childrenSeen, ["target"]);
  await fixture("revoke");
  await assert.rejects(
    client.agent.receipt("target", "stable"),
    (error) => error instanceof DaemonRpcError && error.code === "access_denied",
  );
  await fixture("emit");
  await client.getDaemonStatus();
  assert.deepEqual(live, [5]);
  assert.deepEqual(childrenSeen, ["target"]);
  assert.deepEqual(errors, []);
  more.dispose();
  childStream.dispose();
  console.log(
    "Resumed across disconnect, suppressed duplicates and enforced live scope revocation",
  );
} catch (error) {
  console.error(error.stack);
  process.exitCode = 1;
} finally {
  await client.close();
}
assert.throws(
  () =>
    client.agent.follow(
      "target",
      { epoch: "old", seq: 1 },
      () => {},
      () => {},
    ),
  /closed/,
);
const mismatch = createBySpaceClient({ url, serverId: serverId + "-wrong", reconnect: false });
try {
  await assert.rejects(mismatch.connect(), { code: "HOST_IDENTITY_MISMATCH" });
} finally {
  await mismatch.close();
}
