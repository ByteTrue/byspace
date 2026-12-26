import type { ComposerAttachment } from "@/attachments/types";
import type { AttachmentMetadata } from "@/types/attachment";

export type ImageAttachment = AttachmentMetadata;

export interface MessagePayload {
  text: string;
  attachments: ComposerAttachment[];
  cwd: string;
  forceSend?: boolean;
}

export interface TextReplacement {
  key: string;
  text: string;
}
