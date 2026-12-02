import {
  Copy,
  Download,
  ExternalLink,
  FolderOpen,
  FolderSearch,
  type LucideIcon,
} from "lucide-react";
import { Fragment } from "react";
import { useTranslation } from "react-i18next";
import { ContextMenuItem, ContextMenuSeparator } from "@/ui/context-menu";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/ui/dropdown-menu";
import type { ShortcutKey } from "@/utils/format-shortcut";
import { Shortcut } from "@/widgets/shortcut";
import type { WorkspaceFileAction, WorkspaceFileActionId } from "./internal/commands";

const ACTION_ICONS: Record<WorkspaceFileActionId, LucideIcon> = {
  "reveal-in-files": FolderSearch,
  "reveal-in-file-manager": FolderOpen,
  "open-in-default-app": ExternalLink,
  download: Download,
  "copy-path": Copy,
  "copy-relative-path": Copy,
};

export function WorkspaceFileActionItems({
  actions,
  revealTargetName,
  testIDBase,
  surface = "context",
  shortcuts,
}: {
  actions: readonly WorkspaceFileAction[];
  revealTargetName?: string | null;
  testIDBase?: string;
  surface?: "context" | "dropdown";
  shortcuts?: Partial<Record<WorkspaceFileActionId, ShortcutKey[] | undefined>>;
}) {
  const { t } = useTranslation();
  const Item = surface === "dropdown" ? DropdownMenuItem : ContextMenuItem;
  const Separator = surface === "dropdown" ? DropdownMenuSeparator : ContextMenuSeparator;

  function labelFor(id: WorkspaceFileActionId): string {
    switch (id) {
      case "reveal-in-files":
        return t("workspace.fileActions.revealInFiles");
      case "reveal-in-file-manager":
        return revealTargetName
          ? t("workspace.fileActions.revealInTarget", { target: revealTargetName })
          : t("workspace.fileActions.revealInFileManager");
      case "open-in-default-app":
        return t("workspace.fileActions.openInDefaultApp");
      case "download":
        return t("workspace.fileActions.download");
      case "copy-path":
        return t("workspace.fileActions.copyPath");
      case "copy-relative-path":
        return t("workspace.fileActions.copyRelativePath");
    }
  }

  return (
    <>
      {actions.map((action, index) => {
        const Icon = ACTION_ICONS[action.id];
        const shortcut = shortcuts?.[action.id];
        const startsCopySection = action.id === "copy-path" && index > 0;
        const testID = testIDBase ? `${testIDBase}-${action.id}` : undefined;
        return (
          <Fragment key={action.id}>
            {startsCopySection ? <Separator /> : null}
            <Item onSelect={action.run} data-testid={testID}>
              <Icon className="size-3.5" />
              {labelFor(action.id)}
              {shortcut ? <Shortcut keys={shortcut} /> : null}
            </Item>
          </Fragment>
        );
      })}
    </>
  );
}
