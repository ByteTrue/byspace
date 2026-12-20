import {
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type PointerEvent,
} from "react";
import { OutlineListPopover } from "@/agent-stream/chat-outline/outline-list";
import {
  promptTickMagnification,
  type ActivePromptSource,
  type ChatOutlinePrompt,
} from "@/agent-stream/chat-outline/model";
import { cn } from "cn";

const RAIL_WIDTH = 36;
const SLOT_HEIGHT = 8;
const MIN_PANEL_WIDTH = 918;
const MAX_TICKS = 24;
const CAPPED_RAIL_HEIGHT = MAX_TICKS * SLOT_HEIGHT;
const LIST_CLOSE_GRACE_MS = 160;
const RAIL_STYLE = { width: RAIL_WIDTH };
const CAPPED_RAIL_STYLE = {
  ...RAIL_STYLE,
  height: CAPPED_RAIL_HEIGHT,
  marginTop: -CAPPED_RAIL_HEIGHT / 2,
};
const SLOT_STYLE = { width: RAIL_WIDTH, flexBasis: SLOT_HEIGHT };
const CAPPED_SLOT_STYLE = { ...SLOT_STYLE, height: SLOT_HEIGHT, flexShrink: 0 };

interface TickModel {
  index: number;
  seq: number;
  label: string;
  preview: string;
  isActive: boolean;
  hasAttention: boolean;
  magnification: number;
}

function buildTickModels(input: {
  activeSeq: number | null;
  activeTick: number | null;
  attentionIndex: number | null;
  isLong: boolean;
  prefersReducedMotion: boolean;
  prompts: ChatOutlinePrompt[];
}): TickModel[] {
  const tickCount = input.isLong ? MAX_TICKS : input.prompts.length;
  return Array.from({ length: tickCount }, (_, index) => createTickModel(input, index));
}

function createTickModel(
  input: {
    activeSeq: number | null;
    activeTick: number | null;
    attentionIndex: number | null;
    isLong: boolean;
    prefersReducedMotion: boolean;
    prompts: ChatOutlinePrompt[];
  },
  index: number,
): TickModel {
  const range = input.isLong ? resolveRange(index, input.prompts.length) : null;
  const prompt = input.prompts[range?.start ?? index];
  const isActive = input.isLong ? index === input.activeTick : prompt?.seq === input.activeSeq;
  const hasAttention = index === input.attentionIndex;
  const distance = input.attentionIndex === null ? null : index - input.attentionIndex;
  const label = buildTickLabel(
    input.prompts.length,
    input.isLong,
    index,
    range,
    prompt?.preview ?? "",
  );
  return {
    index,
    seq: input.isLong ? index : (prompt?.seq ?? index),
    label,
    preview: prompt?.preview ?? "",
    isActive,
    hasAttention,
    magnification:
      input.prefersReducedMotion || distance === null ? 0 : promptTickMagnification(distance),
  };
}

function buildTickLabel(
  promptCount: number,
  isLong: boolean,
  index: number,
  range: { start: number; end: number } | null,
  preview: string,
): string {
  if (!isLong) return `${index + 1} of ${promptCount}: ${preview}`;
  return `Prompts ${(range?.start ?? 0) + 1}–${range?.end ?? 0} of ${promptCount}: ${preview}`;
}

function pillColorClass(hasAttention: boolean, isActive: boolean): string {
  if (hasAttention) return "bg-foreground";
  return isActive ? "bg-muted-foreground" : "bg-input";
}

function resolveRange(tickIndex: number, promptCount: number) {
  const start = Math.floor((tickIndex * promptCount) / MAX_TICKS);
  const end = Math.floor(((tickIndex + 1) * promptCount) / MAX_TICKS);
  return { start, end };
}

function resolveActiveTick(activeIndex: number, promptCount: number): number | null {
  if (activeIndex < 0 || activeIndex >= promptCount) return null;
  const tick = Math.floor(((activeIndex + 1) * MAX_TICKS - 1) / promptCount);
  return Math.max(0, Math.min(MAX_TICKS - 1, tick));
}

function usePrefersReducedMotion() {
  const [reduced, setReduced] = useState(
    () => window.matchMedia("(prefers-reduced-motion: reduce)").matches,
  );
  useEffect(() => {
    const query = window.matchMedia("(prefers-reduced-motion: reduce)");
    const update = () => setReduced(query.matches);
    query.addEventListener("change", update);
    return () => query.removeEventListener("change", update);
  }, []);
  return reduced;
}

export interface ChatOutlineRailProps {
  prompts: ChatOutlinePrompt[];
  activePrompt: ActivePromptSource;
  onJumpToPrompt: (seq: number) => void;
}

export const ChatOutlineRail = memo(function ChatOutlineRail({
  prompts,
  activePrompt,
  onJumpToPrompt,
}: ChatOutlineRailProps) {
  const [hoveredIndex, setHoveredIndex] = useState<number | null>(null);
  const [focusedIndex, setFocusedIndex] = useState<number | null>(null);
  const [hoveredTick, setHoveredTick] = useState<number | null>(null);
  const [isListOpen, setIsListOpen] = useState(false);
  const [isFollowing, setIsFollowing] = useState(true);
  const [isPanelNarrow, setIsPanelNarrow] = useState(true);
  const activeSeq = useSyncExternalStore(activePrompt.subscribe, activePrompt.getActiveSeq);
  const prefersReducedMotion = usePrefersReducedMotion();
  const measureRef = useRef<HTMLDivElement | null>(null);
  const railRef = useRef<HTMLDivElement | null>(null);
  const closeTimer = useRef<number | null>(null);
  const shortHoverTimer = useRef<number | null>(null);
  const isLong = prompts.length > MAX_TICKS;

  useEffect(() => {
    const node = measureRef.current;
    if (!node) return;
    const update = () => setIsPanelNarrow(node.getBoundingClientRect().width < MIN_PANEL_WIDTH);
    update();
    const observer = new ResizeObserver(update);
    observer.observe(node);
    return () => observer.disconnect();
  }, [prompts.length]);

  const clearCloseTimer = useCallback(() => {
    if (closeTimer.current !== null) window.clearTimeout(closeTimer.current);
    closeTimer.current = null;
  }, []);
  const dismissList = useCallback(() => {
    clearCloseTimer();
    setIsListOpen(false);
    setHoveredTick(null);
    setIsFollowing(true);
  }, [clearCloseTimer]);
  const scheduleClose = useCallback(() => {
    clearCloseTimer();
    closeTimer.current = window.setTimeout(dismissList, LIST_CLOSE_GRACE_MS);
  }, [clearCloseTimer, dismissList]);
  useEffect(
    () => () => {
      clearCloseTimer();
      if (shortHoverTimer.current !== null) window.clearTimeout(shortHoverTimer.current);
    },
    [clearCloseTimer],
  );

  const handleRailPointerMove = useCallback(
    (event: PointerEvent<HTMLDivElement>) => {
      if (!isLong || event.pointerType === "touch") return;
      const rect = event.currentTarget.getBoundingClientRect();
      const ratio = (event.clientY - rect.top) / rect.height;
      const tick = Math.max(0, Math.min(MAX_TICKS - 1, Math.floor(ratio * MAX_TICKS)));
      setHoveredTick(tick);
      setIsListOpen(true);
      setIsFollowing(true);
      clearCloseTimer();
    },
    [clearCloseTimer, isLong],
  );
  const handleShortHover = useCallback((index: number) => {
    if (shortHoverTimer.current !== null) window.clearTimeout(shortHoverTimer.current);
    shortHoverTimer.current = window.setTimeout(() => {
      shortHoverTimer.current = null;
      setHoveredIndex(index);
    }, 120);
  }, []);
  const handleShortLeave = useCallback(() => {
    if (shortHoverTimer.current !== null) window.clearTimeout(shortHoverTimer.current);
    shortHoverTimer.current = null;
    setHoveredIndex(null);
  }, []);
  const handleShortPointerMove = useCallback(
    (event: PointerEvent<HTMLDivElement>) => {
      if (event.pointerType === "touch") return;
      const rect = event.currentTarget.getBoundingClientRect();
      const ratio = (event.clientY - rect.top) / rect.height;
      const index = Math.max(0, Math.min(prompts.length - 1, Math.floor(ratio * prompts.length)));
      handleShortHover(index);
    },
    [handleShortHover, prompts.length],
  );
  const handleLongHover = useCallback(
    (index: number) => {
      if (!isLong) return;
      setHoveredTick(index);
      setIsListOpen(true);
      setIsFollowing(true);
      clearCloseTimer();
    },
    [clearCloseTimer, isLong],
  );
  const handleFocusChange = useCallback((index: number, focused: boolean) => {
    setFocusedIndex((current) => {
      if (focused) return index;
      return current === index ? null : current;
    });
  }, []);
  const handleListEnter = useCallback(() => {
    clearCloseTimer();
    setIsFollowing(false);
  }, [clearCloseTimer]);
  const handleListLeave = useCallback(() => scheduleClose(), [scheduleClose]);
  const handleSelectPrompt = useCallback(
    (seq: number) => {
      onJumpToPrompt(seq);
      dismissList();
    },
    [dismissList, onJumpToPrompt],
  );
  const handleTickPress = useCallback(
    (index: number) => {
      handleFocusChange(index, false);
      if (isLong) {
        const range = resolveRange(index, prompts.length);
        let targetIndex = Math.floor((range.start + range.end - 1) / 2);
        if (index === 0) targetIndex = 0;
        if (index === MAX_TICKS - 1) targetIndex = prompts.length - 1;
        const target = prompts[targetIndex];
        if (target) onJumpToPrompt(target.seq);
        dismissList();
        return;
      }
      const target = prompts[index];
      if (target) onJumpToPrompt(target.seq);
    },
    [dismissList, handleFocusChange, isLong, onJumpToPrompt, prompts],
  );

  const promptIndexBySeq = useMemo(() => {
    const map = new Map<number, number>();
    prompts.forEach((prompt, index) => map.set(prompt.seq, index));
    return map;
  }, [prompts]);
  const activeIndex = activeSeq === null ? -1 : (promptIndexBySeq.get(activeSeq) ?? -1);
  const activeTick = isLong ? resolveActiveTick(activeIndex, prompts.length) : null;
  const hoveredRange =
    isLong && hoveredTick !== null ? resolveRange(hoveredTick, prompts.length) : null;
  const attentionIndex = isLong ? hoveredTick : (hoveredIndex ?? focusedIndex);
  const tickModels = useMemo(
    () =>
      buildTickModels({
        activeSeq,
        activeTick,
        attentionIndex,
        isLong,
        prefersReducedMotion,
        prompts,
      }),
    [activeSeq, activeTick, attentionIndex, isLong, prefersReducedMotion, prompts],
  );

  if (prompts.length < 2) return null;
  return (
    <div ref={measureRef} className="pointer-events-none absolute inset-0">
      {!isPanelNarrow ? (
        <div
          ref={railRef}
          role="tablist"
          data-testid="chat-outline-rail"
          className={cn(
            "pointer-events-auto absolute left-2 z-[2] flex flex-col items-center justify-center",
            isLong ? "top-1/2" : "top-[10%] bottom-[10%]",
          )}
          style={isLong ? CAPPED_RAIL_STYLE : RAIL_STYLE}
          onPointerMove={isLong ? handleRailPointerMove : handleShortPointerMove}
          onPointerEnter={isLong ? handleRailPointerMove : undefined}
          onPointerLeave={isLong ? scheduleClose : handleShortLeave}
        >
          {tickModels.map((tick) => (
            <ChatOutlineTick
              key={tick.seq}
              tick={tick}
              isLong={isLong}
              onHover={isLong ? handleLongHover : handleShortHover}
              onFocusChange={handleFocusChange}
              onPress={handleTickPress}
            />
          ))}
        </div>
      ) : null}
      {isLong && isListOpen && railRef.current ? (
        <OutlineListPopover
          prompts={prompts}
          activePromptIndex={activeIndex}
          hoveredRange={hoveredRange}
          isFollowing={isFollowing}
          anchorRail={railRef.current}
          onSelectPrompt={handleSelectPrompt}
          onDismiss={dismissList}
          onPointerEnter={handleListEnter}
          onPointerLeave={handleListLeave}
        />
      ) : null}
    </div>
  );
});

const ChatOutlineTick = memo(function ChatOutlineTick({
  tick,
  isLong,
  onHover,
  onFocusChange,
  onPress,
}: {
  tick: TickModel;
  isLong: boolean;
  onHover: (index: number) => void;
  onFocusChange: (index: number, focused: boolean) => void;
  onPress: (index: number) => void;
}) {
  const { index, seq, label, preview, isActive, hasAttention, magnification } = tick;
  const pillStyle = useMemo(() => {
    const restingWidth = isActive ? 18 : 10;
    return {
      width: restingWidth + magnification * (26 - restingWidth),
      height: 2 + magnification * 2,
    };
  }, [isActive, magnification]);
  const handlePointerEnter = useCallback(() => onHover(index), [index, onHover]);
  const handleFocus = useCallback(() => onFocusChange(index, true), [index, onFocusChange]);
  const handleBlur = useCallback(() => onFocusChange(index, false), [index, onFocusChange]);
  const handlePress = useCallback(() => onPress(index), [index, onPress]);
  const handleHover = handlePointerEnter;
  const slotStyle = isLong ? CAPPED_SLOT_STYLE : SLOT_STYLE;
  return (
    <div
      className="relative flex shrink items-center justify-center"
      style={slotStyle}
      onPointerEnter={handleHover}
    >
      <button
        type="button"
        role="tab"
        aria-selected={isActive}
        aria-label={label}
        data-testid={isLong ? `chat-outline-range-tick-${index}` : `chat-outline-tick-${seq}`}
        onClick={handlePress}
        onFocus={isLong ? undefined : handleFocus}
        onBlur={isLong ? undefined : handleBlur}
        className="flex size-full items-center justify-start rounded-md pl-1"
      >
        <span
          className={cn(
            "rounded-full transition-[width,height,background-color] duration-[140ms] ease-out",
            pillColorClass(hasAttention, isActive),
          )}
          style={pillStyle}
        />
      </button>
      {!isLong && hasAttention ? (
        <div
          data-testid="chat-outline-preview"
          className="pointer-events-none absolute left-10 top-1/2 flex h-12 w-[260px] -translate-y-1/2 flex-col justify-center rounded-lg border bg-muted px-3 shadow-md"
        >
          <span className="line-clamp-2 text-xs text-foreground">{preview}</span>
        </div>
      ) : null}
    </div>
  );
});
