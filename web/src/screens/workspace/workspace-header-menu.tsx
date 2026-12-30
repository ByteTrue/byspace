import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from "react";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { WorkspaceHeaderArchive } from "@/screens/workspace/workspace-header-archive";
import type { CompactWorkspaceActionQueue } from "@/screens/workspace/compact-action-queue";
import type { WorkspaceScriptControls } from "@/screens/workspace/workspace-scripts-button";
import {
  Archive,
  RotateCcw,
  ChevronRight,
  Copy,
  Ellipsis,
  Import as ImportIcon,
  Settings,
  Play,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { RecoveryMenu, useRecovery } from "@/workspace-tabs/recovery";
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
const CloseActionsContext = createContext<((action: () => void) => void) | null>(null);

function HeaderActionItem({
  onSelect,
  disabled,
  children,
  ...props
}: {
  onSelect: () => void;
  disabled?: boolean;
  children: ReactNode;
  "data-testid": string;
}) {
  const closeActions = useContext(CloseActionsContext);
  const select = useCallback(() => {
    if (closeActions) closeActions(onSelect);
    else onSelect();
  }, [closeActions, onSelect]);
  if (!closeActions)
    return (
      <DropdownMenuItem {...props} onSelect={onSelect} disabled={disabled}>
        {children}
      </DropdownMenuItem>
    );
  return (
    <Button
      {...props}
      variant="ghost"
      size="lg"
      className="w-full justify-start"
      onClick={select}
      disabled={disabled}
    >
      {children}
    </Button>
  );
}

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
      <HeaderActionItem
        data-testid="workspace-header-copy-path"
        disabled={copyPathDisabled}
        onSelect={onCopyWorkspacePath}
      >
        {COPY_ICON}
        {t("workspace.header.actions.copyPath")}
      </HeaderActionItem>
      {currentBranchName ? (
        <HeaderActionItem
          data-testid="workspace-header-copy-branch-name"
          onSelect={onCopyBranchName}
        >
          {COPY_ICON}
          {t("workspace.header.actions.copyBranchName")}
        </HeaderActionItem>
      ) : null}
      <HeaderActionItem
        data-testid="workspace-header-import-agent"
        disabled={importAgentDisabled}
        onSelect={onOpenImportSheet}
      >
        {IMPORT_ICON}
        {t("workspace.header.actions.importSession")}
      </HeaderActionItem>
      {showWorkspaceSetup ? (
        <>
          <DropdownMenuSeparator />
          <HeaderActionItem data-testid="workspace-header-show-setup" onSelect={onOpenSetupTab}>
            {SETTINGS_ICON}
            {t("workspace.header.actions.showSetup")}
          </HeaderActionItem>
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
        <DropdownMenuSeparator />
        <RecoveryMenu surface="header" />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export interface WorkspaceHeaderMenuMobileProps extends WorkspaceHeaderWorkspaceActions {
  actionQueue: CompactWorkspaceActionQueue;
  scriptControls: WorkspaceScriptControls;
  normalizedServerId: string;
  normalizedWorkspaceId: string;
}

export function WorkspaceHeaderMenuMobile({
  actionQueue,
  scriptControls,
  normalizedServerId,
  normalizedWorkspaceId,
  ...workspaceActions
}: WorkspaceHeaderMenuMobileProps) {
  const { t } = useTranslation();
  const [page, setPage] = useState<"closed" | "actions" | "scripts" | "archived">("closed");
  const recovery = useRecovery(page !== "closed");
  const close = useCallback(() => {
    actionQueue.cancel();
    setPage("closed");
  }, [actionQueue]);
  const selectAction = useCallback(
    (action: () => void) => {
      actionQueue.enqueue(action);
      setPage("closed");
    },
    [actionQueue],
  );
  const { renderContent, hasScripts } = scriptControls;
  const openActions = useCallback(() => setPage("actions"), []);
  const openScripts = useCallback(() => setPage("scripts"), []);
  const defaultTitle =
    page === "scripts"
      ? t("workspace.scripts.title")
      : t("workspace.header.actions.workspaceActions");
  const openArchives = useCallback(() => setPage("archived"), []);
  const chooseAgent = (id: string) => () => selectAction(() => recovery.open(id));
  const header = useMemo<SheetHeader>(
    () => ({
      title: page === "archived" ? t("workspace.tabs.actions.archivedAgents") : defaultTitle,
      back: page === "scripts" || page === "archived" ? { onPress: openActions } : undefined,
      actions: (
        <Button
          variant="ghost"
          size="icon-lg"
          aria-label={t("common.actions.close")}
          onClick={close}
        >
          <X />
        </Button>
      ),
    }),
    [page, openActions, close, t, defaultTitle],
  );
  return (
    <>
      <Button
        variant="ghost"
        size="icon-lg"
        data-testid="workspace-header-menu-trigger"
        aria-label={t("workspace.header.actions.workspaceActions")}
        onClick={openActions}
      >
        <Ellipsis className="text-muted-foreground" />
      </Button>
      <AdaptiveModalSheet
        header={header}
        visible={page !== "closed"}
        onClose={close}
        onDismiss={actionQueue.complete}
        testID="workspace-header-menu"
        contentClassName="gap-1"
      >
        {page === "archived" ? (
          <>
            {recovery.agents.map((agent) => (
              <Button
                variant="ghost"
                size="lg"
                key={agent.id}
                className="w-full justify-start"
                data-testid={`workspace-archived-agent-${agent.id}`}
                onClick={chooseAgent(agent.id)}
              >
                <span className="truncate">{agent.title || agent.id}</span>
              </Button>
            ))}
            {recovery.hasMore ? (
              <Button variant="ghost" onClick={recovery.loadMore} disabled={recovery.isLoadingMore}>
                {t("sessions.actions.loadMore")}
              </Button>
            ) : null}
            {!recovery.available ? (
              <span className="text-muted-foreground">
                {recovery.error
                  ? t("common.errors.daemonConnectionUnavailable")
                  : t("sessions.empty")}
              </span>
            ) : null}
          </>
        ) : null}
        {page === "scripts" ? (
          <div className="flex flex-col gap-2" data-testid="workspace-scripts-menu">
            {renderContent(close)}
          </div>
        ) : null}
        {page === "actions" ? (
          <CloseActionsContext value={selectAction}>
            <WorkspaceHeaderWorkspaceActionItems {...workspaceActions} />
            <HeaderActionItem
              data-testid="workspace-header-reopen-closed-tab"
              disabled={!recovery.canReopen}
              onSelect={recovery.reopen}
            >
              <RotateCcw />
              {t("workspace.tabs.actions.reopenClosedTab")}
            </HeaderActionItem>
            <Button
              variant="ghost"
              size="lg"
              className="w-full justify-start"
              disabled={!recovery.available}
              data-testid="workspace-header-archived-agents"
              onClick={openArchives}
            >
              <Archive />
              {t("workspace.tabs.actions.archivedAgents")}
              <ChevronRight className="ml-auto" />
            </Button>
            {hasScripts ? (
              <Button
                variant="ghost"
                size="lg"
                className="w-full justify-start"
                onClick={openScripts}
                data-testid="workspace-header-scripts"
              >
                <Play />
                {t("workspace.scripts.title")}
              </Button>
            ) : null}
            <WorkspaceHeaderArchive
              serverId={normalizedServerId}
              workspaceId={normalizedWorkspaceId}
              disabled={workspaceActions.copyPathDisabled}
              onClose={close}
            />
          </CloseActionsContext>
        ) : null}
      </AdaptiveModalSheet>
    </>
  );
}
