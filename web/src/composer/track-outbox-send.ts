import type { ComposerAttachment } from "@/attachments/types";
import { useSessionStore } from "@/stores/session-store";
import { DeliveryUnconfirmedError } from "@/daemon/delivery-error";

// Keep the same ID through storage, transport, acknowledgement and manual retry.
export async function trackOutboxSend(
  serverId: string,
  agentId: string,
  message: string,
  attachments: ComposerAttachment[],
  id: string,
  send: () => Promise<void>,
): Promise<void> {
  const update = useSessionStore.getState().updateFailedMessages;
  update(serverId, agentId, (items) => [
    ...items,
    { id, message, attachments, error: null, sending: true },
  ]);
  try {
    await send();
  } catch (error) {
    if (error instanceof DeliveryUnconfirmedError) {
      update(serverId, agentId, (items) =>
        items.map((item) => (item.id === id ? { ...item, sending: false } : item)),
      );
    } else {
      update(serverId, agentId, (items) => items.filter((item) => item.id !== id));
    }
    throw error;
  }
  update(serverId, agentId, (items) => items.filter((item) => item.id !== id));
}
