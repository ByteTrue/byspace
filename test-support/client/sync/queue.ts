import type { QueuedAgentMessagePayload } from "@getpaseo/protocol/messages";
import { AgentQueueCollection } from "@getpaseo/protocol/sync/resources";
import { createMemoryCollectionBackend } from "./memory-collection.js";

export type PersistedQueuedMessage = Pick<
  QueuedAgentMessagePayload,
  "id" | "seq" | "enqueuedAt" | "text" | "held" | "state"
> & {
  recipientId: string;
  attachments: [];
  source: null;
  unarchive: boolean;
  clearPendingPermissions: boolean;
  urgency: null;
};

export function createAgentQueueBackend({
  agentMessages,
}: {
  agentMessages: {
    list(): Promise<{ held: boolean; items: PersistedQueuedMessage[] }>;
    onChange(fn: (agentId: string) => void): () => void;
  };
}) {
  return createMemoryCollectionBackend({
    resource: AgentQueueCollection,
    read: async () => {
      const { held: queueHeld, items } = await agentMessages.list();
      return {
        items: items.map(
          ({ id, seq, enqueuedAt, text, held, state }): QueuedAgentMessagePayload => ({
            id,
            seq,
            enqueuedAt,
            text,
            held,
            state,
            sender: { kind: "user" },
          }),
        ),
        meta: { held: queueHeld },
      };
    },
    onChange: (notify) => agentMessages.onChange((agentId) => notify({ agentId })),
  });
}
