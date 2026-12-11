// Port of archive/expo-app:packages/app/src/screens/workspace/workspace-header-menu.tsx: the workspace "..."
// menu in the header, and its phone version that also creates agents and terminals.
import {
  Copy,
  Ellipsis,
  Import as ImportIcon,
  Settings,
  SquarePen,
  SquareTerminal,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { keepFocusElsewhere } from "@/platform/menu-focus";

const COPY_ICON = <Copy />;
const IMPORT_ICON = <ImportIcon />;
const SETTINGS_ICON = <Settings />;
const NEW_AGENT_ICON = <SquarePen />;
const NEW_TERMINAL_ICON = <SquareTerminal size={16} />;

export interface WorkspaceHeaderWorkspaceActions {
  currentBranchName: string | null;
  showWorkspaceSetup: boolean;
  importAgentDisabled: boolean;
  copyPathDisabled: boolean;
  onOpenImportSheet: () => void;
  onCopyWorkspacePath: () => void;
  onCopyBranchName: () => void;
  onOpenSetupTab: () => void;
}

function WorkspaceHeaderWorkspaceActionItems({
  currentBranchName,
  showWorkspaceSetup,
  importAgentDisabled,
  copyPathDisabled,
  onOpenImportSheet,
  onCopyWorkspacePath,
  onCopyBranchName,
  onOpenSetupTab,
}: WorkspaceHeaderWorkspaceActions) {
  const { t } = useTranslation();
  return (
    <>
      <DropdownMenuItem
        data-testid="workspace-header-copy-path"
        disabled={copyPathDisabled}
        onSelect={onCopyWorkspacePath}
      >
        {COPY_ICON}
        {t("workspace.header.actions.copyPath")}
      </DropdownMenuItem>
      {currentBranchName ? (
        <DropdownMenuItem
          data-testid="workspace-header-copy-branch-name"
          onSelect={onCopyBranchName}
        >
          {COPY_ICON}
          {t("workspace.header.actions.copyBranchName")}
        </DropdownMenuItem>
      ) : null}
      <DropdownMenuItem
        data-testid="workspace-header-import-agent"
        disabled={importAgentDisabled}
        onSelect={onOpenImportSheet}
      >
        {IMPORT_ICON}
        {t("workspace.header.actions.importSession")}
      </DropdownMenuItem>
      {showWorkspaceSetup ? (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuItem data-testid="workspace-header-show-setup" onSelect={onOpenSetupTab}>
            {SETTINGS_ICON}
            {t("workspace.header.actions.showSetup")}
          </DropdownMenuItem>
        </>
      ) : null}
    </>
  );
}

function HeaderMenuTrigger() {
  const { t } = useTranslation();
  return (
    <DropdownMenuTrigger asChild>
      <Button
        variant="ghost"
        size="icon-sm"
        data-testid="workspace-header-menu-trigger"
        aria-label={t("workspace.header.actions.workspaceActions")}
      >
        <Ellipsis className="text-muted-foreground" />
      </Button>
    </DropdownMenuTrigger>
  );
}

export function WorkspaceHeaderMenuDesktop(props: WorkspaceHeaderWorkspaceActions) {
  return (
    <DropdownMenu>
      <HeaderMenuTrigger />
      <DropdownMenuContent
        align="start"
        data-testid="workspace-header-menu"
        className="w-[220px]"
        onCloseAutoFocus={keepFocusElsewhere}
      >
        <WorkspaceHeaderWorkspaceActionItems {...props} />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export interface WorkspaceHeaderMenuMobileProps extends WorkspaceHeaderWorkspaceActions {
  createTerminalDisabled: boolean;
  onCreateDraftTab: () => void;
  onCreateTerminal: () => void;
}

export function WorkspaceHeaderMenuMobile({
  createTerminalDisabled,
  onCreateDraftTab,
  onCreateTerminal,
  ...workspaceActions
}: WorkspaceHeaderMenuMobileProps) {
  const { t } = useTranslation();
  return (
    <DropdownMenu>
      <HeaderMenuTrigger />
      <DropdownMenuContent
        align="start"
        data-testid="workspace-header-menu"
        className="w-[220px]"
        onCloseAutoFocus={keepFocusElsewhere}
      >
        <DropdownMenuItem data-testid="workspace-header-new-agent" onSelect={onCreateDraftTab}>
          {NEW_AGENT_ICON}
          {t("workspace.header.actions.newAgent")}
        </DropdownMenuItem>
        <WorkspaceHeaderWorkspaceActionItems {...workspaceActions} />
        <DropdownMenuSeparator />
        <DropdownMenuItem
          data-testid="workspace-header-new-terminal"
          disabled={createTerminalDisabled}
          onSelect={onCreateTerminal}
        >
          {NEW_TERMINAL_ICON}
          {t("workspace.header.actions.newTerminal")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
