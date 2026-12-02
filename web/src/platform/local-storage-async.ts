// localStorage behind the promise API the app's stores and caches persist through. It is what
// React Native's AsyncStorage was on the web, which they were written against.
// Gracefully no-ops outside a browser (Node / Vitest without --localstorage-file) without retaining
// module-global state across unrelated tests.
function browserStorage(): Storage | null {
  try {
    return typeof window !== "undefined" && window.localStorage ? window.localStorage : null;
  } catch {
    return null;
  }
}

const localStorageAsync = {
  getItem: async (key: string): Promise<string | null> => {
    return browserStorage()?.getItem(key) ?? null;
  },
  setItem: async (key: string, value: string): Promise<void> => {
    browserStorage()?.setItem(key, value);
  },
  removeItem: async (key: string): Promise<void> => {
    browserStorage()?.removeItem(key);
  },
  getAllKeys: async (): Promise<string[]> => {
    const storage = browserStorage();
    return storage ? Object.keys(storage) : [];
  },
  multiGet: async (keys: readonly string[]): Promise<Array<[string, string | null]>> => {
    const storage = browserStorage();
    return keys.map((key) => [key, storage?.getItem(key) ?? null]);
  },
  multiRemove: async (keys: readonly string[]): Promise<void> => {
    const storage = browserStorage();
    if (!storage) return;
    for (const key of keys) {
      storage.removeItem(key);
    }
  },
};

export default localStorageAsync;
