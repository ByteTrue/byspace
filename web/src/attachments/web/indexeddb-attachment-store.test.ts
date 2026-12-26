import { IDBFactory } from "fake-indexeddb";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createIndexedDbAttachmentStore } from "./indexeddb-attachment-store";

function readStoredRecord(id: string): Promise<unknown> {
  return new Promise((resolve, reject) => {
    const open = indexedDB.open("byspace-attachment-bytes", 1);
    open.addEventListener("upgradeneeded", () =>
      open.result.createObjectStore("attachments", { keyPath: "id" }),
    );
    open.addEventListener("error", () => reject(open.error));
    open.addEventListener("success", () => {
      const db = open.result;
      const request = db.transaction("attachments", "readonly").objectStore("attachments").get(id);
      request.addEventListener("error", () => reject(request.error));
      request.addEventListener("success", () => {
        db.close();
        resolve(request.result);
      });
    });
  });
}

describe("indexeddb attachment store", () => {
  beforeEach(() => {
    Object.defineProperty(globalThis, "indexedDB", {
      configurable: true,
      value: new IDBFactory(),
    });
  });

  afterEach(() => {
    Reflect.deleteProperty(globalThis, "indexedDB");
  });

  it("stores raw byte sources as a Blob", async () => {
    const store = createIndexedDbAttachmentStore();
    const bytes = new Uint8Array([0, 1, 2, 3]);

    const attachment = await store.save({
      id: "att_bytes",
      mimeType: "image/png",
      fileName: "image.png",
      source: { kind: "bytes", bytes },
    });

    expect(await readStoredRecord("att_bytes")).toEqual({
      id: "att_bytes",
      blob: new Blob([bytes], { type: "image/png" }),
      createdAt: expect.any(Number),
      fileName: "image.png",
    });
    expect(attachment).toMatchObject({
      id: "att_bytes",
      mimeType: "image/png",
      storageType: "web-indexeddb",
      storageKey: "att_bytes",
      fileName: "image.png",
      byteSize: 4,
    });
  });
});
