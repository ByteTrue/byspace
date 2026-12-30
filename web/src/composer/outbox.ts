import { z } from "zod";
import type { ComposerAttachment } from "@/attachments/types";
import type { QueuedComposerMessage } from "@/composer/actions";
import { ReviewDraftCommentSchema } from "@/stores/review-draft-state";
import {
  ReviewAttachmentSchema,
  TextAttachmentSchema,
  normalizeTextAttachment,
} from "@/protocol/agent-attachments";
import { ProviderSwitchSchema } from "@/protocol/messages";
import { AttachmentMetadataSchema, UserComposerAttachmentSchema } from "@/stores/draft-store/state";

// Keep attachment references, never image bytes. A partially valid entry cannot
// be sent safely: dropping a review or a selection would change the instruction.
const StoredTextAttachmentSchema = TextAttachmentSchema.transform(normalizeTextAttachment);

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
    attachment: StoredTextAttachmentSchema,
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
  providerSwitch: ProviderSwitchSchema.optional(),
  held: z.boolean().optional(),
  id: z.string().min(1),
  text: z.string(),
  attachments: z.array(Attachment),
});
const Failed = z.strictObject({
  queueAdmission: z.boolean().optional(),
  providerSwitch: ProviderSwitchSchema.optional(),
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

// Automatic draining belongs to sessionStorage. A durable copy can only become a
// manual review item after losing the tab. Each message owns a separate key so
// saving one tab's queue cannot overwrite another tab's work.
const recoveryPrefix = "@byspace:recovery:v1:";
const recoveryRow = z.object({ serverId: z.string(), agentId: z.string(), item: Failed });
const owned = new Map<string, Set<string>>();
function recoveryKey(serverId: string, agentId: string, id: string) {
  return recoveryPrefix + JSON.stringify([serverId, agentId, id]);
}
function* recoveryRows() {
  const storage = globalThis.localStorage;
  if (!storage) return;
  // Removal while iterating must not skip the following row.
  for (let i = storage.length - 1; i >= 0; i--) {
    const key = storage.key(i);
    if (!key?.startsWith(recoveryPrefix)) continue;
    try {
      const row = recoveryRow.safeParse(JSON.parse(storage.getItem(key) ?? "null"));
      if (row.success && key === recoveryKey(row.data.serverId, row.data.agentId, row.data.item.id))
        yield { key, ...row.data };
    } catch {
      /* Ignore a single corrupt row. */
    }
  }
}
function saveRecovery(serverId: string, state: Outbox) {
  const resolved = new Set<string>();
  try {
    const storage = globalThis.localStorage;
    if (!storage) return resolved;
    const previous = owned.get(serverId) ?? new Set<string>();
    const next = new Map<string, string>();
    function remember(agentId: string, item: FailedMessage) {
      next.set(
        recoveryKey(serverId, agentId, item.id),
        JSON.stringify({ serverId, agentId, item }),
      );
    }
    for (const [agentId, items] of state.queuedMessages)
      for (const { id, text, attachments, providerSwitch } of items) {
        remember(agentId, { id, message: text, attachments, providerSwitch, error: null });
      }
    for (const [agentId, items] of state.failedMessages)
      for (const { sending: _sending, ...item } of items) {
        remember(agentId, item);
      }
    for (const key of previous) if (!next.has(key)) storage.removeItem(key);
    for (const [key, value] of next) {
      // Another tab can already have resolved a restored row. An unrelated
      // local edit should not resurrect that row in persistent storage.
      const old = storage.getItem(key);
      if (old === null && previous.has(key)) {
        resolved.add(key);
        continue;
      }
      if (old !== value) storage.setItem(key, value);
    }
    owned.set(serverId, new Set(next.keys()));
  } catch {
    /* The session copy remains usable when persistent storage is full. */
  }
  return resolved;
}

export function clearOutbox(serverId: string) {
  saveOutbox(serverId, { queuedMessages: new Map(), failedMessages: new Map() });
  try {
    for (const row of recoveryRows())
      if (row.serverId === serverId) globalThis.localStorage.removeItem(row.key);
  } catch {
    /* Storage may be disabled. */
  }
  owned.delete(serverId);
}

export function readOutbox(serverId: string): Outbox {
  const state: Outbox = { queuedMessages: new Map(), failedMessages: new Map() };
  try {
    const raw = globalThis.sessionStorage?.getItem(prefix + serverId);
    if (raw) {
      const value: unknown = JSON.parse(raw);
      if (Array.isArray(value)) {
        state.queuedMessages = decode(value[0], Queued);
        state.failedMessages = decode(value[1], Failed);
      }
    }
  } catch {
    /* Fall back to manual recovery. */
  }
  try {
    const keys = new Set<string>();
    for (const row of recoveryRows()) {
      if (row.serverId !== serverId) continue;
      keys.add(row.key);
      const failed = state.failedMessages.get(row.agentId) ?? [];
      if (
        state.queuedMessages.get(row.agentId)?.some((item) => item.id === row.item.id) ||
        failed.some((item) => item.id === row.item.id)
      )
        continue;
      state.failedMessages.set(row.agentId, [...failed, row.item]);
    }
    owned.set(serverId, keys);
  } catch {
    /* Persistent storage can be disabled independently. */
  }
  return state;
}

export function saveOutbox(serverId: string, state: Outbox): void {
  const resolved = saveRecovery(serverId, state);
  try {
    const queued = [...state.queuedMessages].filter(([, items]) => items.length);
    const failed = [...state.failedMessages]
      .map(([agentId, items]): [string, FailedMessage[]] => [
        agentId,
        items.filter((item) => !resolved.has(recoveryKey(serverId, agentId, item.id))),
      ])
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
    for (const row of recoveryRows())
      collectOutboxImages(
        { queuedMessages: new Map(), failedMessages: new Map([[row.agentId, [row.item]]]) },
        ids,
      );
  } catch {
    /* Persistent storage is optional. */
  }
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
