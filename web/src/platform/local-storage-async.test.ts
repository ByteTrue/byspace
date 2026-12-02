import { describe, expect, test } from "vitest";
import localStorageAsync, { createLocalStorageAsync } from "./local-storage-async";

function createMemoryStorage(): Storage {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    clear() {
      data.clear();
    },
    getItem(key: string) {
      return data.get(key) ?? null;
    },
    key(index: number) {
      return Array.from(data.keys())[index] ?? null;
    },
    removeItem(key: string) {
      data.delete(key);
    },
    setItem(key: string, value: string) {
      data.set(key, value);
    },
  };
}

describe("localStorageAsync", () => {
  test("returns empty results and never leaks writes across calls outside a browser", async () => {
    await localStorageAsync.setItem("srv_test", "value");
    expect(await localStorageAsync.getItem("srv_test")).toBeNull();
    expect(await localStorageAsync.getAllKeys()).toEqual([]);
    expect(await localStorageAsync.multiGet(["srv_test", "other"])).toEqual([
      ["srv_test", null],
      ["other", null],
    ]);

    await expect(localStorageAsync.removeItem("srv_test")).resolves.toBeUndefined();
    await expect(localStorageAsync.multiRemove(["srv_test"])).resolves.toBeUndefined();
  });

  test("delegates reads and writes through the provided Storage adapter", async () => {
    const backing = createMemoryStorage();
    const adapter = createLocalStorageAsync(() => backing);

    await adapter.setItem("alpha", "1");
    await adapter.setItem("beta", "2");
    expect(await adapter.getItem("alpha")).toBe("1");
    expect(await adapter.getAllKeys()).toEqual(["alpha", "beta"]);
    expect(await adapter.multiGet(["alpha", "missing"])).toEqual([
      ["alpha", "1"],
      ["missing", null],
    ]);

    await adapter.removeItem("alpha");
    expect(await adapter.getItem("alpha")).toBeNull();
    expect(await adapter.getItem("beta")).toBe("2");

    await adapter.multiRemove(["beta"]);
    expect(await adapter.getItem("beta")).toBeNull();
  });
});
