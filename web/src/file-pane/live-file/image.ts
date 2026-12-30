import { cachedFilePreview } from "@/attachments/file-preview-cache";
import { getAttachmentStore } from "@/attachments/store";
import { fileDigest } from "@/daemon/file-read";
import { SOURCE_PRESENTATION_BUDGETS } from "../source/presentation";
import type { LiveFileTarget } from "./model";

export function previewKey(serverId: string, target: LiveFileTarget): string {
  return JSON.stringify([serverId, target.cwd, target.path]);
}

// A cache hit is only a candidate. The Host must independently confirm the
// digest in a successful read of the current target before we can display it.
export async function verifiedImage(key: string, signal: AbortSignal) {
  const entry = cachedFilePreview(key);
  if (!entry || entry.attachment.byteSize > SOURCE_PRESENTATION_BUDGETS.plain) return;
  const { attachment, digest } = entry;
  try {
    const store = await getAttachmentStore();
    const blob = await store.loadBlob?.({ attachment });
    if (!blob || blob.size !== attachment.byteSize || signal.aborted) return;
    const bytes = new Uint8Array(await blob.arrayBuffer());
    if (!signal.aborted && (await fileDigest(bytes)) === digest) return { digest, bytes };
  } catch {
    // A missing or unreadable local record must never prevent an authorized fresh read.
    return;
  }
}
