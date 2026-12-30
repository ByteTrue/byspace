import type { ProviderSwitch } from "@/protocol/messages";
import { useCallback, useEffect, useRef, useState } from "react";
import { persistAttachmentFromDataUrl } from "@/attachments/service";
import type { ComposerAttachment, UserComposerAttachment } from "@/attachments/types";
import { encodeImages } from "@/attachments/encode-images";

import type { AgentClient } from "@/daemon/daemon-connection";
import { splitComposerAttachmentsForSubmit } from "./attachments/submit";
import { trackOutboxSend } from "./track-outbox-send";
import { generateMessageId } from "@/timeline/stream";
import { DeliveryUnconfirmedError } from "@/daemon/delivery-error";
import { useSessionStore } from "@/stores/session-store";
import { i18n } from "@/i18n/i18next";

type Snapshot = Awaited<ReturnType<AgentClient["listAgentQueue"]>>;
export type SharedRow = Snapshot["items"][number];

// List is a scoped snapshot. Keep at most one read in flight for a visible
// composer and discard late results from a previous connection or Agent.
export function useSharedQueue(serverId: string, agentId: string, client: AgentClient | null) {
  const [pending, setPending] = useState<ReadonlySet<string>>(new Set());
  const [failure, setError] = useState<string | null>(null);
  const session = useRef<object | null>(null);
  const container = useRef<HTMLDivElement>(null);
  const [view, setView] = useState<{
    client: AgentClient;
    agentId: string;
    queue: Snapshot | null;
  }>();
  const refresh = useRef<() => void>(() => {});
  useEffect(() => {
    const generation = {};
    session.current = generation;
    setError(null);
    setPending(new Set());
    const node = container.current;
    if (!node || !client) {
      setView(undefined);
      return;
    }
    let visible = false,
      closed = false,
      busy = false,
      again = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function read() {
      clearTimeout(timer);
      if (closed || !visible || document.hidden || !client) return;
      if (busy) {
        again = true;
        return;
      }
      busy = true;
      const queue = await client.listAgentQueue(agentId).catch(() => null);
      busy = false;
      if (closed) return;
      setView((previous) =>
        previous?.client === client &&
        previous.agentId === agentId &&
        previous.queue?.revision === queue?.revision &&
        previous.queue?.held === queue?.held
          ? previous
          : { client, agentId, queue },
      );
      const interval = queue ? 1500 : 5000;
      timer = setTimeout(read, again ? 0 : interval);
      again = false;
    }
    const observer = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting;
      void read();
    });
    observer.observe(node);
    document.addEventListener("visibilitychange", read);
    refresh.current = read;
    return () => {
      session.current = null;
      closed = true;
      observer.disconnect();
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", read);
    };
  }, [agentId, client]);
  const queue = view?.client === client && view?.agentId === agentId ? view.queue : undefined;
  const admissions = useRef(Promise.resolve());
  const admit = useCallback(
    (message: string, attachments: ComposerAttachment[], providerSwitch?: ProviderSwitch) => {
      const id = generateMessageId();
      // Preserve the order in which frames leave this device. A missing ACK
      // must not prevent the next draft from reaching the Host.
      const generation = session.current;
      const prepared = admissions.current.then(async () => {
        if (!client) throw new Error(i18n.t("workspace.terminal.hostDisconnected"));
        const wire = splitComposerAttachmentsForSubmit(attachments);
        const images = await encodeImages(wire.images);
        if ((images?.length ?? 0) !== wire.images.length)
          throw new Error(i18n.t("composer.errors.missingImages"));
        if (!generation || generation !== session.current)
          throw new Error(i18n.t("workspace.terminal.hostDisconnected"));
        return { images, attachments: wire.attachments, providerSwitch };
      });
      admissions.current = prepared.then(
        () => undefined,
        () => undefined,
      );
      void trackOutboxSend(
        serverId,
        agentId,
        message,
        attachments,
        id,
        async () => {
          const payload = await prepared;
          if (!client) throw new Error(i18n.t("workspace.terminal.hostDisconnected"));
          await client.admitQueuedMessage(agentId, id, message, payload);
        },
        providerSwitch,
        true,
      )
        .catch((error: unknown) => {
          if (error instanceof DeliveryUnconfirmedError) return;
          useSessionStore.getState().updateFailedMessages(serverId, agentId, (items) => [
            ...items,
            {
              id,
              message,
              providerSwitch,
              attachments,
              error:
                error instanceof Error ? error.message : i18n.t("composer.errors.failedToSend"),
            },
          ]);
        })
        .finally(() => refresh.current());
    },
    [agentId, client, serverId],
  );
  const act = useCallback(
    async (
      id: string,
      operation: (agent: AgentClient, current: () => boolean) => Promise<void>,
    ) => {
      if (!client) return;
      const generation = session.current;
      const current = () => generation !== null && session.current === generation;
      setPending((ids) => new Set(ids).add(id));
      setError(null);
      try {
        await operation(client, current);
      } catch {
        if (current()) setError(i18n.t("composer.attachments.queueChanged"));
      } finally {
        if (current()) {
          setPending((ids) => {
            const next = new Set(ids);
            next.delete(id);
            return next;
          });
          refresh.current();
        }
      }
    },
    [client],
  );
  return {
    container,
    queue,
    admit,
    refresh,
    act,
    pending,
    error: failure,
    dismiss: () => setError(null),
  };
}

export async function restoreQueueAttachments(
  row: Awaited<ReturnType<AgentClient["withdrawQueuedMessage"]>>,
) {
  const attachments: UserComposerAttachment[] = [];
  for (const image of row.images ?? []) {
    const metadata = await persistAttachmentFromDataUrl({
      dataUrl: `data:${image.mimeType};base64,${image.data}`,
      mimeType: image.mimeType,
    });
    attachments.push({ kind: "image", metadata });
  }
  for (const attachment of row.attachments ?? []) {
    if (attachment.type !== "uploaded_file") throw new Error("Unsupported queue attachment");
    attachments.push({ kind: "file", attachment });
  }
  return attachments;
}
