import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type UIEvent,
} from "react";
import { createPortal } from "react-dom";
import { Button } from "@/ui/button";
import type { ChatOutlinePrompt } from "@/agent-stream/chat-outline/model";

const ROW_HEIGHT = 28;
const PADDING_Y = 8;
const LIST_WIDTH = 320;
const LIST_HEIGHT = 324;
const VIEWPORT_MARGIN = 8;
const OVERSCAN = 5;

export interface OutlineListPopoverProps {
  prompts: readonly ChatOutlinePrompt[];
  activePromptIndex: number;
  hoveredRange: { start: number; end: number } | null;
  isFollowing: boolean;
  anchorRail: HTMLElement | null;
  onSelectPrompt: (seq: number) => void;
  onDismiss: () => void;
  onPointerEnter: () => void;
  onPointerLeave: () => void;
}

interface OutlineListRowProps {
  prompt: ChatOutlinePrompt;
  index: number;
  isActive: boolean;
  isInRange: boolean;
  onSelectPrompt: (seq: number) => void;
}

const OutlineListRow = memo(function OutlineListRow({
  prompt,
  index,
  isActive,
  isInRange,
  onSelectPrompt,
}: OutlineListRowProps) {
  const topStyle = useMemo(() => ({ top: index * ROW_HEIGHT }), [index]);
  const handleClick = useCallback(() => onSelectPrompt(prompt.seq), [onSelectPrompt, prompt.seq]);
  let textClass = "text-muted-foreground hover:bg-accent/60 hover:text-foreground";
  if (isActive) textClass = "font-semibold text-foreground";
  else if (isInRange) textClass = "text-foreground";
  return (
    <Button
      type="button"
      variant="ghost"
      role="option"
      aria-selected={isActive}
      data-testid={`chat-outline-list-prompt-${prompt.seq}`}
      onClick={handleClick}
      className={`absolute left-0 flex h-7 w-full items-center gap-3 rounded-none px-3 text-left text-sm transition-colors ${textClass}`}
      style={topStyle}
    >
      <span className="min-w-0 flex-1 truncate">{prompt.preview}</span>
      <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{prompt.seq}</span>
    </Button>
  );
});

export const OutlineListPopover = memo(function OutlineListPopover({
  prompts,
  activePromptIndex,
  hoveredRange,
  isFollowing,
  anchorRail,
  onSelectPrompt,
  onDismiss,
  onPointerEnter,
  onPointerLeave,
}: OutlineListPopoverProps) {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const [scrollTop, setScrollTop] = useState(0);
  const [position, setPosition] = useState({ left: -1000, top: 0, height: LIST_HEIGHT });
  const initialScrollDone = useRef(false);

  const measure = useCallback(() => {
    if (!anchorRail) return;
    const rail = anchorRail.getBoundingClientRect();
    const parent = anchorRail.parentElement?.getBoundingClientRect();
    const viewportTop = parent?.top ?? 0;
    const viewportBottom = parent?.bottom ?? window.innerHeight;
    const height = Math.min(
      LIST_HEIGHT,
      Math.max(ROW_HEIGHT + PADDING_Y * 2, viewportBottom - viewportTop - VIEWPORT_MARGIN * 2),
    );
    const top = Math.max(
      viewportTop + VIEWPORT_MARGIN,
      Math.min(viewportBottom - height - VIEWPORT_MARGIN, rail.top + rail.height / 2 - height / 2),
    );
    const left = Math.min(rail.right + 8, window.innerWidth - LIST_WIDTH - VIEWPORT_MARGIN);
    setPosition({ left, top, height });
  }, [anchorRail]);

  useLayoutEffect(() => {
    measure();
    window.addEventListener("resize", measure);
    const observer = new ResizeObserver(measure);
    if (anchorRail) observer.observe(anchorRail);
    if (anchorRail?.parentElement) observer.observe(anchorRail.parentElement);
    return () => {
      window.removeEventListener("resize", measure);
      observer.disconnect();
    };
  }, [anchorRail, measure]);

  useEffect(() => {
    if (initialScrollDone.current || !scrollRef.current) return;
    initialScrollDone.current = true;
    const target = hoveredRange
      ? (hoveredRange.start + hoveredRange.end - 1) / 2
      : activePromptIndex;
    scrollRef.current.scrollTop = Math.max(
      0,
      PADDING_Y + (target + 0.5) * ROW_HEIGHT - position.height / 2,
    );
    setScrollTop(scrollRef.current.scrollTop);
  }, [activePromptIndex, hoveredRange, position.height]);

  useEffect(() => {
    const scroller = scrollRef.current;
    if (!scroller || !isFollowing || !hoveredRange) return;
    const target = (hoveredRange.start + hoveredRange.end - 1) / 2;
    const nextScrollTop = Math.max(
      0,
      PADDING_Y + (target + 0.5) * ROW_HEIGHT - position.height / 2,
    );
    scroller.scrollTo({ top: nextScrollTop, behavior: "smooth" });
  }, [hoveredRange, isFollowing, position.height]);

  useEffect(() => {
    const outside = (event: globalThis.PointerEvent) => {
      const target = event.target;
      if (!(target instanceof Node)) return;
      if (anchorRail?.contains(target) || scrollRef.current?.parentElement?.contains(target))
        return;
      onDismiss();
    };
    const escape = (event: KeyboardEvent) => {
      if (event.key === "Escape") onDismiss();
    };
    document.addEventListener("pointerdown", outside, true);
    document.addEventListener("keydown", escape);
    return () => {
      document.removeEventListener("pointerdown", outside, true);
      document.removeEventListener("keydown", escape);
    };
  }, [anchorRail, onDismiss]);

  const totalHeight = prompts.length * ROW_HEIGHT + PADDING_Y * 2;
  const start = Math.max(0, Math.floor((scrollTop - PADDING_Y) / ROW_HEIGHT) - OVERSCAN);
  const end = Math.min(
    prompts.length,
    Math.ceil((scrollTop + position.height - PADDING_Y) / ROW_HEIGHT) + OVERSCAN,
  );
  const rows = useMemo(() => {
    const output = [];
    for (let index = start; index < end; index += 1) {
      const prompt = prompts[index];
      if (!prompt) continue;
      const inRange =
        hoveredRange !== null && index >= hoveredRange.start && index < hoveredRange.end;
      output.push(
        <OutlineListRow
          key={prompt.seq}
          prompt={prompt}
          index={index}
          isActive={index === activePromptIndex}
          isInRange={inRange}
          onSelectPrompt={onSelectPrompt}
        />,
      );
    }
    return output;
  }, [activePromptIndex, end, hoveredRange, onSelectPrompt, prompts, start]);

  const handleScroll = useCallback((event: UIEvent<HTMLDivElement>) => {
    setScrollTop(event.currentTarget.scrollTop);
  }, []);

  const positionStyle = useMemo(
    () => ({ left: position.left, top: position.top, width: LIST_WIDTH, height: position.height }),
    [position.height, position.left, position.top],
  );
  const contentHeightStyle = useMemo(
    () => ({ height: totalHeight, marginBlock: PADDING_Y }),
    [totalHeight],
  );
  const content = (
    <div
      data-testid="chat-outline-list"
      role="listbox"
      aria-label="Conversation prompts"
      onPointerEnter={onPointerEnter}
      onPointerLeave={onPointerLeave}
      className="fixed z-[100] overflow-hidden rounded-xl border border-border bg-popover shadow-lg"
      style={positionStyle}
    >
      <div
        ref={scrollRef}
        data-testid="chat-outline-list-scroll"
        className="size-full overflow-y-auto overscroll-contain"
        onScroll={handleScroll}
      >
        <div className="relative" style={contentHeightStyle}>
          {rows}
        </div>
      </div>
    </div>
  );

  return typeof document === "undefined" ? null : createPortal(content, document.body);
});
