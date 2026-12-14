import { describe, expect, it } from "vitest";
import type { AttachmentMetadata } from "@/attachments/types";
import { createAssistantImageAcquisitionCache } from "./acquisition-cache";
import {
  createAssistantImageFileAcquisition,
  type AssistantImageFileAcquisitionPort,
} from "./file-acquisition";

class MemoryFileAcquisitionPort implements AssistantImageFileAcquisitionPort {
  readonly reads: Array<{ cwd: string; path: string }> = [];

  async readFile(cwd: string, path: string) {
    this.reads.push({ cwd, path });
    return {
      kind: "image" as const,
      path,
      mime: "image/png",
      size: 4,
      modifiedAt: "1",
      bytes: new Uint8Array([1, 2, 3, 4]),
    };
  }

  async persist(input: { id: string; mimeType: string; fileName: string | null }) {
    return {
      id: input.id,
      mimeType: input.mimeType,
      storageType: "web-indexeddb" as const,
      storageKey: input.id,
      fileName: input.fileName,
      byteSize: 4,
      createdAt: 1,
    } satisfies AttachmentMetadata;
  }
}

describe("assistant image file acquisition", () => {
  it("shares a pending transfer across occurrences without reusing it after settlement", async () => {
    const port = new MemoryFileAcquisitionPort();
    const locate = (occurrenceKey: string) =>
      createAssistantImageFileAcquisition({
        port,
        serverId: "host-a",
        resolution: { kind: "file_rpc", cwd: "/workspace", path: "shot.png" },
        occurrenceKey,
        unavailableMessage: "Image unavailable",
      })!.locate();
    const [first, second] = await Promise.all([locate("agent:a"), locate("agent:b")]);
    expect(first.id).not.toBe(second.id);
    expect(port.reads).toHaveLength(1);
    await locate("agent:c");
    expect(port.reads).toHaveLength(2);
  });

  it("limits each Host independently and drains queued reads after a shared failure", async () => {
    const blocked = Promise.withResolvers<void>();
    const host = new MemoryFileAcquisitionPort();
    const other = new MemoryFileAcquisitionPort();
    const port: AssistantImageFileAcquisitionPort = {
      async readFile(cwd, path) {
        const file = host.readFile(cwd, path);
        if (host.reads.length <= 3) await blocked.promise;
        return file;
      },
      persist: host.persist.bind(host),
    };
    function read(serverId: string, cwd: string, occurrenceKey: string) {
      return createAssistantImageFileAcquisition({
        port: serverId === "a" ? port : other,
        serverId,
        resolution: { kind: "file_rpc", cwd, path: "same.png" },
        occurrenceKey,
        unavailableMessage: "Image unavailable",
      })!.locate();
    }
    const batch = Promise.allSettled([
      read("a", "/one", "1"),
      read("a", "/one", "2"),
      read("a", "/two", "3"),
      read("a", "/three", "4"),
      read("a", "/queued", "5"),
      read("a", "/queued", "6"),
    ]);
    await expect(read("b", "/one", "1")).resolves.toMatchObject({ mimeType: "image/png" });
    const initial = host.reads.map(({ cwd }) => cwd);
    blocked.reject(new Error("Disconnected"));
    const results = await batch;
    expect(initial).toEqual(["/one", "/two", "/three"]);
    expect(results.map(({ status }) => status)).toEqual([
      "rejected",
      "rejected",
      "rejected",
      "rejected",
      "fulfilled",
      "fulfilled",
    ]);
    await expect(read("a", "/one", "1")).resolves.toMatchObject({ mimeType: "image/png" });
    expect(host.reads.map(({ cwd }) => cwd)).toEqual(["/one", "/two", "/three", "/queued", "/one"]);
  });

  it.each([
    ["/work", "/work/dir/shot.png"],
    ["C:\\work", "C:/work/dir/shot.png"],
    ["\\\\host\\share\\work", "\\\\host\\share\\work\\dir\\shot.png"],
  ])("shares relative and absolute reads within %s", async (cwd, absolute) => {
    const port = new MemoryFileAcquisitionPort();
    await Promise.all(
      ["dir/shot.png", "./dir/shot.png", absolute].map((path) =>
        createAssistantImageFileAcquisition({
          port,
          resolution: { kind: "file_rpc", cwd, path },
          serverId: "host",
          occurrenceKey: path,
          unavailableMessage: "Image unavailable",
        })!.locate(),
      ),
    );
    expect(port.reads).toEqual([{ cwd, path: "dir/shot.png" }]);
  });

  it("keeps a shared read alive after one occurrence unmounts and is evicted", async () => {
    const cache = createAssistantImageAcquisitionCache<AttachmentMetadata>({ capacity: 1 });
    const port = new MemoryFileAcquisitionPort();
    function mount(occurrenceKey: string) {
      const acquisition = createAssistantImageFileAcquisition({
        port,
        resolution: { kind: "file_rpc", cwd: "/workspace", path: "shared.png" },
        serverId: "host",
        occurrenceKey,
        unavailableMessage: "Image unavailable",
      })!;
      return cache.acquireRetained(acquisition.key, acquisition.locate);
    }
    const first = mount("first");
    first.release();
    const second = mount("second");
    await expect(second.promise).resolves.toMatchObject({ fileName: "shared.png" });
    second.release();
    expect(port.reads).toHaveLength(1);
    const remount = mount("first");
    await expect(remount.promise).resolves.toMatchObject({ fileName: "shared.png" });
    remount.release();
    expect(port.reads).toHaveLength(2);
  });

  it("recreates the same acquisition with a live port after reconnect", async () => {
    const common = {
      resolution: { kind: "file_rpc" as const, cwd: "/workspace", path: "reconnect.png" },
      serverId: "server",
      occurrenceKey: "agent:message:reconnect-image",
      unavailableMessage: "Image unavailable",
    };
    const disconnected = createAssistantImageFileAcquisition({ ...common, port: null });
    const connectedPort = new MemoryFileAcquisitionPort();
    const connected = createAssistantImageFileAcquisition({ ...common, port: connectedPort });

    expect(disconnected?.key).toBe(connected?.key);
    await expect(disconnected?.locate()).rejects.toThrow("Image unavailable");
    await expect(connected?.locate()).resolves.toMatchObject({ mimeType: "image/png" });
    expect(connectedPort.reads).toEqual([{ cwd: "/workspace", path: "reconnect.png" }]);
  });
});
