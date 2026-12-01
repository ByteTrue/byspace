// localStorage behind the promise API the app's stores and caches persist through. It is what
// React Native's AsyncStorage was on the web, which they were written against.
// Falls back to an in-memory map outside a browser (Node / Vitest without --localstorage-file)
// so store modules never touch raw DOM globals when imported non-interactively.
const fallbackMemoryStorage = new Map<string, string>();

function browserStorage(): Storage | null {
  try {
    return typeof window !== "undefined" && window.localStorage ? window.localStorage : null;
  } catch {
    return null;
  }
}

const localStorageAsync = {
  getItem: async (key: string): Promise<string | null> => {
    const storage = browserStorage();
    return storage ? storage.getItem(key) : (fallbackMemoryStorage.get(key) ?? null);
  },
  setItem: async (key: string, value: string): Promise<void> => {
    const storage = browserStorage();
    if (storage) {
      storage.setItem(key, value);
    } else {
      fallbackMemoryStorage.set(key, value);
    }
  },
  removeItem: async (key: string): Promise<void> => {
    const storage = browserStorage();
    if (storage) {
      storage.removeItem(key);
    } else {
      fallbackMemoryStorage.delete(key);
    }
  },
  getAllKeys: async (): Promise<string[]> => {
    const storage = browserStorage();
    return storage ? Object.keys(storage) : Array.from(fallbackMemoryStorage.keys());
  },
  multiGet: async (keys: readonly string[]): Promise<Array<[string, string | null]>> => {
    const storage = browserStorage();
    return keys.map((key) => [
      key,
      storage ? storage.getItem(key) : (fallbackMemoryStorage.get(key) ?? null),
    ]);
  },
  multiRemove: async (keys: readonly string[]): Promise<void> => {
    const storage = browserStorage();
    for (const key of keys) {
      if (storage) {
        storage.removeItem(key);
      } else {
        fallbackMemoryStorage.delete(key);
      }
    }
  },
};

export default localStorageAsync;
