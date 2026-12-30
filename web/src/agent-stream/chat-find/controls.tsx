import { ChevronDown, ChevronUp, Search, X } from "lucide-react";
import { useCallback, type ChangeEvent, type KeyboardEvent, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { isImeComposingKeyboardEvent } from "@/keyboard/ime";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";

export function ChatFindControls({
  enabled,
  highlightName,
  open,
  opener,
  input,
  query,
  status,
  navigable,
  failed,
  onOpen,
  onQuery,
  onMove,
  onClose,
  onRetry,
}: {
  enabled: boolean;
  highlightName: string;
  open: boolean;
  opener: RefObject<HTMLButtonElement | null>;
  input: RefObject<HTMLInputElement | null>;
  query: string;
  status: string;
  navigable: boolean;
  failed: boolean;
  onOpen: () => void;
  onQuery: (query: string) => void;
  onMove: (direction: number) => void;
  onClose: () => void;
  onRetry: () => void;
}) {
  const { t } = useTranslation();
  const closeOnEscape = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      if (isImeComposingKeyboardEvent(event.nativeEvent) || event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      onClose();
    },
    [onClose],
  );
  const changeQuery = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onQuery(event.target.value),
    [onQuery],
  );
  const moveOnEnter = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (isImeComposingKeyboardEvent(event.nativeEvent) || event.key !== "Enter") return;
      event.preventDefault();
      if (navigable) onMove(event.shiftKey ? -1 : 1);
    },
    [navigable, onMove],
  );
  const previous = useCallback(() => onMove(-1), [onMove]);
  const next = useCallback(() => onMove(1), [onMove]);
  if (!enabled) return null;
  return (
    <div className="absolute inset-x-2 top-2 z-10 flex justify-end pointer-events-none sm:left-auto sm:right-4">
      {!open ? (
        <Button
          className="pointer-events-auto bg-background"
          variant="ghost"
          size="icon-sm"
          ref={opener}
          type="button"
          aria-label={t("agentStream.find.label")}
          onClick={onOpen}
        >
          <Search aria-hidden="true" />
        </Button>
      ) : (
        <div
          className="pointer-events-auto min-w-0 max-w-full rounded-md border bg-popover p-1 text-popover-foreground shadow-md"
          onKeyDown={closeOnEscape}
        >
          <style>{`::highlight(${highlightName}) { background: #facc15; color: #1c1917; }`}</style>
          <div className="flex min-w-0 items-center gap-1">
            <Input
              className="h-8 min-w-0 sm:w-48"
              ref={input}
              type="search"
              aria-label={t("agentStream.find.label")}
              placeholder={t("agentStream.find.placeholder")}
              value={query}
              maxLength={512}
              onChange={changeQuery}
              onKeyDown={moveOnEnter}
            />
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              disabled={!navigable}
              aria-label={t("agentStream.find.previous")}
              onClick={previous}
            >
              <ChevronUp aria-hidden="true" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              disabled={!navigable}
              aria-label={t("agentStream.find.next")}
              onClick={next}
            >
              <ChevronDown aria-hidden="true" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={t("agentStream.find.close")}
              onClick={onClose}
            >
              <X aria-hidden="true" />
            </Button>
          </div>
          <div className="flex min-w-0 items-center justify-between gap-2 px-1 text-xs text-muted-foreground">
            <span className="min-w-0 wrap-break-word" role="status" data-testid="chat-find-status">
              {status}
            </span>
            {failed && (
              <Button type="button" variant="ghost" size="sm" onClick={onRetry}>
                {t("agentStream.find.retry")}
              </Button>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
