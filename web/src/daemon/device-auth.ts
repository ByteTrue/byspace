import { fromByteArray, toByteArray } from "base64-js";
import nacl from "tweetnacl";
import { buildDeviceAuthTranscript } from "@/protocol/device-auth-transcript";

export {
  buildDeviceAuthTranscript,
  DEVICE_AUTH_TRANSCRIPT_PREFIX,
} from "@/protocol/device-auth-transcript";

export const ED25519_PRIVATE_KEY_BYTES = 32;

export interface DeviceKeypair {
  readonly alg: "ed25519";
  readonly publicKeyB64: string;
  readonly privateKeyBytes: Uint8Array;
}

export interface DeviceKeyStore {
  getOrCreateKeypair(): Promise<DeviceKeypair>;
}

export function encodeBytesToBase64(bytes: Uint8Array): string {
  return fromByteArray(bytes);
}

/**
 * Decodes standard canonical Base64 to an exact byte length. Rejects whitespace, non-canonical
 * padding/bits, and wrong lengths.
 */
export function decodeBase64ToExactBytes(b64: string, expectedLength: number): Uint8Array | null {
  if (typeof b64 !== "string" || b64.length === 0 || b64.length % 4 !== 0) {
    return null;
  }
  if (!/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(b64)) {
    return null;
  }
  let bytes: Uint8Array;
  try {
    bytes = toByteArray(b64);
  } catch {
    return null;
  }
  if (bytes.length !== expectedLength) {
    return null;
  }
  if (encodeBytesToBase64(bytes) !== b64) {
    return null;
  }
  return bytes;
}

export function deriveEd25519PublicKeyB64(privateKeyBytes: Uint8Array): string {
  if (privateKeyBytes.byteLength !== ED25519_PRIVATE_KEY_BYTES) {
    throw new Error(`Expected ${ED25519_PRIVATE_KEY_BYTES}-byte Ed25519 private key`);
  }
  const keypair = nacl.sign.keyPair.fromSeed(privateKeyBytes);
  return encodeBytesToBase64(keypair.publicKey);
}

export function generateDeviceKeypair(): DeviceKeypair {
  const keypair = nacl.sign.keyPair();
  const privateKeyBytes = keypair.secretKey.slice(0, ED25519_PRIVATE_KEY_BYTES);
  return {
    alg: "ed25519",
    publicKeyB64: encodeBytesToBase64(keypair.publicKey),
    privateKeyBytes,
  };
}

interface StoredDeviceKeypair {
  v: 1;
  alg: "ed25519";
  publicKeyB64: string;
  privateKeyB64: string;
}

function isStoredDeviceKeypair(value: unknown): value is StoredDeviceKeypair {
  if (typeof value !== "object" || value === null) {
    return false;
  }
  const record = value as Record<string, unknown>;
  return (
    record.v === 1 &&
    record.alg === "ed25519" &&
    typeof record.publicKeyB64 === "string" &&
    record.publicKeyB64.length > 0 &&
    typeof record.privateKeyB64 === "string" &&
    record.privateKeyB64.length > 0
  );
}

export function serializeDeviceKeypairJson(keypair: DeviceKeypair): string {
  return `${JSON.stringify(
    {
      v: 1,
      alg: keypair.alg,
      publicKeyB64: keypair.publicKeyB64,
      privateKeyB64: encodeBytesToBase64(keypair.privateKeyBytes),
    },
    null,
    2,
  )}\n`;
}

export function parseDeviceKeypairJson(raw: string): DeviceKeypair | null {
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!isStoredDeviceKeypair(parsed)) {
      return null;
    }
    const privateKeyBytes = decodeBase64ToExactBytes(
      parsed.privateKeyB64,
      ED25519_PRIVATE_KEY_BYTES,
    );
    if (!privateKeyBytes) {
      return null;
    }
    const derivedPublicKeyB64 = deriveEd25519PublicKeyB64(privateKeyBytes);
    if (derivedPublicKeyB64 !== parsed.publicKeyB64) {
      return null;
    }
    return {
      alg: "ed25519",
      publicKeyB64: parsed.publicKeyB64,
      privateKeyBytes,
    };
  } catch {
    return null;
  }
}

export function createMemoryDeviceKeyStore(initial?: DeviceKeypair): DeviceKeyStore {
  let cached: DeviceKeypair | null = initial
    ? {
        alg: initial.alg,
        publicKeyB64: initial.publicKeyB64,
        privateKeyBytes: new Uint8Array(initial.privateKeyBytes),
      }
    : null;
  return {
    async getOrCreateKeypair(): Promise<DeviceKeypair> {
      cached ??= generateDeviceKeypair();
      return cached;
    },
  };
}

export function signDeviceAuthChallenge(input: {
  privateKeyBytes: Uint8Array;
  serverId: string;
  daemonPublicKeyB64: string;
  nonce: string;
}): string {
  const transcript = buildDeviceAuthTranscript({
    serverId: input.serverId,
    daemonPublicKeyB64: input.daemonPublicKeyB64,
    nonce: input.nonce,
  });
  if (input.privateKeyBytes.byteLength !== ED25519_PRIVATE_KEY_BYTES) {
    throw new Error(`Expected ${ED25519_PRIVATE_KEY_BYTES}-byte Ed25519 private key`);
  }
  const keypair = nacl.sign.keyPair.fromSeed(input.privateKeyBytes);
  const signature = nacl.sign.detached(transcript, keypair.secretKey);
  return encodeBytesToBase64(signature);
}
