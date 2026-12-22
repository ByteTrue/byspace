import {
  generateDeviceKeypair,
  parseDeviceKeypairJson,
  serializeDeviceKeypairJson,
  type DeviceKeypair,
  type DeviceKeyStore,
} from "@/daemon/device-auth";

export const DEVICE_KEYPAIR_STORAGE_KEY = "@byspace:device-keypair-v1";

export interface DeviceKeyStorage {
  getItem(key: string): Promise<string | null>;
  setItem(key: string, value: string): Promise<void>;
  removeItem(key: string): Promise<void>;
}

export interface AppDeviceKeyStoreDeps {
  storage: DeviceKeyStorage;
  storageKey?: string;
}

export interface AppDeviceKeyStore extends DeviceKeyStore {
  /** This device's public key if it already has a keypair. Reading never creates one. */
  peekPublicKeyB64(): Promise<string | null>;
}

export function createAppDeviceKeyStore(deps: AppDeviceKeyStoreDeps): AppDeviceKeyStore {
  const storageKey = deps.storageKey ?? DEVICE_KEYPAIR_STORAGE_KEY;
  let cached: DeviceKeypair | null = null;
  let inFlight: Promise<DeviceKeypair> | null = null;

  return {
    async peekPublicKeyB64(): Promise<string | null> {
      if (cached) {
        return cached.publicKeyB64;
      }
      try {
        const raw = await deps.storage.getItem(storageKey);
        return raw === null ? null : (parseDeviceKeypairJson(raw)?.publicKeyB64 ?? null);
      } catch {
        return null;
      }
    },
    async getOrCreateKeypair(): Promise<DeviceKeypair> {
      if (cached) {
        return cached;
      }
      if (inFlight) {
        return inFlight;
      }

      inFlight = (async () => {
        let raw: string | null = null;
        try {
          raw = await deps.storage.getItem(storageKey);
        } catch {
          raw = null;
        }
        if (raw !== null) {
          const parsed = parseDeviceKeypairJson(raw);
          if (parsed) {
            cached = parsed;
            return parsed;
          }
          await deps.storage.removeItem(storageKey).catch(() => undefined);
        }

        const created = generateDeviceKeypair();
        await deps.storage.setItem(storageKey, serializeDeviceKeypairJson(created));
        cached = created;
        return created;
      })();

      try {
        return await inFlight;
      } finally {
        inFlight = null;
      }
    },
  };
}

const memoryStorage = new Map<string, string>();
const fallbackStorage: DeviceKeyStorage = {
  async getItem(key) {
    return memoryStorage.get(key) ?? null;
  },
  async setItem(key, value) {
    memoryStorage.set(key, value);
  },
  async removeItem(key) {
    memoryStorage.delete(key);
  },
};

function browserStorage(): DeviceKeyStorage {
  const localStorage = (() => {
    try {
      if (typeof globalThis !== "undefined" && "localStorage" in globalThis) {
        return globalThis.localStorage;
      }
    } catch {
      return undefined;
    }
    return undefined;
  })();
  if (!localStorage) {
    return fallbackStorage;
  }
  return {
    async getItem(key) {
      return localStorage.getItem(key);
    },
    async setItem(key, value) {
      localStorage.setItem(key, value);
    },
    async removeItem(key) {
      localStorage.removeItem(key);
    },
  };
}

let defaultDeviceKeyStore: AppDeviceKeyStore | null = null;

export function getAppDeviceKeyStore(): AppDeviceKeyStore {
  defaultDeviceKeyStore ??= createAppDeviceKeyStore({ storage: browserStorage() });
  return defaultDeviceKeyStore;
}
