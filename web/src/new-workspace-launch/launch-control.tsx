import { Button } from "@/ui/button";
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
  const [open, setOpen] = useState(false);
  const [tooltipOpen, setTooltipOpen] = useState(false);
  const isChat = target.kind === "chat";
  const triggerLabel = isChat ? t("newWorkspace.launch.chat") : t("newWorkspace.launch.terminal");
  const selectChat = useCallback(() => onChange({ kind: "chat" }), [onChange]);
  const selectTerminal = useCallback(() => onChange({ kind: "terminal" }), [onChange]);

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <Tooltip delayDuration={300} open={tooltipOpen && !open} onOpenChange={setTooltipOpen}>
        <TooltipTrigger asChild>
          <span className="flex min-w-0">
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="sm"
                data-testid="new-workspace-launch-trigger"
                disabled={disabled}
                aria-label={t("newWorkspace.tooltips.launch")}
                className={badgeClassName}
              >
                {isChat ? chatIcon : terminalIcon}
                <span className="min-w-0 shrink truncate">{triggerLabel}</span>
                <ChevronDown data-icon="inline-end" />
              </Button>
            </DropdownMenuTrigger>
          </span>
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
