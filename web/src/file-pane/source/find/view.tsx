import { ChevronDown, ChevronRight, ChevronUp, X } from "lucide-react";
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type ChangeEvent,
  type RefObject,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { EditorView } from "@codemirror/view";
import { isImeComposingKeyboardEvent } from "@/keyboard/ime";
import { hasActiveWebOverlay } from "@/lib/overlay-root";
import { getShortcutOs } from "@/lib/shortcut-platform";
import { useStableEvent } from "@/lib/use-stable-event";
import { useIsPaneInteractive } from "@/panels/pane-context";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { useRetainedPanelActive } from "@/widgets/retained-panel";
import type { SourceFindModel } from "./model";

export function SourceFind({
  editor,
  model,
}: {
  editor: RefObject<EditorView | null>;
  model: SourceFindModel;
}) {
  const { t } = useTranslation();
  const interactive = useIsPaneInteractive();
  const active = useRetainedPanelActive();
  const snapshot = useSyncExternalStore(model.subscribe, model.getSnapshot, model.getSnapshot);
  const panel = snapshot?.panel;
  const [replaceExpanded, setReplaceExpanded] = useState(false);
  const queryInput = useRef<HTMLInputElement>(null);
  const replaceInput = useRef<HTMLInputElement>(null);

  const close = useStableEvent(() => {
    setReplaceExpanded(false);
    model.close();
  });
  const focusQuery = useStableEvent(() => {
    queryInput.current?.focus();
    queryInput.current?.select();
  });
  const toggleReplace = useStableEvent(() => setReplaceExpanded((expanded) => !expanded));
  const search = useStableEvent((event: ChangeEvent<HTMLInputElement>) =>
    model.setSearch(event.target.value),
  );
  const setReplacement = useStableEvent((event: ChangeEvent<HTMLInputElement>) =>
    model.setReplacement(event.target.value),
  );
  const previous = useStableEvent(() => model.navigate(true));
  const next = useStableEvent(() => model.navigate(false));
  const replace = useStableEvent(() => model.replace(false));
  const replaceAll = useStableEvent(() => model.replace(true));

  useLayoutEffect(() => {
    if (!panel) return;
    focusQuery();
  }, [focusQuery, panel]);

  useLayoutEffect(() => {
    if (!panel) return;
    model.setPhrases({
      "current match": t("panels.file.find.announceMatch"),
      "on line": t("panels.file.find.announceLine"),
      "replaced match on line $": t("panels.file.find.announceReplacement", { line: "$" }),
      "replaced $ matches": t("panels.file.find.announceReplacements", { total: "$" }),
    });
  }, [model, panel, t]);

  useLayoutEffect(() => {
    const view = editor.current;
    if (panel && view && model.getSnapshot()?.current) {
      // The top panel takes space from the editor's scroller.
      view.dispatch({ effects: EditorView.scrollIntoView(view.state.selection.main) });
    }
  }, [editor, model, panel, replaceExpanded]);

  useEffect(() => {
    if (!interactive || !active) return;

    function runAction(
      action: FindAction,
      event: KeyboardEvent,
      view: EditorView,
      inEditor: boolean,
    ): boolean {
      const target = event.target;
      const findPanel = model.getSnapshot()?.panel;
      const inFind = target instanceof Node && findPanel?.contains(target);

      if (action === "open") {
        if (!inEditor && !inFind && isOtherInput(target)) return false;
        model.open(view, !inFind);
        focusQuery();
        return true;
      }
      if (!inEditor && !inFind) return false;
      if (action === "navigate") {
        if (findPanel) model.navigate(event.shiftKey);
        else model.open(view, true);
        return true;
      }
      if (action === "close" && findPanel) {
        close();
        return true;
      }
      if (action === "enter" && target === queryInput.current) {
        model.navigate(event.shiftKey);
        return true;
      }
      if (action === "enter" && target === replaceInput.current && !event.shiftKey) {
        replace();
        return true;
      }
      return false;
    }

    function handle(event: KeyboardEvent, inEditor: boolean) {
      const action = getFindAction(event);
      const view = editor.current;
      if (!action || !view || isReserved(event, view)) return;
      if (runAction(action, event, view, inEditor)) {
        event.preventDefault();
        event.stopPropagation();
      }
    }

    function fromEditor(event: KeyboardEvent) {
      // Vim consumes Ctrl+F as Page Down. Intercept only in this editor.
      const target = event.target;
      if (target instanceof Node && editor.current?.contentDOM.contains(target))
        handle(event, true);
    }
    function fromDocument(event: KeyboardEvent) {
      handle(event, false);
    }
    document.addEventListener("keydown", fromEditor, true);
    document.addEventListener("keydown", fromDocument);
    return () => {
      document.removeEventListener("keydown", fromEditor, true);
      document.removeEventListener("keydown", fromDocument);
    };
  }, [active, close, editor, focusQuery, interactive, model, replace]);

  if (!snapshot) return null;
  const { panel: container, query, replacement, current, total, limited, readOnly } = snapshot;
  const totalLabel = limited ? `${total}+` : String(total);
  let status = "";
  if (query && !total) status = t("panels.file.find.noMatches");
  else if (current) status = t("panels.file.find.position", { current, total: totalLabel });
  else if (total) status = t("panels.file.find.total", { total: totalLabel });

  return createPortal(
    <div
      role="group"
      aria-label={t("panels.file.find.query")}
      className="ml-auto flex max-w-md flex-col gap-1 border-b bg-popover px-2 py-1.5 font-sans text-popover-foreground"
    >
      <div className="flex flex-wrap items-center justify-end gap-1">
        {!readOnly && (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("panels.file.find.toggleReplace")}
            aria-expanded={replaceExpanded}
            onClick={toggleReplace}
          >
            {replaceExpanded ? <ChevronDown /> : <ChevronRight />}
          </Button>
        )}
        <Input
          ref={queryInput}
          className="h-7 min-w-24 basis-36 grow"
          aria-label={t("panels.file.find.query")}
          placeholder={t("panels.file.find.query")}
          value={query}
          onChange={search}
        />
        <div className="flex items-center gap-1">
          <output
            aria-label={t("panels.file.find.matches")}
            className="px-1 text-xs tabular-nums whitespace-nowrap"
          >
            {status}
          </output>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("panels.file.find.previous")}
            disabled={!total}
            onClick={previous}
          >
            <ChevronUp />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("panels.file.find.next")}
            disabled={!total}
            onClick={next}
          >
            <ChevronDown />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("panels.file.find.close")}
            onClick={close}
          >
            <X />
          </Button>
        </div>
      </div>
      {!readOnly && replaceExpanded && (
        <div className="flex flex-wrap items-center justify-end gap-1">
          <Input
            ref={replaceInput}
            className="h-7 min-w-24 basis-36 grow"
            aria-label={t("panels.file.find.replacement")}
            placeholder={t("panels.file.find.replacement")}
            value={replacement}
            onChange={setReplacement}
          />
          <div className="flex gap-1">
            <Button type="button" variant="outline" size="sm" disabled={!total} onClick={replace}>
              {t("panels.file.find.replace")}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={!total}
              onClick={replaceAll}
            >
              {t("panels.file.find.replaceAll")}
            </Button>
          </div>
        </div>
      )}
    </div>,
    container,
  );
}

type FindAction = "open" | "close" | "navigate" | "enter";

function getFindAction(event: KeyboardEvent): FindAction | null {
  if (event.altKey) return null;
  const key = event.key.toLowerCase();
  if (key === "f" || key === "g") {
    const mac = getShortcutOs() === "mac";
    if (event.metaKey !== mac || event.ctrlKey === mac) return null;
    if (key === "g") return "navigate";
    return event.shiftKey ? null : "open";
  }
  const unmodified = !event.ctrlKey && !event.metaKey;
  if (key === "f3" && unmodified) return "navigate";
  if (key === "escape" && unmodified) return "close";
  if (key === "enter" && unmodified) return "enter";
  return null;
}

function isReserved(event: KeyboardEvent, view: EditorView): boolean {
  return (
    event.defaultPrevented ||
    isImeComposingKeyboardEvent(event) ||
    view.composing ||
    document.visibilityState !== "visible" ||
    !view.dom.getClientRects().length ||
    !!view.dom.closest("[inert]") ||
    hasActiveWebOverlay()
  );
}

function isOtherInput(target: EventTarget | null): boolean {
  return (
    target instanceof Element &&
    !!target.closest(
      'input, textarea, select, [contenteditable]:not([contenteditable="false"]), [role="textbox"], .cm-editor, .xterm',
    )
  );
}
