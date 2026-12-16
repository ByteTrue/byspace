import { createContext, useEffect, useState, type ReactNode } from "react";
import type { WorkspaceComposerAttachment } from "@/attachments/types";
import { useWorkspaceAttachmentsStore } from "@/attachments/workspace-attachments-store";
import { useReviewDraftComments } from "@/review/store";

export type ReviewBatch = Extract<WorkspaceComposerAttachment, { kind: "review" }>;
interface Delivery {
  workspaceKey: string;
  scopeKey: string;
  batch: ReviewBatch;
}

export const CompactReviewDelivery = createContext<((delivery: Delivery) => void) | null>(null);

export function agentReviewScope(workspaceScope: string, agentId: string) {
  return workspaceScope + ":review=" + encodeURIComponent(agentId);
}

// The Explorer sheet unmounts when it closes. Keep the selected snapshot alive outside it,
// and revoke it on acknowledgement or edit, using the same immutable versions as clearReview.
export function CompactReviewProvider({
  workspaceKey,
  children,
}: {
  workspaceKey?: string;
  children: ReactNode;
}) {
  const [delivery, setDelivery] = useState<Delivery | null>(null);
  const comments = useReviewDraftComments(delivery?.batch.reviewDraftKey ?? "");
  if (
    delivery &&
    (delivery.workspaceKey !== workspaceKey ||
      !delivery.batch.draftComments.every((comment) => comments.includes(comment)))
  )
    setDelivery(null);
  useEffect(() => {
    if (!delivery) return;
    const { scopeKey, batch } = delivery;
    useWorkspaceAttachmentsStore.getState().addWorkspaceAttachment({ scopeKey, attachment: batch });
    return () => {
      const { attachmentsByScope, setWorkspaceAttachments } =
        useWorkspaceAttachmentsStore.getState();
      const current = attachmentsByScope[scopeKey];
      if (current?.includes(batch))
        setWorkspaceAttachments({
          scopeKey,
          attachments: current.filter((item) => item !== batch),
        });
    };
  }, [delivery]);
  return (
    <CompactReviewDelivery.Provider value={setDelivery}>{children}</CompactReviewDelivery.Provider>
  );
}
