import { describe, expect, it } from "vitest";
import type { AttachmentMetadata } from "@/attachments/types";
import { createAssistantImageAcquisitionCache } from "./acquisition-cache";
import {
  createAssistantImageFileAcquisition,
  type AssistantImageFileAcquisitionPort,
} from "./file-acquisition";

class MemoryFileAcquisitionPort implements AssistantImageFileAcquisitionPort {
  readonly reads: Array<{ cwd: string; path: string }> = [];

  async hasBytes() {
    return true;
  }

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
  it("revalidates across occurrences and only offers digests with bytes in the same Host and read scope", async () => {
    const requests: Array<string | undefined> = [];
    const memory = new MemoryFileAcquisitionPort();
    const available = new Set<string>();
    const digest = "a".repeat(64);
    const port: AssistantImageFileAcquisitionPort = {
      async readFile(cwd, path, ifImageDigest) {
        requests.push(ifImageDigest);
        if (ifImageDigest === digest) return { kind: "unchanged", imageDigest: digest };
        return { ...(await memory.readFile(cwd, path)), imageDigest: digest };
      },
      async persist(input) {
        available.add(input.id);
        return memory.persist(input);
      },
      async hasBytes(attachment) {
        return available.has(attachment.id);
      },
    };
    const locate = (serverId: string, cwd: string, path = "image.png") =>
      createAssistantImageFileAcquisition({
        port,
        serverId,
        resolution: { kind: "file_rpc", cwd, path },
        occurrenceKey: String(requests.length),
        unavailableMessage: "Unavailable",
      })!.locate();
    const first = await locate("windows", "C:/repo");
    expect(await locate("windows", "C:/repo", "C:/repo/image.png")).toEqual(first);
    await locate("other", "C:/repo");
    await locate("windows", "C:/second");
    available.clear();
    await locate("windows", "C:/repo");
    expect(requests).toEqual([undefined, digest, undefined, undefined, undefined]);
  });

  it("reacquires bytes lost during validation instead of returning a broken preview", async () => {
    const memory = new MemoryFileAcquisitionPort();
    const digest = "b".repeat(64);
    let available = false;
    const port: AssistantImageFileAcquisitionPort = {
      async readFile(cwd, path, ifImageDigest) {
        if (ifImageDigest === digest) {
          available = false;
          return { kind: "unchanged", imageDigest: digest };
        }
        return { ...(await memory.readFile(cwd, path)), imageDigest: digest };
      },
      async persist(input) {
        available = true;
        return memory.persist(input);
      },
      async hasBytes() {
        return available;
      },
    };
    const acquisition = createAssistantImageFileAcquisition({
      port,
      serverId: "lost",
      resolution: { kind: "file_rpc", cwd: "/work", path: "lost.png" },
      occurrenceKey: "image",
      unavailableMessage: "Unavailable",
    })!;
    await acquisition.locate();
    await acquisition.locate();
    expect(available).toBe(true);
    expect(memory.reads).toHaveLength(2);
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

  it("drops abandoned queued images but still reads for surviving consumers and remounts", async () => {
    const blocked = Promise.withResolvers<void>();
    const memory = new MemoryFileAcquisitionPort();
    const port: AssistantImageFileAcquisitionPort = {
      async readFile(...args) {
        const file = memory.readFile(...args);
        await blocked.promise;
        return file;
      },
      persist: memory.persist.bind(memory),
      hasBytes: memory.hasBytes.bind(memory),
    };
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
    expect(memory.reads).toHaveLength(3);
    blocked.resolve();
    await Promise.all(active);
    await expect(second.promise).resolves.toMatchObject({ fileName: "shared.png" });
    await expect(visible.promise).resolves.toMatchObject({ fileName: "visible.png" });
    expect(memory.reads.map(({ path }) => path)).toEqual([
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
    const port: AssistantImageFileAcquisitionPort = {
      async readFile(cwd, path) {
        const file = host.readFile(cwd, path);
        if (host.reads.length <= 3) await blocked.promise;
        return file;
      },
      persist: host.persist.bind(host),
      hasBytes: host.hasBytes.bind(host),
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
