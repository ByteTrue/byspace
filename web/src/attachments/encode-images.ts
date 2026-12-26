import { encodeAttachmentsForSend } from "@/attachments/service";
import type { AttachmentMetadata } from "@/types/attachment";

type ImageInput = AttachmentMetadata;

export async function encodeImages(
  images?: ImageInput[],
): Promise<Array<{ data: string; mimeType: string }> | undefined> {
  return await encodeAttachmentsForSend(images);
}
