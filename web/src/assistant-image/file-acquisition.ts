import { cachedFilePreview, rememberFilePreview } from "@/attachments/file-preview-cache";
import type { ImageReadInput, ImageReadResult } from "@/daemon/daemon-connection";
import type { AttachmentMetadata } from "@/attachments/types";
import { getFileNameFromPath } from "@/attachments/utils";
import { resolveWorkspaceFilePaths } from "@/workspace/file-open";
import type { AssistantImageSourceResolution } from "@/assistant-image/assistant-image-source";
import {
  createAssistantImageFileAcquisitionKey,
  createAssistantImageFilePreviewAttachmentId,
} from "./acquisition-cache";

export interface ImagePreviewInput {
  id: string;
  bytes: Uint8Array;
  mimeType: string;
  fileName: string | null;
}

export interface AssistantImageFileAcquisitionPort {
  readFile(input: ImageReadInput): Promise<ImageReadResult>;
  hasBytes(attachment: AttachmentMetadata): Promise<boolean>;
  persist(input: ImagePreviewInput): Promise<AttachmentMetadata>;
}

export interface AssistantImageAcquisition {
  key: string;
  locate: (options?: { signal: AbortSignal }) => Promise<AttachmentMetadata>;
}

const MAX_READS_PER_HOST = 3;

interface ActiveRead {
  key: string;
  consumers: number;
  controller: AbortController;
  promise: Promise<AttachmentMetadata>;
}

interface HostReads {
  active: Set<ActiveRead>;
  waiting: Map<string, Set<() => void>>;
}

const readsByHost = new Map<string | AssistantImageFileAcquisitionPort, HostReads>();

interface FileAcquisitionInput {
  port: AssistantImageFileAcquisitionPort | null;
  resolution: AssistantImageSourceResolution | null;
  serverId?: string;
  occurrenceKey: string;
  unavailableMessage: string;
}

interface FileRead extends FileAcquisitionInput {
  port: AssistantImageFileAcquisitionPort;
  resolution: Extract<AssistantImageSourceResolution, { kind: "file_rpc" }>;
  signal?: AbortSignal;
}

function subscribe(read: ActiveRead, signal: AbortSignal | undefined): Promise<AttachmentMetadata> {
  read.consumers++;
  if (!signal) return read.promise;
  function leave() {
    read.consumers--;
    if (!read.consumers) read.controller.abort();
  }
  signal.addEventListener("abort", leave, { once: true });
  return read.promise.finally(() => signal.removeEventListener("abort", leave));
}

function readImage(input: FileRead): Promise<AttachmentMetadata> {
  const {
    port,
    serverId,
    signal,
    resolution: { cwd, path },
  } = input;
  signal?.throwIfAborted();
  const host = serverId ?? port;
  let reads = readsByHost.get(host);
  if (!reads) {
    reads = { active: new Set(), waiting: new Map() };
    readsByHost.set(host, reads);
  }
  // A backslash can be part of a POSIX filename, not a path separator.
  const literal = cwd.startsWith("/") && (cwd.includes("\\") || path.includes("\\"));
  const resolved = literal ? null : resolveWorkspaceFilePaths({ workspaceRoot: cwd, path });
  const key = JSON.stringify([serverId, cwd, resolved?.absolutePath ?? path]);
  // An abandoned RPC still occupies a Host slot until it settles, but cannot be joined.
  for (const read of reads.active) {
    if (read.key === key && read.consumers > 0) return subscribe(read, signal);
  }
  if (reads.active.size === MAX_READS_PER_HOST) {
    const { waiting } = reads;
    const consumers = waiting.get(key) ?? new Set<() => void>();
    waiting.set(key, consumers);
    return new Promise((resolve, reject) => {
      function start() {
        signal?.removeEventListener("abort", cancel);
        resolve(readImage(input));
      }
      function cancel() {
        consumers.delete(start);
        if (!consumers.size) waiting.delete(key);
        reject(signal?.reason);
      }
      consumers.add(start);
      signal?.addEventListener("abort", cancel, { once: true });
    });
  }

  const controller = new AbortController();
  const promise = transferImage({ ...input, key, signal: controller.signal }).finally(() => {
    reads.active.delete(read);
    // Hand one slot to the oldest file; all remaining consumers join its new transfer.
    const next = reads.waiting.entries().next().value;
    if (next) {
      reads.waiting.delete(next[0]);
      for (const start of next[1]) start();
    }
    if (!reads.active.size) readsByHost.delete(host);
  });
  const read = { key, consumers: 0, controller, promise };
  reads.active.add(read);
  return subscribe(read, signal);
}

interface ImageTransfer extends FileRead {
  key: string;
  signal: AbortSignal;
}

async function transferImage(input: ImageTransfer) {
  const {
    port,
    serverId,
    key,
    signal,
    occurrenceKey,
    unavailableMessage,
    resolution: { cwd, path },
  } = input;
  const cached = serverId && cachedFilePreview(key);
  const candidate = cached && (await port.hasBytes(cached.attachment)) ? cached : null;
  signal.throwIfAborted();
  let file = await port.readFile({ cwd, path, ifImageDigest: candidate?.digest });
  signal.throwIfAborted();
  if (file.kind === "unchanged" && candidate?.digest === file.imageDigest) {
    // Storage can be collected by another tab while the request is in flight.
    const available = await port.hasBytes(candidate.attachment);
    signal.throwIfAborted();
    if (available) {
      rememberFilePreview(candidate);
      return candidate.attachment;
    }
    file = await port.readFile({ cwd, path });
    signal.throwIfAborted();
  }
  if (file.kind !== "image") throw new Error(unavailableMessage);
  const id = createAssistantImageFilePreviewAttachmentId({
    serverId,
    occurrenceKey,
    mimeType: file.mime,
    path: file.path || path,
    size: file.size,
    modifiedAt: file.modifiedAt,
    contentLength: file.bytes.byteLength,
  });
  const attachment = await port.persist({
    id: file.imageDigest ? `${id}_${file.imageDigest}` : id,
    bytes: file.bytes,
    mimeType: file.mime,
    fileName: getFileNameFromPath(file.path || path),
  });
  signal.throwIfAborted();
  if (serverId && file.imageDigest)
    rememberFilePreview({ key, digest: file.imageDigest, attachment });
  return attachment;
}

export function createAssistantImageFileAcquisition(
  input: FileAcquisitionInput,
): AssistantImageAcquisition | null {
  if (input.resolution?.kind !== "file_rpc") {
    return null;
  }
  const { port, resolution } = input;
  return {
    key: createAssistantImageFileAcquisitionKey({
      serverId: input.serverId,
      occurrenceKey: input.occurrenceKey,
      cwd: resolution.cwd,
      path: resolution.path,
    }),
    locate: async (options) => {
      if (!port) {
        throw new Error(input.unavailableMessage);
      }
      return readImage({ ...input, port, resolution, signal: options?.signal });
    },
  };
}
