import localStorageAsync from "@/platform/local-storage-async";
import { z } from "zod";
import { readValidatedString } from "@/storage/validated-storage";

const CONNECTION_ID_STORAGE_KEY = "@byspace:client-id-v1";

export interface ConnectionIdStorage {
  getItem(key: string): Promise<string | null>;
  setItem(key: string, value: string): Promise<void>;
  removeItem(key: string): Promise<void>;
}

export interface ConnectionIdResolver {
  getOrCreate(): Promise<string>;
}

const ConnectionIdSchema = z.string().trim().min(1);

export function createConnectionIdResolver(deps: {
  storage: ConnectionIdStorage;
  generateUuid: () => string;
  storageKey?: string;
}): ConnectionIdResolver {
  const storageKey = deps.storageKey ?? CONNECTION_ID_STORAGE_KEY;
  let cached: string | null = null;
  let inFlight: Promise<string> | null = null;

  return {
    async getOrCreate(): Promise<string> {
      if (cached) {
        return cached;
      }
      if (inFlight) {
        return inFlight;
      }

      inFlight = (async () => {
        const existing = await readValidatedString(deps.storage, storageKey, ConnectionIdSchema);
        if (existing) {
          cached = existing;
          return existing;
        }

        const next = `cid_${deps.generateUuid()}`;
        await deps.storage.setItem(storageKey, next);
        cached = next;
        return next;
      })();

      try {
        return await inFlight;
      } finally {
        inFlight = null;
      }
    },
  };
}

function generateUuidFromGlobalCrypto(): string {
  const cryptoObj = globalThis.crypto;
  if (cryptoObj && typeof cryptoObj.randomUUID === "function") {
    return cryptoObj.randomUUID().replace(/-/g, "");
  }
  return `${Date.now().toString(36)}${Math.random().toString(36).slice(2)}`;
}

const defaultResolver = createConnectionIdResolver({
  storage: localStorageAsync,
  generateUuid: generateUuidFromGlobalCrypto,
});

export async function getOrCreateConnectionId(): Promise<string> {
  return defaultResolver.getOrCreate();
}
