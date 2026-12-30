import { type ReactElement, type ReactNode } from "react";
import { useIsCompactFormFactor } from "@/constants/layout";
import { Sheet, SheetTrigger, SheetContent, SheetTitle } from "@/ui/sheet";
import { HoverCard, HoverCardTrigger, HoverCardContent } from "@/ui/hover-card";
import { HOVER_OPEN_DELAY_MS, HOVER_CARD_CLOSE_DELAY_MS } from "@/widgets/hover-timing";

export function UsageDetails({
  title,
  children: [trigger, ...details],
}: {
  title: string;
  children: [ReactElement, ...ReactNode[]];
}) {
  const compact = useIsCompactFormFactor();
  const body = (
    <div data-testid="usage-details" className="flex min-w-52 flex-col gap-2 text-sm tabular-nums">
      {details}
    </div>
  );
  if (compact || window.matchMedia("(pointer: coarse)").matches)
    return (
      <Sheet>
        <SheetTrigger asChild>{trigger}</SheetTrigger>
        <SheetContent
          side="bottom"
          aria-describedby={undefined}
          className="max-h-[85dvh] overflow-y-auto rounded-t-xl p-4 pb-[max(1rem,env(safe-area-inset-bottom))]"
        >
          <SheetTitle>{title}</SheetTitle>
          {body}
        </SheetContent>
      </Sheet>
    );
  return (
    <HoverCard openDelay={HOVER_OPEN_DELAY_MS} closeDelay={HOVER_CARD_CLOSE_DELAY_MS}>
      <HoverCardTrigger asChild>{trigger}</HoverCardTrigger>
      <HoverCardContent
        side="top"
        collisionPadding={12}
        className="max-h-[min(65dvh,var(--radix-hover-card-content-available-height))] overflow-y-auto"
      >
        <div className="mb-2 font-medium">{title}</div>
        {body}
      </HoverCardContent>
    </HoverCard>
  );
}
