// After building packages/client, run node internal/daemon/relay_smoke.mjs <built-byspace>.
// Real SDK and Go endpoints, isolated from user state and restricted to loopback.
import path from "node:path";
import os from "node:os";
import {
  DaemonClient,
  createMemoryDeviceKeyStore,
} from "../../packages/client/dist/daemon-client.js";
import { spawn, execFileSync } from "node:child_process";
import { once } from "node:events";
import { deflateRawSync, inflateRawSync } from "node:zlib";
import { randomBytes } from "node:crypto";
let encoded = 0,
  decoded = 0;
const codec = {
  id: "deflate-raw",
  encode(b) {
    encoded++;
    return deflateRawSync(b);
  },
  decode(b) {
    decoded++;
    return inflateRawSync(b);
  },
};
import fs from "node:fs";
import assert from "node:assert/strict";
import { setTimeout as wait } from "node:timers/promises";
assert(process.argv[2], "specify the BySpace executable");
const home = fs.mkdtempSync(path.join(os.tmpdir(), "byspace-pairing-")),
  env = {
    HOME: home,
    USERPROFILE: home,
    TMPDIR: home,
    TEMP: home,
    TMP: home,
    PATH: home,
  },
  bin = path.resolve(process.argv[2]);
const cli = (...args) =>
  JSON.parse(
    execFileSync(bin, ["--json", "--home", home + "/data", ...args], {
      cwd: home,
      env,
      timeout: 30000,
    }),
  );
const invite = () => cli("access", "invite", "--add-device", "owner").token;
const relays = [],
  clients = [];
async function relay(addr = "127.0.0.1:0") {
  const r = spawn(bin, ["relay", "--listen", addr], { env, cwd: home });
  relays.push(r);
  const [data] = await once(r.stdout, "data");
  return String(data).trim().split("//")[1];
}
const connect = async (opts) => {
  const c = new DaemonClient({
    clientId: "loopback-test-" + clients.length,
    deviceKeyStore: createMemoryDeviceKeyStore(),
    reconnect: { enabled: false },
    connectTimeoutMs: 4000,
    ...opts,
  });
  clients.push(c);
  await c.connect();
  return c;
};
const until = async (fn) => {
  for (let i = 0; i < 80; i++) {
    if (await fn()) return;
    await wait(100);
  }
  throw Error("status timeout");
};
try {
  cli("daemon", "config", "set", "daemon.listen", "127.0.0.1:0");
  const addr = cli("start").listen;
  const first = await relay(),
    second = await relay();
  globalThis.WebSocket = class extends WebSocket {
    constructor(u, ...a) {
      assert.ok([addr, first, second].includes(new URL(u).host));
      super(u, ...a);
    }
  };
  const owner = await connect({
    url: "ws://" + addr + "/ws",
    invite: invite(),
  });
  const status = async () => (await owner.getDaemonStatus()).relay;
  const set = async (opt) => owner.setRelayConfig(opt);
  assert.equal((await status()).state, "off");
  assert.equal(
    (await set({ enabled: true, endpoint: first })).relay.state,
    "connecting",
  );
  await until(async () => (await status()).state === "connected");
  console.log("control connected");
  const getOffer = async () =>
    JSON.parse(
      Buffer.from(
        (await owner.getDaemonPairingOffer()).url.split("#offer=")[1],
        "base64url",
      ),
    );
  const offer = await getOffer();
  assert.equal(offer.relay.endpoint, first);
  const opts = (o) => ({
    url:
      "ws://" + o.relay.endpoint + "/ws?role=client&v=2&serverId=" + o.serverId,
    e2ee: {
      enabled: true,
      daemonPublicKeyB64: o.daemonPublicKeyB64,
      minimumMode: o.minimumSecurityMode,
    },
    clientType: "mobile",
  });
  await assert.rejects(
    connect(opts(offer)),
    /auth|sign.in|permission|invitation/i,
  );
  console.log("offer alone refused");
  const token = invite(),
    keys = createMemoryDeviceKeyStore();
  await assert.rejects(
    connect({
      ...opts({
        ...offer,
        daemonPublicKeyB64: randomBytes(32).toString("base64"),
      }),
      invite: token,
    }),
  );
  console.log("mismatched daemon key refused without redeeming token");
  const phone = await connect({
    ...opts(offer),
    frameCodecs: [codec],
    capabilities: { frame_codecs: ["deflate-raw"], binary_chunking_v1: true },
    invite: token,
    deviceKeyStore: keys,
  });
  assert.equal((await phone.getDaemonStatus()).serverId, offer.serverId);
  console.log("phone authorized and target verified");
  assert.equal(
    (await phone.getDaemonStatus()).relay.disconnectsCurrentConnection,
    true,
  );
  // An unfinished handshake must not stall an authorized connection.
  const waiting = new WebSocket(opts(offer).url);
  await new Promise((ok, bad) => {
    waiting.onopen = ok;
    waiting.onerror = bad;
  });
  const order = [];
  await Promise.all(
    [randomBytes(110000).toString("hex"), "A".repeat(5000), "third"].map(
      async (requestId, i) => {
        await phone.ping({ requestId, timeoutMs: 10000 });
        order.push(i);
      },
    ),
  );
  waiting.close();
  assert.deepEqual(order, [0, 1, 2]);
  console.log("unfinished handshake isolated");
  assert.ok(encoded > 0 && decoded > 0, "deflate-raw not negotiated");
  console.log(
    "ordered ping replies, client encoded",
    encoded,
    "decoded",
    decoded,
  );
  assert.equal((await set({ endpoint: second })).confirmationRequired, true);
  assert.equal((await status()).endpoint, first);
  const switched = await phone.setRelayConfig({
    endpoint: second,
    confirmed: true,
  });
  assert.equal(switched.disconnectedSessionCount, 1);
  assert.equal(switched.relay.endpoint, second);
  await until(async () => (await status()).state === "connected");
  console.log(
    "cancel preserved status; confirmed switch acknowledged before close",
  );
  const moved = await getOffer();
  assert.equal(moved.relay.endpoint, second);
  await assert.rejects(
    connect({ ...opts(offer), deviceKeyStore: keys, connectTimeoutMs: 1400 }),
  );
  await assert.rejects(connect({ ...opts(moved), invite: token }));
  console.log("old route inaccessible; spent invitation rejected");
  const resumed = await connect({
    ...opts(moved),
    deviceKeyStore: keys,
    reconnect: { enabled: true, baseDelayMs: 200, maxDelayMs: 500 },
  });
  assert.equal((await resumed.getDaemonStatus()).serverId, offer.serverId);
  console.log("new relay recovers original device");
  relays[1].kill();
  await until(async () => (await status()).state !== "connected");
  assert.equal(await relay(second), second);
  await until(async () => (await status()).connectedClientCount === 1);
  assert.equal((await resumed.getDaemonStatus()).serverId, offer.serverId);
  console.log("relay restarted; automatic SDK reconnect restored same device");
  const disabled = await resumed.setRelayConfig({
    enabled: false,
    confirmed: true,
  });
  assert.equal(disabled.disconnectedSessionCount, 1);
  assert.equal((await status()).state, "off");
  console.log("turn-off acknowledgement received on former route");
} finally {
  await Promise.allSettled(clients.map((c) => c.close()));
  relays.forEach((r) => {
    if (r.exitCode === null && r.signalCode === null) r.kill();
  });
  cli("stop");
  fs.rmSync(home, { recursive: true, force: true });
}
