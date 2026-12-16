import { useContext } from "react";
import { MessageSquarePlus } from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  buildDraftWorkspaceAttachmentScopeKey,
  buildWorkspaceAttachmentScopeKey,
} from "@/attachments/workspace-attachments-store";
import { CompactReviewDelivery, agentReviewScope, type ReviewBatch } from "./compact-delivery";
import {
  WorkspaceTabOptionRow,
  WorkspaceTabPresentationResolver,
} from "@/screens/workspace/workspace-tab-presentation";
import { usePanelStore } from "@/stores/panel-store";
import { collectAllTabs, useWorkspaceLayoutStore } from "@/stores/workspace-layout-store";
import { Button } from "@/ui/button";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
} from "@/ui/dropdown-menu";
import { buildWorkspaceTabPersistenceKey, type WorkspaceTab } from "@/workspace-tabs/model";

interface RecipientMenuProps {
  serverId: string;
  workspaceId: string;
  batch: ReviewBatch;
  disabled: boolean;
}

export function CompactReviewRecipients({
  serverId,
  workspaceId,
  batch,
  disabled,
}: RecipientMenuProps) {
  const { t } = useTranslation();
  const deliver = useContext(CompactReviewDelivery);
  const workspaceKey = buildWorkspaceTabPersistenceKey({ serverId, workspaceId });
  const layout = useWorkspaceLayoutStore((state) =>
    workspaceKey ? state.layoutByWorkspace[workspaceKey] : undefined,
  );
  if (!workspaceKey || !layout || !deliver) return null;
  function attach({ tabId, target }: WorkspaceTab) {
    if (!workspaceKey || !deliver || (target.kind !== "agent" && target.kind !== "draft")) return;
    const workspaceScope = buildWorkspaceAttachmentScopeKey({
      serverId,
      workspaceId,
      cwd: batch.attachment.cwd,
    });
    const scopeKey =
      target.kind === "agent"
        ? agentReviewScope(workspaceScope, target.agentId)
        : buildDraftWorkspaceAttachmentScopeKey(target.draftId);
    deliver({ workspaceKey, scopeKey, batch });
    useWorkspaceLayoutStore.getState().focusTab(workspaceKey, tabId);
    usePanelStore.getState().showMobileAgent();
  }
  const chats = collectAllTabs(layout.root)
    .filter(({ target }) => target.kind === "agent" || target.kind === "draft")
    .map((tab) => ({
      descriptor: { ...tab, key: tab.tabId, kind: tab.target.kind },
      select: () => attach(tab),
    }));
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          size="lg"
          variant="secondary"
          aria-label={t("review.attach", { count: batch.commentCount })}
          disabled={disabled}
        >
          <MessageSquarePlus />
          {batch.commentCount}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-64">
        <DropdownMenuLabel>
          {t(chats.length ? "review.chooseAgent" : "review.noAgent")}
        </DropdownMenuLabel>
        {chats.map(({ descriptor, select }) => (
          <WorkspaceTabPresentationResolver
            key={descriptor.tabId}
            tab={descriptor}
            serverId={serverId}
            workspaceId={workspaceId}
          >
            {(presentation) => (
              <DropdownMenuItem
                className="min-h-9"
                aria-label={presentation.label}
                onSelect={select}
              >
                <WorkspaceTabOptionRow presentation={presentation} selected={false} />
              </DropdownMenuItem>
            )}
          </WorkspaceTabPresentationResolver>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
