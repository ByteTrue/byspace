import { z } from "zod";
import type { AttachmentMetadata } from "@/types/attachment";

// Only the index survives a reload in this tab. Bytes stay in the attachment store.
const STORAGE_KEY = "byspace:file-previews";
const MAX_ENTRIES = 128;
const MAX_BYTES = 64 * 1024 * 1024;
const previewSchema = z.object({
  key: z.string(),
  digest: z.string().regex(/^[0-9a-f]{64}$/),
  attachment: z.object({
    id: z.string(),
    storageKey: z.string(),
    storageType: z.literal("web-indexeddb"),
    mimeType: z.string(),
    fileName: z.string().nullable().optional(),
    byteSize: z.number().nonnegative(),
    createdAt: z.number(),
  }),
});
type Preview = z.infer<typeof previewSchema>;

function restore(): Preview[] {
  let serialized: string | null | undefined;
  try {
    serialized = globalThis.sessionStorage?.getItem(STORAGE_KEY);
  } catch (error) {
    if (error instanceof DOMException && error.name === "SecurityError") return [];
    throw error;
  }
  if (!serialized) return [];
  let entries: unknown;
  try {
    entries = JSON.parse(serialized);
  } catch (error) {
    if (error instanceof SyntaxError) return [];
    throw error;
  }
  return z.array(previewSchema).max(MAX_ENTRIES).safeParse(entries).data ?? [];
}

const previews = new Map(restore().map((entry) => [entry.key, entry]));

export function cachedFilePreview(key: string) {
  return previews.get(key);
}

export function retainedFilePreviews() {
  return previews.values();
}

interface FilePreviewInput {
  key: string;
  digest: string;
  attachment: AttachmentMetadata;
}

export function rememberFilePreview({ key, digest, attachment }: FilePreviewInput) {
  if (attachment.storageType !== "web-indexeddb" || attachment.byteSize == null) return;
  previews.delete(key);
  previews.set(key, {
    key,
    digest,
    attachment: {
      ...attachment,
      storageType: attachment.storageType,
      byteSize: attachment.byteSize,
    },
  });
  let bytes = 0;
  for (const entry of previews.values()) bytes += entry.attachment.byteSize;
  for (const [oldest, entry] of previews) {
    if (previews.size <= MAX_ENTRIES && bytes <= MAX_BYTES) break;
    previews.delete(oldest);
    bytes -= entry.attachment.byteSize;
  }
  try {
    globalThis.sessionStorage?.setItem(STORAGE_KEY, JSON.stringify([...previews.values()]));
  } catch (error) {
    // Storage may be disabled or full; reuse within the current page still works.
    if (!(error instanceof DOMException)) throw error;
    if (error.name !== "SecurityError" && error.name !== "QuotaExceededError") throw error;
  }
}
