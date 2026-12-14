import { cachedFilePreview, rememberFilePreview } from "@/attachments/file-preview-cache";
import type { ImageReadResult } from "@/daemon/daemon-connection";
import type { AttachmentMetadata } from "@/attachments/types";
import { getFileNameFromPath } from "@/attachments/utils";
import { resolveWorkspaceFilePaths } from "@/workspace/file-open";
import type { AssistantImageSourceResolution } from "@/assistant-image/assistant-image-source";
import {
  createAssistantImageFileAcquisitionKey,
  createAssistantImageFilePreviewAttachmentId,
} from "./acquisition-cache";

export interface AssistantImageFileAcquisitionPort {
  readFile(cwd: string, path: string, ifImageDigest?: string): Promise<ImageReadResult>;
  hasBytes(attachment: AttachmentMetadata): Promise<boolean>;
  persist(input: {
    id: string;
    bytes: Uint8Array;
    mimeType: string;
    fileName: string | null;
  }): Promise<AttachmentMetadata>;
}

export interface AssistantImageAcquisition {
  key: string;
  locate: () => Promise<AttachmentMetadata>;
}

const MAX_READS_PER_HOST = 3;

interface HostReads {
  pending: Map<string, Promise<AttachmentMetadata>>;
  active: number;
  waiting: Array<() => void>;
}

const readsByHost = new Map<string | AssistantImageFileAcquisitionPort, HostReads>();

function readImage(
  port: AssistantImageFileAcquisitionPort,
  serverId: string | undefined,
  occurrenceKey: string,
  unavailableMessage: string,
  cwd: string,
  path: string,
) {
  const host = serverId ?? port;
  let reads = readsByHost.get(host);
  if (!reads) {
    reads = { pending: new Map(), active: 0, waiting: [] };
    readsByHost.set(host, reads);
  }
  // A backslash can be part of a POSIX filename, not a path separator.
  const literal = cwd.startsWith("/") && (cwd.includes("\\") || path.includes("\\"));
  const resolved = literal ? null : resolveWorkspaceFilePaths({ workspaceRoot: cwd, path });
  const key = JSON.stringify([serverId, cwd, resolved?.absolutePath ?? path]);
  const pending = reads.pending.get(key);
  if (pending) return pending;

  const transfer = transferImage(reads, async () => {
    const cached = serverId && cachedFilePreview(key);
    const candidate = cached && (await port.hasBytes(cached.attachment)) ? cached : null;
    let file = await port.readFile(cwd, path, candidate?.digest);
    if (file.kind === "unchanged" && candidate?.digest === file.imageDigest) {
      // Storage can be collected by another tab while the request is in flight.
      if (await port.hasBytes(candidate.attachment)) {
        rememberFilePreview(key, file.imageDigest, candidate.attachment);
        return candidate.attachment;
      }
      file = await port.readFile(cwd, path);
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
    if (serverId && file.imageDigest) rememberFilePreview(key, file.imageDigest, attachment);
    return attachment;
  }).finally(() => {
    reads.pending.delete(key);
    if (!reads.pending.size) readsByHost.delete(host);
  });
  reads.pending.set(key, transfer);
  return transfer;
}

async function transferImage(reads: HostReads, acquire: () => Promise<AttachmentMetadata>) {
  if (reads.active < MAX_READS_PER_HOST) {
    reads.active++;
  } else {
    await new Promise<void>((resolve) => reads.waiting.push(resolve));
  }
  try {
    return await acquire();
  } finally {
    // Hand off the slot directly so a new request cannot jump the queue.
    const next = reads.waiting.shift();
    if (next) next();
    else reads.active--;
  }
}

export function createAssistantImageFileAcquisition(input: {
  port: AssistantImageFileAcquisitionPort | null;
  resolution: AssistantImageSourceResolution | null;
  serverId?: string;
  occurrenceKey: string;
  unavailableMessage: string;
}): AssistantImageAcquisition | null {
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
    locate: async () => {
      if (!port) {
        throw new Error(input.unavailableMessage);
      }
      return readImage(
        port,
        input.serverId,
        input.occurrenceKey,
        input.unavailableMessage,
        resolution.cwd,
        resolution.path,
      );
    },
  };
}
