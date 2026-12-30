import { Button } from "@/ui/button";
import {
  CompactWorkspaceValue,
  COMPACT_WORKSPACE_FIELD,
} from "@/new-workspace-launch/field-trigger";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, MessageCircle, SquareTerminal } from "lucide-react";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { ICON_SIZE } from "@/styles/theme";
import type { LaunchTarget } from "@/create-agent-preferences/preferences";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { keepFocusElsewhere } from "@/platform/menu-focus";

const chatIcon = <MessageCircle size={ICON_SIZE.sm} className="text-muted-foreground" />;
const terminalIcon = <SquareTerminal size={ICON_SIZE.sm} className="text-muted-foreground" />;

export interface LaunchControlProps {
  target: LaunchTarget;
  onChange: (target: LaunchTarget) => void;
  disabled?: boolean;
  badgeClassName: string;
}

export function LaunchControl({
  target,
  onChange,
  disabled = false,
  badgeClassName,
}: LaunchControlProps) {
  const { t } = useTranslation();
  const isCompact = useIsCompactFormFactor();
  const [open, setOpen] = useState(false);
  const [tooltipOpen, setTooltipOpen] = useState(false);
  const isChat = target.kind === "chat";
  const triggerLabel = isChat ? t("newWorkspace.launch.chat") : t("newWorkspace.launch.terminal");
  const selectChat = useCallback(() => onChange({ kind: "chat" }), [onChange]);
  const selectTerminal = useCallback(() => onChange({ kind: "terminal" }), [onChange]);

  const value = (
    <>
      {isChat ? chatIcon : terminalIcon}
      <span className="min-w-0 flex-1 truncate text-left">{triggerLabel}</span>
    </>
  );
  const triggerContent = isCompact ? (
    <CompactWorkspaceValue label={t("newWorkspace.launch.title")}>{value}</CompactWorkspaceValue>
  ) : (
    value
  );
  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <Tooltip open={tooltipOpen && !open} onOpenChange={setTooltipOpen}>
        <TooltipTrigger asChild>
          <DropdownMenuTrigger asChild>
            <Button
              id="new-workspace-launch"
              variant="ghost"
              size={isCompact ? "lg" : "sm"}
              data-testid="new-workspace-launch-trigger"
              disabled={disabled}
              aria-label={t("newWorkspace.tooltips.launch")}
              className={isCompact ? COMPACT_WORKSPACE_FIELD : badgeClassName}
            >
              {triggerContent}
              <ChevronDown data-icon="inline-end" />
            </Button>
          </DropdownMenuTrigger>
        </TooltipTrigger>
        <TooltipContent side="top" align="center">
          {t("newWorkspace.tooltips.launch")}
        </TooltipContent>
      </Tooltip>
      <DropdownMenuContent
        align="end"
        sideOffset={8}
        data-testid="new-workspace-launch-menu"
        onCloseAutoFocus={keepFocusElsewhere}
      >
        <DropdownMenuCheckboxItem
          checked={isChat}
          data-testid="new-workspace-launch-option-chat"
          onSelect={selectChat}
        >
          {chatIcon}
          {t("newWorkspace.launch.chat")}
        </DropdownMenuCheckboxItem>
        <DropdownMenuCheckboxItem
          checked={!isChat}
          data-testid="new-workspace-launch-option-terminal"
          onSelect={selectTerminal}
        >
          {terminalIcon}
          {t("newWorkspace.launch.terminal")}
        </DropdownMenuCheckboxItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
