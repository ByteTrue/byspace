import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { createBySpaceClient } from "@byspace/client";
import { createFileDeviceKeyStore } from "@byspace/client/node";

const [, , url, cwd] = process.argv;
const byspaceHome = join(process.env.HOME, "sdk");
function open(invite) {
  return createBySpaceClient({
    url,
    invite,
    deviceKeyStore: createFileDeviceKeyStore({ byspaceHome }),
    reconnect: { enabled: true, baseDelayMs: 100, maxDelayMs: 400 },
    connectTimeoutMs: 6000,
  });
}

// Close the test socket while leaving the SDK and its observers alive.
let active;
let connections = 0;
globalThis.WebSocket = class extends WebSocket {
  constructor(...args) {
    super(...args);
    active = this;
    connections++;
  }
};

const client = open(readFileSync(0, "utf8"));
let id;
try {
  await client.connect();
  const agent = await client.agents.create({
    cwd,
    config: { provider: "codex/isolated", modeId: "read-only" },
    prompt: "long",
  });
  id = agent.id;
  assert.equal((await agent.waitForFinish()).status, "idle");
} finally {
  await client.close();
}

const resumed = open();
try {
  await resumed.connect();
  const agent = resumed.agents.ref(id);
  const tail = await agent.timeline.refetch({
    direction: "before",
    limit: 50,
    projection: "projected",
  });
  assert.equal(tail.entries.length, 50);
  assert.equal(tail.entries.at(-1).item.text, "Text");
  const all = await agent.timeline.fetchAll();
  assert.equal(all.entries.length, 206);
  assert.equal(all.entries[0].item.text, "long");
  assert.equal(all.pageCount, 2);
  const list = await resumed.agents.list({ subscribe: {} });
  const changes = [];
  const unsubscribe = resumed.agents.subscribe((update) => changes.push(update));
  const events = [];
  const restored = Promise.withResolvers();
  const sub = agent.timeline.subscribe(({ event }) => {
    events.push(event.type);
    if (event.type === "subscription_restored") restored.resolve();
  });
  await sub.ready;
  const before = connections;
  active.close(4001, "Test disconnect");
  await Promise.race([
    restored.promise,
    delay(8000, null, { ref: false }).then(() => {
      throw new Error("Missing subscription restoration");
    }),
  ]);
  changes.length = 0;
  assert.equal((await agent.run("complete")).status, "idle");
  for (let i = 0; i < 50 && (!events.includes("turn_completed") || changes.length === 0); i++)
    await delay(50);
  assert.equal(connections, before + 1);
  assert.equal(events[0], "subscription_restored");
  assert.equal(events.filter((k) => k === "subscription_restored").length, 1);
  assert(events.includes("turn_completed"));
  assert(changes.some((change) => change.agent?.id === id));
  sub();
  unsubscribe();
  await list.subscription.release();

  const snapshot = await agent.refresh();
  const terminal = await resumed.terminals.create({
    workspaceId: snapshot.agent.workspaceId,
    command: "cmd.exe",
    args: ["/d", "/k"],
  });
  try {
    const decoder = new TextDecoder();
    let output = "";
    const stream = terminal.subscribe((event) => {
      if (event.type === "output") output += decoder.decode(event.data, { stream: true });
    });
    try {
      await stream.ready;
      terminal.sendKeys(["set /a 318+127", "Enter"]);
      for (let i = 0; i < 100 && !output.includes("445"); i++) await delay(50);
      assert(output.includes("445"));
      assert((await terminal.capture()).lines.includes("445"));
    } finally {
      stream.release();
    }
  } finally {
    await terminal.kill();
  }
} finally {
  await resumed.close();
}
