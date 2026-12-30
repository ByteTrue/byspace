import { createContext, useContext, useMemo } from "react";
import { ExternalLink, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useCompactCloseRequest } from "@/app/use-compact-close-request";
import { FilePane } from "@/file-pane/pane";
import { AdaptiveModalSheet, SheetHeaderIconButton } from "@/widgets/adaptive-modal-sheet";
import { WorkspacePaneContent, type WorkspacePaneContentModel } from "./workspace-pane-content";
import { WorkspaceTabPresentationResolver } from "./workspace-tab-presentation";
import type { WorkspaceTabDescriptor } from "./workspace-tabs-types";
import type { WorkspaceTabTarget } from "@/workspace-tabs/model";

export type CompactPreviewTarget = Extract<
  WorkspaceTabTarget,
  { kind: "file" | "agent" | "provider_subagent" }
>;

export const CompactPreviewContext = createContext<{
  key: string;
  preview: CompactPreviewTarget | null;
  setPreview: (target: CompactPreviewTarget | null) => void;
} | null>(null);

const inactive = { preview: null, setPreview: undefined };
export function useCompactPreview(workspaceKey: string | null, focused: boolean) {
  const context = useContext(CompactPreviewContext);
  return focused && context?.key === workspaceKey ? context : inactive;
}

export function CompactWorkspacePreview({
  target,
  workspaceRoot,
  buildContent,
  onClose,
  onOpenTab,
}: {
  target: CompactPreviewTarget | null;
  workspaceRoot: string | null;
  buildContent: (input: { tab: WorkspaceTabDescriptor }) => WorkspacePaneContentModel;
  onClose: () => void;
  onOpenTab: () => void;
}) {
  const { t } = useTranslation();
  useCompactCloseRequest(!!target, onClose);
  const tab = useMemo(() => {
    if (!target) return null;
    const id = "preview:" + JSON.stringify(target);
    return { key: id, tabId: id, kind: target.kind, target };
  }, [target]);
  const makeHeader = (label: string) => ({
    title: label,
    actions: (
      <>
        <SheetHeaderIconButton label={t("workspace.openInTab")} onPress={onOpenTab}>
          <ExternalLink />
        </SheetHeaderIconButton>
        <SheetHeaderIconButton label={t("common.actions.close")} onPress={onClose}>
          <X />
        </SheetHeaderIconButton>
      </>
    ),
  });
  if (!tab || !target || !workspaceRoot) return null;
  const content = buildContent({ tab });
  const { serverId, workspaceId } = content.paneContextValue;
  return (
    <WorkspaceTabPresentationResolver serverId={serverId} workspaceId={workspaceId} tab={tab}>
      {({ label }) => {
        return (
          <AdaptiveModalSheet
            visible
            onClose={onClose}
            scrollable={false}
            testID="compact-workspace-preview"
            header={makeHeader(label)}
          >
            <div data-vaul-no-drag="" className="flex h-[65dvh] min-h-0 flex-col overflow-hidden">
              {target.kind === "file" ? (
                <FilePane
                  openFileInWorkspace={content.paneContextValue.openFileInWorkspace}
                  serverId={serverId}
                  workspaceRoot={workspaceRoot}
                  location={target}
                  navigationRevision={0}
                  readOnly
                />
              ) : (
                <WorkspacePaneContent content={content} isWorkspaceFocused isPaneFocused />
              )}
            </div>
          </AdaptiveModalSheet>
        );
      }}
    </WorkspaceTabPresentationResolver>
  );
}
