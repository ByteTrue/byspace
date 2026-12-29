import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { once } from "node:events";
import { mkdtempSync, rmSync } from "node:fs";
import { createConnection, createServer } from "node:net";
import { tmpdir } from "node:os";
import { dirname, resolve as resolvePath } from "node:path";
import { fileURLToPath } from "node:url";

// Starts an isolated local workerd instance. It never starts a BySpace daemon,
// contacts a deployed hostname, or opens a real agent/session.
const ROOT = resolvePath(dirname(fileURLToPath(import.meta.url)), "..");
let mode = process.argv.includes("--live-budget") ? "live" : "default";
const DAILY_BUDGETS = { default: 12, live: 4, budget: 8, close: 12, concurrent: 1_000_000 };
if (process.argv.includes("--budget")) mode = "budget";
if (process.argv.includes("--close")) mode = "close";
if (process.argv.includes("--concurrent")) mode = "concurrent";
const DAILY_BUDGET = DAILY_BUDGETS[mode];
const port = await freePort();
const stateDirectory = mkdtempSync(`${tmpdir()}/byspace-relay-local-`);
const origin = `http://127.0.0.1:${port}`;
const wsOrigin = `ws://127.0.0.1:${port}`;
const wrangler = spawn(
  process.execPath,
  [
    // Own the CLI directly. Killing its launcher alone leaves the Worker running on Windows.
    resolvePath(ROOT, "node_modules/wrangler/wrangler-dist/cli.js"),
    "dev",
    "--local",
    `--persist-to=${stateDirectory}`,
    "--ip=127.0.0.1",
    `--port=${port}`,
    "--log-level=log",
    "--config=wrangler.jsonc",
    `--var=RELAY_DAILY_REQUEST_BUDGET:${DAILY_BUDGET}`,
  ],
  {
    // Wrangler runs the configured npm build in its working directory.
    cwd: resolvePath(ROOT, "workers/relay"),
    stdio: ["ignore", "pipe", "pipe"],
    env: {
      ...process.env,
      CI: "1",
      CLOUDFLARE_CF_FETCH_ENABLED: "false",
      WRANGLER_SEND_METRICS: "false",
    },
  },
);
let workerLog = "";
wrangler.stdout.on("data", (data) => {
  workerLog += data;
});
wrangler.stderr.on("data", (data) => {
  workerLog += data;
});

try {
  await waitForWorker();
  if (mode === "budget") await testSharedBudget();
  else if (mode === "live") await testLiveBudget();
  else if (mode === "close") await testClose();
  else if (mode === "concurrent") await testConcurrentStreams();
  else await testRouting();
} catch (error) {
  console.error(workerLog.slice(-8000));
  throw error;
} finally {
  if (wrangler.exitCode === null) wrangler.kill("SIGTERM");
  await Promise.race([
    new Promise((resolve) => wrangler.once("exit", resolve)),
    new Promise((resolve) => setTimeout(resolve, 10_000)),
  ]);
  rmSync(stateDirectory, { recursive: true, force: true, maxRetries: 5 });
}

async function freePort() {
  const probe = createServer();
  await new Promise((resolve, reject) =>
    probe.listen(0, "127.0.0.1", resolve).once("error", reject),
  );
  const availablePort = probe.address().port;
  await new Promise((resolve) => probe.close(resolve));
  return availablePort;
}

async function waitForWorker() {
  const deadline = Date.now() + 90_000;
  while (Date.now() < deadline) {
    if (wrangler.exitCode !== null)
      throw new Error(`local Worker exited (${wrangler.exitCode})\n${workerLog}`);
    try {
      const response = await fetch(`${origin}/health`);
      if (response.ok) return;
    } catch {}
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  throw new Error(`local Worker did not become ready\n${workerLog}`);
}

async function workerWarnings() {
  // Local workerd exposes DO console logs through its observability API rather than Wrangler's stdout.
  const response = await fetch(`${origin}/cdn-cgi/local/explorer/api/local/observability/query`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ sql: "SELECT message FROM logs" }),
  });
  assert.equal(response.status, 200);
  return response.text();
}

function connect(serverId, role, connectionId) {
  const query = new URLSearchParams({ serverId, role, v: "2" });
  if (connectionId) query.set("connectionId", connectionId);
  const socket = new WebSocket(`${wsOrigin}/ws?${query}`);
  const messages = [];
  const waits = [];
  const closed = new Promise((resolve) =>
    socket.addEventListener("close", (event) => resolve(event), { once: true }),
  );
  socket.addEventListener("message", (event) => {
    const data = typeof event.data === "string" ? event.data : String(event.data);
    const waiter = waits.shift();
    if (waiter) waiter.resolve(data);
    else messages.push(data);
  });
  const opened = new Promise((resolve, reject) => {
    const timeout = setTimeout(() => reject(new Error("WebSocket open timed out")), 10_000);
    socket.addEventListener(
      "open",
      () => {
        clearTimeout(timeout);
        resolve();
      },
      { once: true },
    );
    socket.addEventListener("error", () => reject(new Error("local relay socket failed")), {
      once: true,
    });
  });
  function next() {
    if (messages.length) return Promise.resolve(messages.shift());
    return new Promise((resolve, reject) => {
      const timeout = setTimeout(() => reject(new Error("relay message timed out")), 10_000);
      waits.push({
        resolve: (data) => {
          clearTimeout(timeout);
          resolve(data);
        },
      });
    });
  }
  return { socket, opened, next, closed };
}

async function testRouting() {
  const control = connect("local-routing-proof", "server");
  await control.opened;
  assert.equal(JSON.parse(await control.next()).type, "sync");
  control.socket.send(JSON.stringify({ type: "ping" }));
  assert.equal(JSON.parse(await control.next()).type, "pong");

  const client = connect("local-routing-proof", "client", "local-one");
  await client.opened;
  assert.equal(JSON.parse(await control.next()).type, "connected");
  const daemon = connect("local-routing-proof", "server", "local-one");
  await daemon.opened;
  const opaque = JSON.stringify({
    nonce: "local-only",
    ciphertext: "opaque-relay-payload",
  });
  client.socket.send(opaque);
  assert.equal(await daemon.next(), opaque);
  daemon.socket.send(opaque);
  assert.equal(await client.next(), opaque);

  // Crossing the observation threshold leaves both new handshakes and established traffic intact.
  const other = connect("another-room", "server");
  await other.opened;
  assert.equal(JSON.parse(await other.next()).type, "sync");
  console.log("PASS routing and handshake availability after the observation threshold");
  for (const peer of [client, daemon, control]) peer.socket.close();
}

async function testSharedBudget() {
  // Different rooms share one observation counter, without disconnecting clients at the threshold.
  for (let index = 0; index < DAILY_BUDGET / 2 + 1; index++) {
    const peer = connect(`local-shared-room-${index}`, "server");
    await peer.opened;
    assert.equal(JSON.parse(await peer.next()).type, "sync");
    peer.socket.close();
  }
  assert.match(await workerWarnings(), /relay daily request observation threshold exceeded/);
  console.log("PASS rooms share one observation counter without refusing excess handshakes");
}

async function closeResult(peer) {
  return Promise.race([
    peer.closed,
    new Promise((resolve) => setTimeout(() => resolve(null), 3000)),
  ]);
}

async function testClose() {
  const control = connect("local-close", "server");
  await control.opened;
  assert.equal(JSON.parse(await control.next()).type, "sync");
  control.socket.close(1000, "done");
  const close = await closeResult(control);
  assert.equal(close?.code, 1000, "control close should complete normally");
  assert.equal(close?.reason, "done");

  const client = await rawSocket("local-raw-close", "client", "raw-one");
  const daemon = await rawSocket("local-raw-close", "server", "raw-one");
  client.close(1000, "done");
  const clientFrame = await client.nextFrame();
  client.close(1000, "done");
  assert.equal(clientFrame?.opcode, 8);
  assert.equal(clientFrame?.payload.readUInt16BE(), 1000);
  assert.equal(clientFrame?.payload.subarray(2).toString(), "done");
  const daemonFrame = await daemon.nextFrame();
  assert.equal(daemonFrame?.opcode, 8, "daemon should receive the client's departure close frame");
  assert.equal(daemonFrame?.payload.readUInt16BE(), 1001);
  assert.equal(daemonFrame?.payload.subarray(2).toString(), "Client disconnected");
  daemon.close(1001, "Client disconnected");
  client.destroy();
  daemon.destroy();

  const secondClient = await rawSocket("local-raw-close-two", "client", "raw-two");
  const secondDaemon = await rawSocket("local-raw-close-two", "server", "raw-two");
  secondDaemon.close(1000, "done");
  const secondDaemonFrame = await secondDaemon.nextFrame();
  assert.equal(secondDaemonFrame?.payload.readUInt16BE(), 1000);
  const secondClientFrame = await secondClient.nextFrame();
  assert.equal(secondClientFrame?.opcode, 8);
  assert.equal(secondClientFrame?.payload.readUInt16BE(), 1012);
  assert.equal(secondClientFrame?.payload.subarray(2).toString(), "Server disconnected");
  secondClient.destroy();
  secondDaemon.destroy();
  console.log("PASS close handshakes and raw peer departure close frames");

  await testDataRetirement("data-first");
  await testDataRetirement("client-first");
  await testClientRetirement({ code: 1012, keepSibling: false });
  await testClientRetirement({ code: 1013, keepSibling: false });
  await testClientRetirement({ code: 1013, keepSibling: true });
  await testControlRetirement();
}

async function testControlRetirement() {
  const room = "local-control-replacement";
  const old = await rawSocket(room, "server", "");
  const sockets = [old];
  try {
    assert.equal(JSON.parse((await old.nextFrame()).payload.toString()).type, "sync");
    const client = await rawSocket(room, "client", "x");
    sockets.push(client);
    assert.equal(JSON.parse((await old.nextFrame()).payload.toString()).type, "connected");
    const data = await rawSocket(room, "server", "x");
    sockets.push(data);
    const control = await rawSocket(room, "server", "");
    sockets.push(control);
    const sync = await control.nextFrame();
    assert.deepEqual(JSON.parse(sync.payload.toString()).connectionIds, ["x"]);
    const close = await old.nextFrame();
    assert.equal(close?.opcode, 8);
    assert.equal(close.payload.readUInt16BE(), 1008);
    client.send("X");
    await data.expectText("X");
    const other = await rawSocket(room, "client", "y");
    sockets.push(other);
    const event = await control.nextFrame();
    assert.deepEqual(JSON.parse(event.payload.toString()), {
      type: "connected",
      connectionId: "y",
    });
    await old.acknowledge(close);
    client.send("Z");
    await data.expectText("Z");
    console.log("PASS control replacement preserves traffic and new admissions");
  } finally {
    for (const socket of sockets) socket.destroy();
  }
}

async function testClientRetirement({ code, keepSibling }) {
  const room = `local-client-${code}-${keepSibling}`;
  const control = connect(room, "server");
  await control.opened;
  assert.equal(JSON.parse(await control.next()).type, "sync");
  const old = await rawSocket(room, "client", "same");
  const sockets = [old];
  try {
    assert.equal(JSON.parse(await control.next()).type, "connected");
    async function openClient() {
      const client = await rawSocket(room, "client", "same");
      sockets.push(client);
      assert.equal(JSON.parse(await control.next()).type, "connected");
      return client;
    }
    let current;
    if (keepSibling) current = await openClient();
    if (code === 1013) {
      for (let i = 0; i <= 200; i++) old.send(`A${i}`);
    } else {
      const failed = await rawSocket(room, "server", "same");
      sockets.push(failed);
      failed.close(1000, "done");
    }
    // Hold the old acknowledgement across registration and data delivery.
    const close = await old.nextFrame();
    assert.equal(close?.opcode, 8);
    assert.equal(close.payload.readUInt16BE(), code);
    if (!current) {
      assert.equal(JSON.parse(await control.next()).type, "disconnected");
      current = await openClient();
    }
    const data = await rawSocket(room, "server", "same");
    sockets.push(data);
    if (keepSibling) {
      for (let i = 0; i < 200; i++) await data.expectText(`A${i}`);
    }
    current.send("C");
    await data.expectText("C");
    await old.acknowledge(close);
    current.send("D");
    await data.expectText("D");
    data.send("reply");
    await current.expectText("reply");
    console.log(`PASS delayed ${code} acknowledgement, open sibling ${keepSibling}`);
  } finally {
    for (const socket of sockets) socket.destroy();
    control.socket.close();
  }
}

async function testDataRetirement(order) {
  const room = `local-retirement-${order}`;
  const control = connect(room, "server");
  await control.opened;
  assert.equal(JSON.parse(await control.next()).type, "sync");
  let original;
  if (order === "client-first") {
    original = connect(room, "client", "same");
    await original.opened;
    assert.equal(JSON.parse(await control.next()).type, "connected");
  }
  // Hold the close acknowledgement until the reused ID has a new client.
  const old = await rawSocket(room, "server", "same");
  const sockets = [old];
  try {
    if (original) {
      original.socket.close();
      assert.equal(JSON.parse(await control.next()).type, "disconnected");
    }
    const client = await rawSocket(room, "client", "same");
    sockets.push(client);
    assert.equal(JSON.parse(await control.next()).type, "connected");
    client.send("C");
    const close = await old.nextFrame();
    assert.equal(close?.opcode, 8);
    assert.equal(close.payload.readUInt16BE(), 1001);

    const current = await rawSocket(room, "server", "same");
    sockets.push(current);
    await current.expectText("C");
    await old.acknowledge(close);
    client.send("D");
    await current.expectText("D");
    const replacement = connect(room, "server", "same");
    await replacement.opened;
    await current.expectClose(1008);
    replacement.socket.send("reply");
    await client.expectText("reply");
    client.send("E");
    assert.equal(await replacement.next(), "E");
    replacement.socket.close();
    await client.expectClose(1012);
    console.log(`PASS ${order} retirement, replacement and genuine data loss`);
  } finally {
    for (const socket of sockets) socket.destroy();
    control.socket.close();
  }
}

async function rawSocket(serverId, role, connectionId) {
  const key = randomBytes(16).toString("base64");
  const socket = createConnection(port, "127.0.0.1");
  let buffer = Buffer.alloc(0);
  socket.on("connect", () => {
    const query = new URLSearchParams({ serverId, role, v: "2", connectionId });
    socket.write(
      `GET /ws?${query} HTTP/1.1\r\nHost: 127.0.0.1:${port}\r\n` +
        `Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: ${key}\r\n` +
        "Sec-WebSocket-Version: 13\r\n\r\n",
    );
  });
  const frames = [];
  const waits = [];
  let upgraded = false;
  socket.on("data", (chunk) => {
    buffer = Buffer.concat([buffer, chunk]);
    if (!upgraded) {
      const end = buffer.indexOf("\r\n\r\n");
      if (end < 0) return;
      const headers = buffer.subarray(0, end).toString();
      assert.match(headers, /^HTTP\/1\.1 101 /);
      assert.match(
        headers,
        new RegExp(
          `sec-websocket-accept: ${createHash("sha1").update(`${key}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`).digest("base64").replace(/[+/=]/g, "\\$&")}`,
          "i",
        ),
      );
      buffer = buffer.subarray(end + 4);
      upgraded = true;
      waits.shift()?.();
    }
    while (buffer.length >= 2) {
      const length = buffer[1] & 127;
      if (length >= 126 || buffer.length < 2 + length) return;
      const opcode = buffer[0] & 15;
      const payload = buffer.subarray(2, 2 + length);
      buffer = buffer.subarray(2 + length);
      frames.push({ opcode, payload });
    }
  });
  await new Promise((resolve, reject) => {
    waits.push(resolve);
    setTimeout(() => reject(new Error(`raw ${role} upgrade timed out`)), 3000).unref();
  });
  function sendFrame(opcode, payload) {
    assert.ok(payload.length < 126);
    const mask = randomBytes(4);
    const masked = payload.map((byte, index) => byte ^ mask[index % 4]);
    socket.write(
      Buffer.concat([Buffer.from([0x80 | opcode, 0x80 | payload.length]), mask, masked]),
    );
  }
  return {
    send(text) {
      sendFrame(1, Buffer.from(text));
    },
    async expectText(text) {
      const frame = await this.nextFrame();
      assert.equal(frame?.opcode, 1);
      assert.equal(frame.payload.toString(), text);
    },
    async expectClose(code) {
      const frame = await this.nextFrame();
      assert.equal(frame?.opcode, 8);
      assert.equal(frame.payload.readUInt16BE(), code);
      await this.acknowledge(frame);
    },
    async acknowledge(frame) {
      assert.equal(socket.readableEnded, false);
      const ended = once(socket, "end", { signal: AbortSignal.timeout(20000) });
      sendFrame(8, frame.payload);
      await ended;
    },
    close(code, reason) {
      const payload = Buffer.alloc(2 + Buffer.byteLength(reason));
      payload.writeUInt16BE(code);
      payload.write(reason, 2);
      sendFrame(8, payload);
    },
    async nextFrame() {
      const deadline = Date.now() + 3000;
      while (!frames.length && Date.now() < deadline) {
        await new Promise((resolve) => setTimeout(resolve, 10));
      }
      return frames.shift() ?? null;
    },
    destroy() {
      socket.destroy();
    },
  };
}

async function testConcurrentStreams() {
  const connections = Array.from({ length: 6 }, async (_, index) => {
    const id = `stream-${index}`;
    const client = connect("local-concurrent-streams", "client", id);
    await client.opened;
    const daemon = connect("local-concurrent-streams", "server", id);
    await daemon.opened;
    return { client, daemon };
  });
  const streams = await Promise.all(connections);
  const expected =
    Array.from({ length: 250 }, (_, index) => `data: ${index}\n\n`).join("") + "data: [DONE]\n\n";

  await Promise.all(
    streams.map(async ({ client, daemon }) => {
      const received = (async () => {
        let body = "";
        while (!body.endsWith("data: [DONE]\n\n")) body += await client.next();
        return body;
      })();
      for (const chunk of expected.match(/data: .*\n\n/g)) daemon.socket.send(chunk);
      assert.equal(await received, expected, "each response must arrive intact and unmixed");
    }),
  );
  console.log("PASS six concurrent opaque streaming responses arrive intact and unmixed");
  for (const { client, daemon } of streams) {
    client.socket.close();
    daemon.socket.close();
  }
}

// Crossing the daily observation threshold must not cut a live response.
async function testLiveBudget() {
  const client = connect("local-live-budget", "client", "local-one");
  await client.opened;
  const daemon = connect("local-live-budget", "server", "local-one");
  await daemon.opened;
  // Each upgrade costs two requests. The third crosses the limit of four.
  const control = connect("local-live-budget", "server");
  await control.opened;
  assert.deepEqual(JSON.parse(await control.next()).connectionIds, ["local-one"]);
  client.socket.send("must-still-route");
  assert.equal(await daemon.next(), "must-still-route");
  assert.match(await workerWarnings(), /relay daily request observation threshold exceeded/);
  console.log("PASS live message forwarding continues after the observation threshold");
  for (const peer of [daemon, client, control]) peer.socket.close();
}
