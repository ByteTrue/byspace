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

interface HostReads {
  active: Map<string, Promise<AttachmentMetadata>>;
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
    reads = { active: new Map(), waiting: new Map() };
    readsByHost.set(host, reads);
  }
  // A backslash can be part of a POSIX filename, not a path separator.
  const literal = cwd.startsWith("/") && (cwd.includes("\\") || path.includes("\\"));
  const resolved = literal ? null : resolveWorkspaceFilePaths({ workspaceRoot: cwd, path });
  const key = JSON.stringify([serverId, cwd, resolved?.absolutePath ?? path]);
  const pending = reads.active.get(key);
  if (pending) return pending;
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

  const transfer = transferImage(input, key).finally(() => {
    reads.active.delete(key);
    // Hand one slot to the oldest file; all remaining consumers join its new transfer.
    const next = reads.waiting.entries().next().value;
    if (next) {
      reads.waiting.delete(next[0]);
      for (const start of next[1]) start();
    }
    if (!reads.active.size) readsByHost.delete(host);
  });
  reads.active.set(key, transfer);
  return transfer;
}

async function transferImage(input: FileRead, key: string) {
  const {
    port,
    serverId,
    occurrenceKey,
    unavailableMessage,
    resolution: { cwd, path },
  } = input;
  const cached = serverId && cachedFilePreview(key);
  const candidate = cached && (await port.hasBytes(cached.attachment)) ? cached : null;
  let file = await port.readFile({ cwd, path, ifImageDigest: candidate?.digest });
  if (file.kind === "unchanged" && candidate?.digest === file.imageDigest) {
    // Storage can be collected by another tab while the request is in flight.
    if (await port.hasBytes(candidate.attachment)) {
      rememberFilePreview(candidate);
      return candidate.attachment;
    }
    file = await port.readFile({ cwd, path });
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
