import {
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
  type RefObject,
} from "react";
import { useTranslation } from "react-i18next";
import { Keyboard, KeyboardOff, Minimize2, Redo2, Undo2 } from "lucide-react";
import { isImeComposingKeyboardEvent } from "@/keyboard/ime";
import { Sheet, SheetContent, SheetTitle } from "@/ui/sheet";
import { Button } from "@/ui/button";
import { EditingTextInput, type EditingTextInputHandle } from "@/composer/text-input";
import type { ComposerInputSnapshot } from "./input";

import { useStableEvent } from "@/lib/use-stable-event";

// Ignore small differences from browser chrome and viewport rounding.
const MIN_KEYBOARD_RESIZE = 120;

interface Props {
  initial: ComposerInputSnapshot;
  editorRef: RefObject<EditingTextInputHandle | null>;
  disabled: boolean;
  onClose: () => void;
  onChange: (text: string) => void;
  onKeyDown: (event: ReactKeyboardEvent<HTMLInputElement & HTMLTextAreaElement>) => void;
  onSelectionChange: () => void;
  onComposing: (composing: boolean) => void;
  composing: boolean;
  primaryAction: ReactNode;
  attachButton: ReactNode;
  attachments: ReactNode;
}

export function CompactEditor({
  initial,
  editorRef,
  disabled,
  onClose,
  onChange,
  onKeyDown,
  onSelectionChange,
  composing,
  onComposing,
  primaryAction,
  attachButton,
  attachments,
}: Props) {
  const { t } = useTranslation();
  const sheet = useRef<HTMLDivElement>(null);
  const [focused, setFocused] = useState(false);
  const [keyboardDismissed, setKeyboardDismissed] = useState(false);
  const keyboardVisible = focused && !keyboardDismissed;
  const [canUndo, setCanUndo] = useState(false);
  const [canRedo, setCanRedo] = useState(false);

  // The on-screen keyboard changes the visual viewport without changing dvh on iOS.
  useLayoutEffect(() => {
    const viewport = window.visualViewport;
    if (!viewport) return;
    let width = viewport.width;
    let height = viewport.height;
    function fit() {
      if (!sheet.current || !viewport || viewport.height <= 0) return;
      sheet.current.style.height = viewport.height + "px";
      sheet.current.style.top = viewport.offsetTop + "px";

      // Android Back leaves the textarea focused. With resizes-content even
      // innerHeight follows the IME, so measure the change across animation frames.
      if (!navigator.maxTouchPoints) return;
      if (viewport.width !== width || height <= 0) {
        width = viewport.width;
        height = viewport.height;
        setKeyboardDismissed(false);
      } else if (Math.abs(viewport.height - height) >= MIN_KEYBOARD_RESIZE) {
        setKeyboardDismissed(viewport.height > height);
        height = viewport.height;
      }
    }
    fit();
    viewport.addEventListener("resize", fit);
    viewport.addEventListener("scroll", fit);
    return () => {
      viewport.removeEventListener("resize", fit);
      viewport.removeEventListener("scroll", fit);
    };
  }, []);

  // Keep browser undo grouping, IME commits and hardware shortcuts on the same stack.
  function refreshHistory() {
    if (!editorRef.current?.isFocused()) return;
    setCanUndo(document.queryCommandEnabled("undo"));
    setCanRedo(document.queryCommandEnabled("redo"));
  }
  function history(command: "undo" | "redo") {
    editorRef.current?.focus();
    if (!editorRef.current?.isFocused() || composing || disabled) return;
    if (document.queryCommandEnabled(command)) document.execCommand(command);
    refreshHistory();
  }
  const close = useStableEvent(() => {
    onSelectionChange();
    onClose();
  });
  const handleEscapeKeyDown = useStableEvent((event: KeyboardEvent) => {
    if (composing || isImeComposingKeyboardEvent(event)) event.preventDefault();
  });
  const handleOpenAutoFocus = useStableEvent((event: Event) => {
    event.preventDefault();
    const input = editorRef.current?.getNativeRef();
    input?.focus();
    input?.setSelectionRange(
      initial.selection.start,
      initial.selection.end,
      initial.selection.direction,
    );
    refreshHistory();
  });
  const keepFocus = useStableEvent((event: React.MouseEvent) => event.preventDefault());
  const undo = useStableEvent(() => history("undo"));
  const redo = useStableEvent(() => history("redo"));
  const toggleKeyboard = useStableEvent(() => {
    const editor = editorRef.current;
    // Refocusing an already focused textarea is a no-op in Chrome. Renew focus
    // within the tap, never during a viewport change or an IME animation.
    if (editor?.isFocused()) editor.blur();
    if (!keyboardVisible) editor?.focus();
  });
  const handleChangeText = useStableEvent((text: string) => {
    onChange(text);
    queueMicrotask(refreshHistory);
  });
  const handleFocus = useStableEvent(() => {
    setFocused(true);
    refreshHistory();
  });
  const handleBlur = useStableEvent(() => {
    onSelectionChange();
    setFocused(false);
  });
  const handleCompositionStart = useStableEvent(() => onComposing(true));
  const handleCompositionEnd = useStableEvent(() => onComposing(false));
  return (
    <Sheet open onOpenChange={close}>
      <SheetContent
        ref={sheet}
        side="bottom"
        showCloseButton={false}
        aria-describedby={undefined}
        onEscapeKeyDown={handleEscapeKeyDown}
        onOpenAutoFocus={handleOpenAutoFocus}
        className="gap-2 px-3 pt-[max(0.5rem,env(safe-area-inset-top))] pb-[max(0.5rem,env(safe-area-inset-bottom))] data-[side=bottom]:h-dvh"
        data-testid="compact-message-editor"
      >
        <div className="flex shrink-0 items-center justify-between">
          <SheetTitle className="sr-only">{t("composer.input.expand")}</SheetTitle>
          <Button
            type="button"
            size="icon"
            variant="ghost"
            onClick={close}
            aria-label={t("composer.input.collapse")}
          >
            <Minimize2 />
          </Button>
          <Button
            type="button"
            size="icon"
            variant="ghost"
            disabled={disabled || composing || !canUndo}
            onMouseDown={keepFocus}
            onClick={undo}
            aria-label={t("composer.input.undo")}
          >
            <Undo2 />
          </Button>
          <Button
            type="button"
            size="icon"
            variant="ghost"
            disabled={disabled || composing || !canRedo}
            onMouseDown={keepFocus}
            onClick={redo}
            aria-label={t("composer.input.redo")}
          >
            <Redo2 />
          </Button>
          {attachButton}
          <Button
            type="button"
            size="icon"
            variant="ghost"
            disabled={disabled}
            onMouseDown={keepFocus}
            onClick={toggleKeyboard}
            aria-label={t(
              keyboardVisible ? "composer.input.hideKeyboard" : "composer.input.showKeyboard",
            )}
          >
            {keyboardVisible ? <KeyboardOff /> : <Keyboard />}
          </Button>
          {primaryAction}
        </div>
        {attachments}
        <EditingTextInput
          ref={editorRef}
          initialValue={initial.text}
          multiline
          editable={!disabled}
          accessibilityLabel={t("composer.input.accessibilityLabel")}
          onChangeText={handleChangeText}
          onKeyDown={onKeyDown}
          onFocus={handleFocus}
          onBlur={handleBlur}
          onCompositionStart={handleCompositionStart}
          onCompositionEnd={handleCompositionEnd}
          onSelectionChange={onSelectionChange}
          enterKeyHint="enter"
          className="min-h-0 w-full flex-1 resize-none overflow-y-auto bg-transparent text-(length:--content-font-size) leading-[1.4] outline-none"
        />
      </SheetContent>
    </Sheet>
  );
}
