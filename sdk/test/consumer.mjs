import assert from "node:assert/strict";
import { getActiveResourcesInfo } from "node:process";
import { inspect } from "node:util";
import { createBySpaceClient } from "@bytetrue/sdk";

const sockets = [];
const requests = [];
const serverId = "sdk-fixture";
const syntheticPassword = "sdk-fixture-password-marker";
const daemonStatus = {
  serverId,
  version: "0.38.1",
  pid: 42,
  nodePath: "",
  listen: null,
  relayEndpoints: [],
  providers: [],
};

class PeerSocket extends EventTarget {
  readyState = 0;
  binaryType = "blob";

  constructor(url) {
    super();
    assert.equal(url, "ws://fixture.invalid/ws");
    sockets.push(this);
    queueMicrotask(() => {
      if (this.readyState !== 0) return;
      this.readyState = 1;
      this.dispatchEvent(new Event("open"));
    });
  }

  receive(frame) {
    queueMicrotask(() => {
      this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(frame) }));
    });
  }

  send(data) {
    const frame = JSON.parse(data);
    if (frame.type === "hello") {
      assert.equal(frame.protocolVersion, 1);
      assert.ok(frame.clientId);
      if (frame.auth) {
        assert.deepEqual(frame.auth, { kind: "password", password: syntheticPassword });
        this.receive({
          type: "hello.rejected",
          reason: "incorrect_password",
          message: syntheticPassword,
          accepts: [syntheticPassword],
          action: { type: "open_url", url: `https://fixture.invalid/${syntheticPassword}` },
        });
        queueMicrotask(() => this.drop(4401, syntheticPassword));
        return;
      }
      this.receive({
        type: "session",
        message: {
          type: "status",
          payload: { status: "server_info", ...daemonStatus, hostname: null },
        },
      });
      return;
    }

    assert.equal(frame.type, "session");
    const request = frame.message;
    if (request.type === "daemon.config.get.request") {
      this.receive({
        type: "session",
        message: {
          type: "status",
          payload: {
            status: "error",
            error: "Permission denied for daemon.config.get.request",
            requestId: request.requestId,
          },
        },
      });
      return;
    }
    assert.equal(request.type, "daemon.get_status.request");
    requests.push(request);
    if (["interrupted", "pending-close"].includes(request.requestId)) return;
    this.receive({
      type: "session",
      message: {
        type: "daemon.get_status.response",
        payload: { ...daemonStatus, requestId: request.requestId },
      },
    });
  }

  close() {
    this.drop(1000, "");
  }

  drop(code, reason) {
    this.readyState = 3;
    this.dispatchEvent(Object.assign(new Event("close"), { code, reason }));
  }
}

globalThis.WebSocket = PeerSocket;
const client = createBySpaceClient({ url: "ws://fixture.invalid/ws" });
try {
  await client.connect();
  await assert.rejects(
    client.agent.create({
      provider: "pi",
      cwd: "/fixture",
      workspaceId: "ws",
      toolPolicy: { execution: "none" },
    }),
    /Host.*tool policy/i,
  );
  const result = await client.getDaemonStatus({ requestId: "first" });
  assert.deepEqual(result, {
    serverId,
    version: daemonStatus.version,
    pid: daemonStatus.pid,
    requestId: "first",
  });
  await assert.rejects(client.config.get(), { code: "REQUEST_REFUSED" });
  assert.deepEqual(requests, [
    { type: "daemon.get_status.request", includeProviders: false, requestId: "first" },
  ]);
} finally {
  await client.close();
}
assert.equal(sockets.length, 1);
assert.equal(sockets[0].readyState, 3);
console.log("Installed SDK connected, returned typed daemon status, and closed");

const refused = createBySpaceClient({
  url: "ws://fixture.invalid/ws",
  password: syntheticPassword,
});
try {
  await assert.rejects(refused.connect(), (error) => {
    assert.equal(inspect(error).includes(syntheticPassword), false);
    assert.equal(error.code, "HELLO_REJECTED");
    assert.equal(error.reason, "incorrect_password");
    return true;
  });
} finally {
  await refused.close();
}
assert.equal(sockets.length, 2);
console.log("Installed SDK rejected hello with a structured, redacted error");

const recovering = createBySpaceClient({ url: "ws://fixture.invalid/ws" });
const statuses = [];
const releasedStatuses = [];
const reconnected = Promise.withResolvers();
const stop = recovering.subscribeConnectionStatus((status) => {
  statuses.push(status);
  if (status === "connected" && statuses.includes("disconnected")) reconnected.resolve();
});
try {
  await recovering.connect();
  const stopEarly = recovering.subscribeConnectionStatus((status) => releasedStatuses.push(status));
  await Promise.resolve();
  stopEarly();

  const interrupted = assert.rejects(
    recovering.getDaemonStatus({ requestId: "interrupted", timeout: 60_000 }),
    { code: "DAEMON_STATUS_FAILED" },
  );
  assert.equal(requests.at(-1).requestId, "interrupted");
  sockets.at(-1).drop(1006, "");
  await interrupted;
  await reconnected.promise;
  assert.deepEqual(await recovering.getDaemonStatus({ requestId: "after-reconnect" }), {
    requestId: "after-reconnect",
    serverId,
    version: daemonStatus.version,
    pid: daemonStatus.pid,
  });
  assert.deepEqual(statuses, [
    "idle",
    "connecting",
    "connected",
    "disconnected",
    "connecting",
    "connected",
  ]);
  assert.deepEqual(releasedStatuses, ["connected"]);
  assert.deepEqual(
    requests.map(({ requestId }) => requestId),
    ["first", "interrupted", "after-reconnect"],
  );

  const pending = assert.rejects(
    recovering.getDaemonStatus({ requestId: "pending-close", timeout: 60_000 }),
    { code: "DAEMON_STATUS_FAILED" },
  );
  await recovering.close();
  await pending;
  assert.equal(sockets.at(-1).readyState, 3);
  assert.equal(statuses.at(-1), "connected");
} finally {
  stop();
  await recovering.close();
}

const dialing = createBySpaceClient({ url: "ws://fixture.invalid/ws" });
const cancelled = assert.rejects(dialing.connect(), { code: "CONNECTION_FAILED" });
await dialing.close();
await cancelled;
assert.equal(sockets.length, 5);
assert.equal(sockets.at(-1).readyState, 3);
assert.equal(getActiveResourcesInfo().includes("Timeout"), false);
console.log(
  "Installed SDK recovered once, disposed subscriptions, settled pending work, and exited without timers",
);
