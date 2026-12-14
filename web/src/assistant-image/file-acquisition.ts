import type { FileReadResult } from "@/daemon/daemon-connection";
import type { AttachmentMetadata } from "@/attachments/types";
import { getFileNameFromPath } from "@/attachments/utils";
import { resolveWorkspaceFilePaths } from "@/workspace/file-open";
import type { AssistantImageSourceResolution } from "@/assistant-image/assistant-image-source";
import {
  createAssistantImageFileAcquisitionKey,
  createAssistantImageFilePreviewAttachmentId,
} from "./acquisition-cache";

export interface AssistantImageFileAcquisitionPort {
  readFile(cwd: string, path: string): Promise<FileReadResult>;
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
  pending: Map<string, Promise<FileReadResult>>;
  active: number;
  waiting: Array<() => void>;
}

const readsByHost = new Map<string | AssistantImageFileAcquisitionPort, HostReads>();

function readImage(
  port: AssistantImageFileAcquisitionPort,
  serverId: string | undefined,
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
  const key = JSON.stringify([cwd, resolved?.absolutePath ?? path]);
  const pending = reads.pending.get(key);
  if (pending) return pending;

  const transfer = transferImage(reads, port, cwd, path).finally(() => {
    reads.pending.delete(key);
    if (!reads.pending.size) readsByHost.delete(host);
  });
  reads.pending.set(key, transfer);
  return transfer;
}

async function transferImage(
  reads: HostReads,
  port: AssistantImageFileAcquisitionPort,
  cwd: string,
  path: string,
) {
  if (reads.active < MAX_READS_PER_HOST) {
    reads.active++;
  } else {
    await new Promise<void>((resolve) => reads.waiting.push(resolve));
  }
  try {
    return await port.readFile(cwd, path);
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
      const file = await readImage(port, input.serverId, resolution.cwd, resolution.path);
      if (file.kind !== "image") {
        throw new Error(input.unavailableMessage);
      }
      return await port.persist({
        id: createAssistantImageFilePreviewAttachmentId({
          serverId: input.serverId,
          occurrenceKey: input.occurrenceKey,
          mimeType: file.mime,
          path: file.path || resolution.path,
          size: file.size,
          modifiedAt: file.modifiedAt,
          contentLength: file.bytes.byteLength,
        }),
        bytes: file.bytes,
        mimeType: file.mime,
        fileName: getFileNameFromPath(file.path || resolution.path),
      });
    },
  };
}
