import { z } from "zod";
import type { ComposerAttachment } from "@/attachments/types";
import type { QueuedComposerMessage } from "@/composer/actions";
import { ReviewDraftCommentSchema } from "@/review/state";
import { ReviewAttachmentSchema, TextAttachmentSchema } from "@/protocol/messages";
import { AttachmentMetadataSchema, UserComposerAttachmentSchema } from "@/stores/draft-store/state";

// Keep attachment references, never image bytes. A partially valid entry cannot
// be sent safely: dropping a review or a selection would change the instruction.
const Attachment: z.ZodType<ComposerAttachment> = z.union([
  UserComposerAttachmentSchema,
  z.strictObject({
    kind: z.literal("browser_element"),
    attachment: z.object({
      url: z.string(),
      selector: z.string(),
      tag: z.string(),
      text: z.string(),
      outerHTML: z.string(),
      computedStyles: z.record(z.string(), z.string()),
      boundingRect: z.object({
        x: z.number(),
        y: z.number(),
        width: z.number(),
        height: z.number(),
      }),
      reactSource: z
        .object({
          fileName: z.string().nullable(),
          lineNumber: z.number().nullable(),
          columnNumber: z.number().nullable(),
          componentName: z.string().nullable(),
        })
        .nullable(),
      parentChain: z.array(z.string()),
      children: z.array(z.string()),
      comment: z.string().optional(),
      screenshot: AttachmentMetadataSchema.optional(),
      formatted: z.string(),
    }),
  }),
  z.strictObject({
    kind: z.enum([
      "forge.change_request_comment",
      "forge.change_request_review",
      "forge.change_request_check",
      "github.pull_request_comment",
      "github.pull_request_review",
      "github.pull_request_check",
    ]),
    id: z.string(),
    title: z.string(),
    subtitle: z.string().optional(),
    text: z.string(),
    url: z.string().nullable().optional(),
  }),
  z.strictObject({
    kind: z.literal("review"),
    attachment: ReviewAttachmentSchema,
    reviewDraftKey: z.string(),
    draftComments: z.array(ReviewDraftCommentSchema),
    commentCount: z.number(),
  }),
  z.strictObject({
    kind: z.literal("chat_history"),
    id: z.string(),
    attachment: TextAttachmentSchema,
    source: z.object({
      serverId: z.string(),
      agentId: z.string(),
      boundaryMessageId: z.string().nullish(),
      boundaryCursor: z.object({ epoch: z.string(), seq: z.number() }).nullish(),
      itemCount: z.number(),
    }),
  }),
]);
const Queued = z.strictObject({
  id: z.string().min(1),
  text: z.string(),
  attachments: z.array(Attachment),
});
const Failed = z.strictObject({
  id: z.string().min(1),
  message: z.string(),
  attachments: z.array(Attachment),
  error: z.string().nullable(),
});
export type FailedMessage = z.infer<typeof Failed> & { sending?: boolean };
export interface Outbox {
  queuedMessages: Map<string, QueuedComposerMessage[]>;
  failedMessages: Map<string, FailedMessage[]>;
}
const prefix = "@byspace:outbox:v1:";

function decode<T>(value: unknown, schema: z.ZodType<T>): Map<string, T[]> {
  const rows = new Map<string, T[]>();
  if (!Array.isArray(value)) return rows;
  for (const pair of value) {
    if (!Array.isArray(pair) || typeof pair[0] !== "string" || !Array.isArray(pair[1])) continue;
    const items: T[] = [];
    for (const entry of pair[1]) {
      const parsed = schema.safeParse(entry);
      if (parsed.success) items.push(parsed.data);
    }
    if (items.length) rows.set(pair[0], items);
  }
  return rows;
}

// A browser tab owns its automatic drain. A shared localStorage queue would
// make every open tab send the same follow-up when the agent stops.
export function readOutbox(serverId: string): Outbox {
  try {
    const raw = globalThis.sessionStorage?.getItem(prefix + serverId);
    if (raw) {
      const value: unknown = JSON.parse(raw);
      if (Array.isArray(value))
        return {
          queuedMessages: decode(value[0], Queued),
          failedMessages: decode(value[1], Failed),
        };
    }
  } catch {
    /* Storage can be unavailable in private browsing. */
  }
  return { queuedMessages: new Map(), failedMessages: new Map() };
}

export function saveOutbox(serverId: string, state: Outbox): void {
  try {
    const queued = [...state.queuedMessages].filter(([, items]) => items.length);
    const failed = [...state.failedMessages]
      .filter(([, items]) => items.length)
      .map(([id, items]) => [id, items.map(({ sending: _sending, ...item }) => item)]);
    if (queued.length || failed.length)
      globalThis.sessionStorage?.setItem(prefix + serverId, JSON.stringify([queued, failed]));
    else globalThis.sessionStorage?.removeItem(prefix + serverId);
  } catch {
    // An older snapshot could replay a message that has already left the queue.
    try {
      globalThis.sessionStorage?.removeItem(prefix + serverId);
    } catch {
      // Private browsing can deny all access to storage.
    }
    console.warn("[Composer] Unable to save pending messages for reload");
  }
}

// Draft hydration can collect IndexedDB blobs before any Host has connected.
// Live sessions are already scanned in memory; read only the missing ones.
export function collectUnloadedOutboxImages(
  sessions: Readonly<Record<string, Outbox>>,
  ids: Set<string>,
): void {
  try {
    const storage = globalThis.sessionStorage;
    if (!storage) return;
    for (let i = 0; i < storage.length; i++) {
      const key = storage.key(i);
      if (!key?.startsWith(prefix)) continue;
      const serverId = key.slice(prefix.length);
      if (!Object.hasOwn(sessions, serverId)) collectOutboxImages(readOutbox(serverId), ids);
    }
  } catch {
    /* No stored references are accessible if browser storage is blocked. */
  }
}

export function collectOutboxImages(state: Outbox, ids: Set<string>): void {
  const collect = (items: readonly { attachments: ComposerAttachment[] }[]) => {
    for (const { attachments } of items) {
      for (const attachment of attachments) {
        if (attachment.kind === "image") ids.add(attachment.metadata.id);
        if (attachment.kind === "browser_element" && attachment.attachment.screenshot) {
          ids.add(attachment.attachment.screenshot.id);
        }
      }
    }
  };
  state.queuedMessages.forEach(collect);
  state.failedMessages.forEach(collect);
}
