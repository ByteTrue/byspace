import type { ComposerAttachment } from "@/attachments/types";
import { useSessionStore } from "@/stores/session-store";
import { generateMessageId } from "@/types/stream";

// A reload before acknowledgement leaves no way to distinguish a dropped send
// from a lost reply. Restore that snapshot for manual review, never auto-send it.
export async function trackOutboxSend(
  serverId: string,
  agentId: string,
  message: string,
  attachments: ComposerAttachment[],
  send: () => Promise<void>,
): Promise<void> {
  const id = generateMessageId();
  const update = useSessionStore.getState().updateFailedMessages;
  update(serverId, agentId, (items) => [
    ...items,
    { id, message, attachments, error: null, sending: true },
  ]);
  try {
    await send();
  } finally {
    update(serverId, agentId, (items) => items.filter((item) => item.id !== id));
  }
}
