import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type FocusEvent,
  type PointerEvent,
  type ReactElement,
  type ReactNode,
} from "react";
import { useIsCompactFormFactor } from "@/constants/layout";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@/ui/hover-card";
import { HOVER_CARD_CLOSE_DELAY_MS, HOVER_OPEN_DELAY_MS } from "./hover-timing";
import { cn } from "cn";

const InfoHoverCardTriggerContext = createContext<(active: boolean) => void>(() => {});

function preventFocusOpen(event: FocusEvent) {
  event.preventDefault();
}

/**
 * Information worth a popover card, rather than an icon button's short name.
 * Compose with InfoHoverCardTrigger and InfoHoverCardContent.
 */
export function InfoHoverCard({
  disabled = false,
  open: controlledOpen,
  onOpenChange,
  children,
}: {
  disabled?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  children: ReactNode;
}) {
  const isCompact = useIsCompactFormFactor();
  const triggerActive = useRef(false);
  const [uncontrolledOpen, setUncontrolledOpen] = useState(false);
  const handleOpenChange = useCallback(
    (next: boolean) => {
      // A press or unmount can precede Radix’s delayed open callback.
      if (next && !triggerActive.current) return;
      const visible = next && !disabled && !isCompact;
      setUncontrolledOpen(visible);
      onOpenChange?.(visible);
    },
    [disabled, isCompact, onOpenChange],
  );
  const setTriggerActive = useCallback(
    (active: boolean) => {
      triggerActive.current = active;
      if (!active) handleOpenChange(false);
    },
    [handleOpenChange],
  );
  const open = controlledOpen ?? uncontrolledOpen;
  const isOpen = useMemo(() => open && !disabled && !isCompact, [disabled, isCompact, open]);
  return (
    <InfoHoverCardTriggerContext.Provider value={setTriggerActive}>
      <HoverCard
        open={isOpen}
        onOpenChange={handleOpenChange}
        openDelay={HOVER_OPEN_DELAY_MS}
        closeDelay={HOVER_CARD_CLOSE_DELAY_MS}
      >
        {children}
      </HoverCard>
    </InfoHoverCardTriggerContext.Provider>
  );
}

export function InfoHoverCardTrigger({ children }: { children: ReactElement }) {
  const setTriggerActive = useContext(InfoHoverCardTriggerContext);
  const close = useCallback(() => setTriggerActive(false), [setTriggerActive]);
  const onPointerEnter = useCallback(
    (event: PointerEvent<HTMLElement>) => {
      if (event.pointerType !== "touch" && !event.buttons) setTriggerActive(true);
    },
    [setTriggerActive],
  );
  const closeRef = useRef(close);
  useEffect(() => {
    closeRef.current = close;
  }, [close]);
  const previousTrigger = useRef<HTMLAnchorElement | null>(null);
  const triggerRef = useCallback((node: HTMLAnchorElement | null) => {
    // Composed menu/drag triggers can replace their DOM node when open changes.
    if (!node && previousTrigger.current && !previousTrigger.current.isConnected) {
      closeRef.current();
    }
    previousTrigger.current = node;
  }, []);
  const onPointerDown = useCallback(
    (event: PointerEvent<HTMLElement>) => {
      if (event.pointerType === "mouse") close();
    },
    [close],
  );
  return (
    <HoverCardTrigger
      asChild
      ref={triggerRef}
      onFocus={preventFocusOpen}
      onPointerEnter={onPointerEnter}
      onPointerDown={onPointerDown}
    >
      {children}
    </HoverCardTrigger>
  );
}

export function InfoHoverCardContent({
  className,
  collisionPadding = 8,
  readOnly = false,
  ...props
}: ComponentProps<typeof HoverCardContent> & { readOnly?: boolean }) {
  return (
    <HoverCardContent
      collisionPadding={collisionPadding}
      data-info-hover-card-read-only={readOnly ? "" : undefined}
      className={cn(
        "w-fit max-w-[min(90vw,480px)] break-words p-2.5 text-sm leading-[1.4]",
        className,
      )}
      data-testid="info-hover-card"
      {...props}
    />
  );
}
