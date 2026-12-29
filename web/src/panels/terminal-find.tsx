import { ChevronDown, ChevronUp, X } from "lucide-react";
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type RefObject,
} from "react";
import { useTranslation } from "react-i18next";
import { isImeComposingKeyboardEvent } from "@/keyboard/ime";
import { hasActiveWebOverlay } from "@/lib/overlay-root";
import { getShortcutOs } from "@/lib/shortcut-platform";
import {
  TERMINAL_FIND_LIMIT,
  type TerminalFindDirection,
} from "@/terminal/runtime/terminal-emulator-runtime";
import { Button } from "@/ui/button";
import { useStableEvent } from "@/lib/use-stable-event";
import { Input } from "@/ui/input";
import type { TerminalEmulatorHandle } from "./terminal-emulator";

const emptyResult = { resultIndex: -1, resultCount: 0 };

interface TerminalFindProps {
  ref: RefObject<HTMLDivElement | null>;
  terminal: RefObject<TerminalEmulatorHandle | null>;
  active: boolean;
}

function reserved(event: KeyboardEvent) {
  return event.defaultPrevented || isImeComposingKeyboardEvent(event) || hasActiveWebOverlay();
}

export function TerminalFind({ ref, terminal, active }: TerminalFindProps) {
  const { t } = useTranslation();
  const input = useRef<HTMLInputElement>(null);
  const [result, setResult] = useState<typeof emptyResult | null>(null);
  const open = result !== null;
  const focusInput = useStableEvent(() => {
    if (input.current) terminal.current?.focusFind(input.current);
  });

  useLayoutEffect(() => {
    if (open) focusInput();
  }, [open, focusInput]);

  const close = useStableEvent(() => {
    terminal.current?.clearFind();
    setResult(null);
    terminal.current?.focusFind(null);
  });

  useEffect(() => {
    if (!active) return;
    // Intercept before xterm can translate Ctrl+F into a shell key.
    function handleShortcut(event: KeyboardEvent) {
      const target = event.target;
      const inTerminal = target instanceof HTMLElement && target.closest(".xterm");
      const dismiss = open && inTerminal && event.key === "Escape";
      if (dismiss) {
        if (reserved(event)) return;
        event.preventDefault();
        event.stopPropagation();
        close();
        return;
      }
      const findKey = event.key.toLowerCase() === "f" && !event.altKey && !event.shiftKey;
      if (!findKey) return;
      const mac = getShortcutOs() === "mac";
      const platformModifier = event.metaKey === mac && event.ctrlKey !== mac;
      if (!platformModifier) return;
      if (reserved(event)) return;
      const otherEditor =
        target instanceof HTMLElement &&
        target !== input.current &&
        target.closest("input,textarea,[contenteditable=true]") &&
        !inTerminal;
      if (otherEditor) return;
      event.preventDefault();
      event.stopPropagation();
      if (input.current) {
        terminal.current?.focusFind(input.current);
        input.current.select();
      } else setResult(emptyResult);
    }
    document.addEventListener("keydown", handleShortcut, true);
    return () => document.removeEventListener("keydown", handleShortcut, true);
  }, [active, close, open, terminal]);

  function clear() {
    terminal.current?.clearFind();
    setResult(emptyResult);
  }
  function search(direction: TerminalFindDirection) {
    const query = input.current?.value;
    if (!query) return clear();
    terminal.current?.find({ query, direction, onResult: setResult });
  }
  const onChange = useStableEvent(() => search("incremental"));
  const previous = useStableEvent(() => search("previous"));
  const next = useStableEvent(() => search("next"));
  const handleKeyDown = useStableEvent((event: ReactKeyboardEvent) => {
    if (reserved(event.nativeEvent)) return;
    const navigate = event.key === "Enter" && event.target === input.current;
    if (event.key === "Escape") close();
    else if (navigate) {
      if (event.shiftKey) previous();
      else next();
    } else return;
    event.preventDefault();
    event.stopPropagation();
  });
  if (!result) return null;
  const showPosition = result.resultIndex >= 0 || !result.resultCount;
  const position = `${result.resultIndex + 1}/`;
  const limited = result.resultCount === TERMINAL_FIND_LIMIT;
  return (
    <div
      ref={ref}
      className="absolute top-2 right-2 z-2 flex max-w-[calc(100%-1rem)] items-center gap-1 rounded-lg border bg-popover p-1 text-popover-foreground shadow-md"
      onPointerDownCapture={focusInput}
      onKeyDown={handleKeyDown}
    >
      <Input
        ref={input}
        className="w-40"
        aria-label={t("workspace.terminal.find")}
        placeholder={t("workspace.terminal.find")}
        onChange={onChange}
      />
      <output className="w-24 shrink-0 text-right text-xs whitespace-nowrap tabular-nums">
        {showPosition ? position : ""}
        {result.resultCount}
        {limited ? "+" : ""}
      </output>
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label={t("workspace.terminal.findPrevious")}
        disabled={!result.resultCount}
        onClick={previous}
      >
        <ChevronUp />
      </Button>
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label={t("workspace.terminal.findNext")}
        disabled={!result.resultCount}
        onClick={next}
      >
        <ChevronDown />
      </Button>
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label={t("workspace.terminal.findClose")}
        onClick={close}
      >
        <X />
      </Button>
    </div>
  );
}
