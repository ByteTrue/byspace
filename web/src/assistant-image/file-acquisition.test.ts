import { describe, expect, it } from "vitest";
import type { ImageReadInput, ImageReadResult } from "@/daemon/daemon-connection";
import type { AttachmentMetadata } from "@/attachments/types";
import { createAssistantImageAcquisitionCache } from "./acquisition-cache";
import {
  createAssistantImageFileAcquisition,
  type AssistantImageFileAcquisitionPort,
  type ImagePreviewInput,
} from "./file-acquisition";

class MemoryFileAcquisitionPort implements AssistantImageFileAcquisitionPort {
  readonly reads: ImageReadInput[] = [];
  readonly available = new Set<string>();
  digest = "a".repeat(64);
  bytes = new Uint8Array([1, 2, 3, 4]);
  readonly persisted: Uint8Array[] = [];
  evictOnValidation = false;
  blocked?: Promise<void>;

  async hasBytes(attachment: AttachmentMetadata) {
    return this.available.has(attachment.id);
  }

  async readFile(input: ImageReadInput): Promise<ImageReadResult> {
    const { digest, bytes } = this;
    this.reads.push(input);
    if (this.blocked) await this.blocked;
    if (input.ifImageDigest === digest) {
      if (this.evictOnValidation) this.available.clear();
      return { kind: "unchanged", imageDigest: digest };
    }
    return {
      kind: "image",
      path: input.path,
      imageDigest: digest,
      mime: "image/png",
      size: 4,
      modifiedAt: "1",
      bytes,
    };
  }

  async persist(input: ImagePreviewInput) {
    this.persisted.push(input.bytes);
    this.available.add(input.id);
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
  it("revalidates across occurrences and only offers digests with bytes in the same Host and read scope", async () => {
    const port = new MemoryFileAcquisitionPort();
    interface Location {
      serverId: string;
      cwd: string;
      path?: string;
    }
    const locate = ({ serverId, cwd, path = "image.png" }: Location) =>
      createAssistantImageFileAcquisition({
        port,
        serverId,
        resolution: { kind: "file_rpc", cwd, path },
        occurrenceKey: String(port.reads.length),
        unavailableMessage: "Unavailable",
      })!.locate();
    const windows = { serverId: "windows", cwd: "C:/repo" };
    const first = await locate(windows);
    expect(await locate({ ...windows, path: "C:/repo/image.png" })).toEqual(first);
    await locate({ ...windows, serverId: "other" });
    await locate({ ...windows, cwd: "C:/second" });
    port.available.clear();
    await locate(windows);
    expect(port.reads.map((read) => read.ifImageDigest)).toEqual([
      undefined,
      port.digest,
      undefined,
      undefined,
      undefined,
    ]);
  });

  it("reacquires bytes lost during validation instead of returning a broken preview", async () => {
    const port = new MemoryFileAcquisitionPort();
    port.evictOnValidation = true;
    const acquisition = createAssistantImageFileAcquisition({
      port,
      serverId: "lost",
      resolution: { kind: "file_rpc", cwd: "/work", path: "lost.png" },
      occurrenceKey: "image",
      unavailableMessage: "Unavailable",
    })!;
    await acquisition.locate();
    await acquisition.locate();
    expect(port.available.size).toBe(1);
    expect(port.reads.map((read) => read.ifImageDigest)).toEqual([
      undefined,
      port.digest,
      undefined,
    ]);
  });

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
    expect(first.id).toBe(second.id);
    expect(port.reads).toHaveLength(1);
    await locate("agent:c");
    expect(port.reads).toHaveLength(2);
  });

  it("remounts the same occurrence with current bytes before an abandoned reply arrives", async () => {
    const port = new MemoryFileAcquisitionPort();
    const held = Promise.withResolvers<void>();
    port.blocked = held.promise;
    const acquisition = createAssistantImageFileAcquisition({
      port,
      serverId: "rewritten",
      resolution: { kind: "file_rpc", cwd: "/work", path: "preview.png" },
      occurrenceKey: "same-message",
      unavailableMessage: "Image unavailable",
    })!;
    const controller = new AbortController();
    const old = Promise.allSettled([acquisition.locate({ signal: controller.signal })]);
    controller.abort();
    port.digest = "b".repeat(64);
    port.bytes = new Uint8Array([4, 3, 2, 1]);
    port.blocked = undefined;
    const current = acquisition.locate();
    expect(port.reads).toHaveLength(2);
    const replacement = await current;
    held.resolve();
    await old;
    expect(port.persisted).toEqual([port.bytes]);
    expect(await acquisition.locate()).toEqual(replacement);
    expect(port.reads.at(-1)?.ifImageDigest).toBe(port.digest);
  });

  it("keeps a replacement shared when the old read settles and one new consumer leaves", async () => {
    const port = new MemoryFileAcquisitionPort();
    const old = Promise.withResolvers<void>();
    const fresh = Promise.withResolvers<void>();
    const acquisition = createAssistantImageFileAcquisition({
      port,
      serverId: "overlapping",
      resolution: { kind: "file_rpc", cwd: "/work", path: "preview.png" },
      occurrenceKey: "same-message",
      unavailableMessage: "Image unavailable",
    })!;
    port.blocked = old.promise;
    const original = new AbortController();
    const abandoned = Promise.allSettled([acquisition.locate({ signal: original.signal })]);
    original.abort();
    port.blocked = fresh.promise;
    const transient = new AbortController();
    const first = acquisition.locate({ signal: transient.signal });
    const survivor = acquisition.locate();
    transient.abort();
    old.resolve();
    await abandoned;
    const later = acquisition.locate();
    fresh.resolve();
    await Promise.allSettled([first]);
    expect(await later).toEqual(await survivor);
    expect(port.reads).toHaveLength(2);
    expect(port.persisted).toEqual([port.bytes]);
  });

  it("counts abandoned RPCs toward the Host limit until a slot actually frees up", async () => {
    const port = new MemoryFileAcquisitionPort();
    const held = Promise.withResolvers<void>();
    port.blocked = held.promise;
    const acquisition = createAssistantImageFileAcquisition({
      port,
      serverId: "abandoned",
      resolution: { kind: "file_rpc", cwd: "/work", path: "preview.png" },
      occurrenceKey: "same-message",
      unavailableMessage: "Image unavailable",
    })!;
    const abandoned = Promise.allSettled(
      Array.from({ length: 3 }, () => {
        const controller = new AbortController();
        const pending = acquisition.locate({ signal: controller.signal });
        controller.abort();
        return pending;
      }),
    );
    const remount = acquisition.locate();
    expect(port.reads).toHaveLength(3);
    held.resolve();
    await abandoned;
    await expect(remount).resolves.toMatchObject({ fileName: "preview.png" });
    expect(port.reads).toHaveLength(4);
    expect(port.persisted).toEqual([port.bytes]);
  });

  it("drops abandoned queued images but still reads for surviving consumers and remounts", async () => {
    const blocked = Promise.withResolvers<void>();
    const port = new MemoryFileAcquisitionPort();
    port.blocked = blocked.promise;
    function mount(path: string, occurrenceKey: string) {
      const controller = new AbortController();
      const acquisition = createAssistantImageFileAcquisition({
        port,
        resolution: { kind: "file_rpc", cwd: "/work", path },
        serverId: "saturated",
        occurrenceKey,
        unavailableMessage: "Image unavailable",
      })!;
      return {
        promise: acquisition.locate({ signal: controller.signal }),
        unmount: () => controller.abort(),
      };
    }
    const active = ["1", "2", "3"].map((path) => mount(path, path).promise);
    const abandoned = mount("gone.png", "history");
    const first = mount("shared.png", "history");
    const second = mount("shared.png", "viewer");
    const canceled = Promise.allSettled([abandoned.promise, first.promise]);
    abandoned.unmount();
    first.unmount();
    const visible = mount("visible.png", "chat");
    expect(port.reads).toHaveLength(3);
    blocked.resolve();
    await Promise.all(active);
    await expect(second.promise).resolves.toMatchObject({ fileName: "shared.png" });
    await expect(visible.promise).resolves.toMatchObject({ fileName: "visible.png" });
    expect(port.reads.map(({ path }) => path)).toEqual([
      "1",
      "2",
      "3",
      "shared.png",
      "visible.png",
    ]);
    expect(await canceled).toMatchObject([{ status: "rejected" }, { status: "rejected" }]);
    await expect(mount("gone.png", "history").promise).resolves.toMatchObject({
      fileName: "gone.png",
    });
  });

  it("limits each Host independently and drains queued reads after a shared failure", async () => {
    const blocked = Promise.withResolvers<void>();
    const host = new MemoryFileAcquisitionPort();
    const other = new MemoryFileAcquisitionPort();
    host.blocked = blocked.promise;
    interface ReadScope {
      serverId: string;
      cwd: string;
      occurrenceKey: string;
    }
    function read({ serverId, cwd, occurrenceKey }: ReadScope) {
      return createAssistantImageFileAcquisition({
        port: serverId === "a" ? host : other,
        serverId,
        resolution: { kind: "file_rpc", cwd, path: "same.png" },
        occurrenceKey,
        unavailableMessage: "Image unavailable",
      })!.locate();
    }
    const first = { serverId: "a", cwd: "/one", occurrenceKey: "1" };
    const batch = Promise.allSettled([
      read(first),
      read({ ...first, occurrenceKey: "2" }),
      read({ serverId: "a", cwd: "/two", occurrenceKey: "3" }),
      read({ serverId: "a", cwd: "/three", occurrenceKey: "4" }),
      read({ serverId: "a", cwd: "/queued", occurrenceKey: "5" }),
      read({ serverId: "a", cwd: "/queued", occurrenceKey: "6" }),
    ]);
    await expect(read({ ...first, serverId: "b" })).resolves.toMatchObject({
      mimeType: "image/png",
    });
    host.blocked = undefined;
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
    await expect(read(first)).resolves.toMatchObject({ mimeType: "image/png" });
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
