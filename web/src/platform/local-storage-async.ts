// localStorage behind the promise API the app's stores and caches persist through. It is what
// React Native's AsyncStorage was on the web, which they were written against.
function browserStorage(): Storage | null {
  try {
    return typeof window !== "undefined" && window.localStorage ? window.localStorage : null;
  } catch {
    return null;
  }
}

export function createLocalStorageAsync(resolveStorage: () => Storage | null) {
  return {
    getItem: async (key: string): Promise<string | null> => resolveStorage()?.getItem(key) ?? null,
    setItem: async (key: string, value: string): Promise<void> => {
      resolveStorage()?.setItem(key, value);
    },
    removeItem: async (key: string): Promise<void> => {
      resolveStorage()?.removeItem(key);
    },
    getAllKeys: async (): Promise<string[]> => {
      const storage = resolveStorage();
      if (!storage) return [];
      const keys: string[] = [];
      for (let index = 0; index < storage.length; index += 1) {
        const key = storage.key(index);
        if (key !== null) keys.push(key);
      }
      return keys;
    },
    multiGet: async (keys: readonly string[]): Promise<Array<[string, string | null]>> => {
      const storage = resolveStorage();
      return keys.map((key) => [key, storage?.getItem(key) ?? null]);
    },
    multiRemove: async (keys: readonly string[]): Promise<void> => {
      const storage = resolveStorage();
      if (!storage) return;
      for (const key of keys) storage.removeItem(key);
    },
  };
}

const localStorageAsync = createLocalStorageAsync(browserStorage);

export default localStorageAsync;
