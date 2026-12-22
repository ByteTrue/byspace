import { afterEach, expect, test, vi } from "vitest";
import nacl from "tweetnacl";
import { toByteArray } from "base64-js";
import {
  buildDeviceAuthTranscript,
  createMemoryDeviceKeyStore,
  decodeBase64ToExactBytes,
  deriveEd25519PublicKeyB64,
  encodeBytesToBase64,
  generateDeviceKeypair,
  parseDeviceKeypairJson,
  serializeDeviceKeypairJson,
  signDeviceAuthChallenge,
} from "./device-auth";
import { DaemonConnection, type DaemonTransport } from "./daemon-connection";
import {
  DEVICE_KEYPAIR_STORAGE_KEY,
  createAppDeviceKeyStore,
  type DeviceKeyStorage,
} from "@/devices/device-key-store";

const connections: DaemonConnection[] = [];
afterEach(async () => {
  while (connections.length > 0) {
    await connections.pop()?.close();
  }
});

test("device auth transcript is NUL-delimited and matches the daemon format", () => {
  const transcript = buildDeviceAuthTranscript({
    serverId: "srv_1",
    daemonPublicKeyB64: "daemon-key",
    nonce: "nonce_1",
  });
  expect(new TextDecoder().decode(transcript)).toBe(
    "byspace-device-auth/1\0srv_1\0daemon-key\0nonce_1",
  );
});

test("device keypair generation, storage JSON and signing verify with the public key", () => {
  const keypair = generateDeviceKeypair();
  expect(keypair.alg).toBe("ed25519");
  expect(keypair.privateKeyBytes.byteLength).toBe(32);
  const publicKey = toByteArray(keypair.publicKeyB64);
  expect(publicKey.byteLength).toBe(32);
  expect(deriveEd25519PublicKeyB64(keypair.privateKeyBytes)).toBe(keypair.publicKeyB64);

  const stored = serializeDeviceKeypairJson(keypair);
  const parsed = parseDeviceKeypairJson(stored);
  expect(parsed?.publicKeyB64).toBe(keypair.publicKeyB64);
  expect(parsed?.privateKeyBytes).toEqual(keypair.privateKeyBytes);

  expect(parseDeviceKeypairJson("{")).toBeNull();
  expect(parseDeviceKeypairJson(stored.replace(keypair.publicKeyB64, "AAAA"))).toBeNull();

  const signatureB64 = signDeviceAuthChallenge({
    privateKeyBytes: keypair.privateKeyBytes,
    serverId: "srv_1",
    daemonPublicKeyB64: "daemon-key",
    nonce: "nonce_1",
  });
  const signature = decodeBase64ToExactBytes(signatureB64, 64);
  expect(signature).not.toBeNull();
  const transcript = buildDeviceAuthTranscript({
    serverId: "srv_1",
    daemonPublicKeyB64: "daemon-key",
    nonce: "nonce_1",
  });
  expect(nacl.sign.detached.verify(transcript, signature!, publicKey)).toBe(true);
  expect(
    nacl.sign.detached.verify(
      buildDeviceAuthTranscript({
        serverId: "srv_1",
        daemonPublicKeyB64: "daemon-key",
        nonce: "nonce_2",
      }),
      signature!,
      publicKey,
    ),
  ).toBe(false);

  expect(decodeBase64ToExactBytes(`${keypair.publicKeyB64}\n`, 32)).toBeNull();
  expect(encodeBytesToBase64(publicKey)).toBe(keypair.publicKeyB64);
});

test("the app device key store persists, dedupes concurrent reads, and replaces corrupt data", async () => {
  const values = new Map<string, string>();
  const storage: DeviceKeyStorage = {
    getItem: async (key) => values.get(key) ?? null,
    setItem: async (key, value) => {
      values.set(key, value);
    },
    removeItem: async (key) => {
      values.delete(key);
    },
  };
  const first = createAppDeviceKeyStore({ storage });
  const created = await Promise.all([
    first.getOrCreateKeypair(),
    first.getOrCreateKeypair(),
    first.getOrCreateKeypair(),
  ]);
  expect(new Set(created.map((item) => item.publicKeyB64)).size).toBe(1);
  expect(await first.peekPublicKeyB64()).toBe(created[0]!.publicKeyB64);
  expect(values.has(DEVICE_KEYPAIR_STORAGE_KEY)).toBe(true);

  const reloaded = createAppDeviceKeyStore({ storage });
  const again = await reloaded.getOrCreateKeypair();
  expect(again.publicKeyB64).toBe(created[0]!.publicKeyB64);

  values.set(DEVICE_KEYPAIR_STORAGE_KEY, "not json");
  const recovered = createAppDeviceKeyStore({ storage });
  expect(await recovered.peekPublicKeyB64()).toBeNull();
  const fresh = await recovered.getOrCreateKeypair();
  expect(fresh.publicKeyB64).not.toBe(created[0]!.publicKeyB64);
});

function createCaptureTransport() {
  const sent: string[] = [];
  let onMessage: (data: unknown, isBinary?: boolean) => void = () => {};
  let onOpen: () => void = () => {};
  const transport: DaemonTransport = {
    send: (data) => {
      if (typeof data === "string") sent.push(data);
    },
    close: () => {},
    onMessage: (handler) => {
      onMessage = (data, isBinary) => handler(data, isBinary ?? false);
      return () => {};
    },
    onOpen: (handler) => {
      onOpen = handler;
      return () => {};
    },
    onClose: () => () => {},
    onError: () => () => {},
  };
  return {
    transport,
    sent,
    open: () => onOpen(),
    message: (value: unknown) => onMessage(JSON.stringify(value), false),
  };
}

function serverInfo() {
  return {
    type: "session",
    message: {
      type: "status",
      payload: {
        status: "server_info",
        serverId: "srv_1",
        hostname: null,
        version: null,
      },
    },
  };
}

test("daemon connection completes hello.challenge and hello.proof before admission", async () => {
  const capture = createCaptureTransport();
  const keyStore = createMemoryDeviceKeyStore();
  const keypair = await keyStore.getOrCreateKeypair();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "device_auth_test",
    serverId: "srv_1",
    deviceKeyStore: keyStore,
    reconnect: { enabled: false },
    transportFactory: () => capture.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  capture.open();
  await vi.waitFor(() => expect(capture.sent).toHaveLength(1));
  const hello = JSON.parse(capture.sent[0]!) as Record<string, unknown>;
  expect(hello).toMatchObject({
    type: "hello",
    clientId: "device_auth_test",
    device: { alg: "ed25519", publicKeyB64: keypair.publicKeyB64 },
    capabilities: { deviceAuth: true },
  });

  capture.message({
    type: "hello.challenge",
    nonce: "nonce_abc",
    daemonPublicKeyB64: "daemon_pub",
    serverId: "srv_1",
  });
  await vi.waitFor(() => expect(capture.sent).toHaveLength(2));
  const proof = JSON.parse(capture.sent[1]!) as Record<string, unknown>;
  expect(proof).toMatchObject({ type: "hello.proof", alg: "ed25519" });
  const signature = decodeBase64ToExactBytes(String(proof.signatureB64), 64);
  expect(signature).not.toBeNull();
  expect(
    nacl.sign.detached.verify(
      buildDeviceAuthTranscript({
        serverId: "srv_1",
        daemonPublicKeyB64: "daemon_pub",
        nonce: "nonce_abc",
      }),
      signature!,
      toByteArray(keypair.publicKeyB64),
    ),
  ).toBe(true);

  capture.message(serverInfo());
  await connectPromise;
});

test("daemon connection refuses a challenge that does not match the pinned host identity", async () => {
  const capture = createCaptureTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "device_auth_pin_test",
    serverId: "srv_1",
    pinnedDaemonPublicKeyB64: "expected_daemon",
    deviceKeyStore: createMemoryDeviceKeyStore(),
    reconnect: { enabled: false },
    transportFactory: () => capture.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  capture.open();
  await vi.waitFor(() => expect(capture.sent).toHaveLength(1));
  capture.message({
    type: "hello.challenge",
    nonce: "nonce_abc",
    daemonPublicKeyB64: "other_daemon",
    serverId: "srv_1",
  });
  await expect(connectPromise).rejects.toThrow("Daemon public key mismatch");
  // No proof is signed for a mismatched daemon identity.
  expect(capture.sent.some((frame) => frame.includes("hello.proof"))).toBe(false);
});

test("daemon connection refuses a proof challenge with a mismatched serverId", async () => {
  const capture = createCaptureTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "device_auth_server_test",
    serverId: "srv_expected",
    deviceKeyStore: createMemoryDeviceKeyStore(),
    reconnect: { enabled: false },
    transportFactory: () => capture.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  capture.open();
  await vi.waitFor(() => expect(capture.sent).toHaveLength(1));
  capture.message({
    type: "hello.challenge",
    nonce: "nonce_abc",
    daemonPublicKeyB64: "daemon_pub",
    serverId: "srv_other",
  });
  await expect(connectPromise).rejects.toThrow("Daemon serverId mismatch");
});

test("challenge frames are ignored when the client did not send a device key", async () => {
  const capture = createCaptureTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "device_auth_absent_test",
    reconnect: { enabled: false },
    transportFactory: () => capture.transport,
  });
  connections.push(connection);
  const connectPromise = connection.connect();
  capture.open();
  await vi.waitFor(() => expect(capture.sent).toHaveLength(1));
  expect((JSON.parse(capture.sent[0]!) as Record<string, unknown>).device).toBeUndefined();
  capture.message({
    type: "hello.challenge",
    nonce: "nonce_abc",
    daemonPublicKeyB64: "daemon_pub",
    serverId: "srv_1",
  });
  capture.message(serverInfo());
  await connectPromise;
  expect(capture.sent).toHaveLength(1);
});
