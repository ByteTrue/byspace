import {
  useCallback,
  useState,
  type ComponentProps,
  type PointerEvent,
  type ReactNode,
} from "react";
import type { ShortcutKey } from "@/utils/format-shortcut";
import { Button } from "@/ui/button";
import { useIsCompactFormFactor } from "@/constants/layout";
import { Shortcut } from "@/widgets/shortcut";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";

/** shadcn's ghost icon Button with a Tooltip naming it and its shortcut (sidebar header and footer). */
export function SidebarIconButton({
  label,
  shortcutKeys,
  tooltipSide = "bottom",
  onPointerEnter,
  onPointerLeave,
  children,
  ...props
}: ComponentProps<"button"> & {
  label: string;
  shortcutKeys?: ShortcutKey[][] | null;
  tooltipSide?: "top" | "bottom";
  children: ReactNode;
}) {
  const isCompact = useIsCompactFormFactor();
  const [tooltipOpen, setTooltipOpen] = useState(false);
  const [hovered, setHovered] = useState(false);
  // A menu this button opens covers the same spot; its tooltip stays away while the menu is up.
  const menuOpen = (props as { "data-state"?: string })["data-state"] === "open";
  const handlePointerEnter = useCallback(
    (event: PointerEvent<HTMLButtonElement>) => {
      if (event.pointerType === "mouse") setHovered(true);
      onPointerEnter?.(event);
    },
    [onPointerEnter],
  );
  const handlePointerLeave = useCallback(
    (event: PointerEvent<HTMLButtonElement>) => {
      setHovered(false);
      onPointerLeave?.(event);
    },
    [onPointerLeave],
  );
  return (
    <Tooltip open={tooltipOpen && hovered && !menuOpen} onOpenChange={setTooltipOpen}>
      <TooltipTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size={isCompact ? "icon-lg" : "icon-sm"}
          aria-label={label}
          onPointerEnter={handlePointerEnter}
          onPointerLeave={handlePointerLeave}
          {...props}
        >
          {children}
        </Button>
      </TooltipTrigger>
      <TooltipContent side={tooltipSide}>
        {label}
        {shortcutKeys ? <Shortcut chord={shortcutKeys} /> : null}
      </TooltipContent>
    </Tooltip>
  );
}
