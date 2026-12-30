import type { ProviderSwitch } from "@/protocol/messages";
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
  providerSwitch?: ProviderSwitch,
  queueAdmission = false,
): Promise<void> {
  const update = useSessionStore.getState().updateFailedMessages;
  // Retrying replaces the review item in place. A reload while retrying must
  // recover one unconfirmed send with the same ID, never a second copy.
  const sending = {
    ...(queueAdmission ? { queueAdmission: true } : {}),
    id,
    message,
    attachments,
    providerSwitch,
    error: null,
    sending: true,
  };
  update(serverId, agentId, (items) => {
    const index = items.findIndex((item) => item.id === id);
    return index === -1 ? [...items, sending] : items.with(index, sending);
  });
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
