import { afterEach, expect, it, vi } from "vitest";

const preview = {
  key: "repo/preview.png",
  digest: "a".repeat(64),
  attachment: {
    id: "preview",
    storageKey: "preview",
    storageType: "web-indexeddb" as const,
    mimeType: "image/png",
    byteSize: 4,
    createdAt: 1,
  },
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetModules();
});

it("surfaces unexpected storage failures when restoring previews", async () => {
  const failure = new TypeError("Unexpected read failure");
  vi.stubGlobal("sessionStorage", {
    getItem() {
      throw failure;
    },
  });
  await expect(import("./file-preview-cache")).rejects.toBe(failure);
});

it("surfaces unexpected storage failures when saving previews", async () => {
  const failure = new TypeError("Unexpected write failure");
  vi.stubGlobal("sessionStorage", {
    getItem: () => null,
    setItem() {
      throw failure;
    },
  });
  const cache = await import("./file-preview-cache");
  expect(() => cache.rememberFilePreview(preview)).toThrow(failure);
});

it.each(["SecurityError", "QuotaExceededError"])(
  "keeps previews in memory after %s",
  async (name) => {
    const failure = new DOMException("Storage unavailable", name);
    vi.stubGlobal("sessionStorage", {
      getItem() {
        if (name === "SecurityError") throw failure;
        return null;
      },
      setItem() {
        throw failure;
      },
    });
    const cache = await import("./file-preview-cache");
    cache.rememberFilePreview(preview);
    expect(cache.cachedFilePreview(preview.key)).toEqual(preview);
  },
);

it.each(["{", "[{}]"])("ignores malformed preview data: %s", async (data) => {
  vi.stubGlobal("sessionStorage", { getItem: () => data });
  const cache = await import("./file-preview-cache");
  expect([...cache.retainedFilePreviews()]).toEqual([]);
});

it("retains previews without browser storage", async () => {
  vi.stubGlobal("sessionStorage", undefined);
  const cache = await import("./file-preview-cache");
  cache.rememberFilePreview(preview);
  expect(cache.cachedFilePreview(preview.key)).toEqual(preview);
});
