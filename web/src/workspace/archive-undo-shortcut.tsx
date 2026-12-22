import { useEffect } from "react";
import { hasActiveWebOverlay } from "@/lib/overlay-root";
import { workspaceArchiveUndo } from "./archive-undo";

const EDITOR_SELECTOR =
  "input, textarea, select, [contenteditable]:not([contenteditable='false']), .cm-editor, .monaco-editor, .xterm, [data-testid='terminal-surface']";

/** Bubble after editors have handled their own Undo; never claim editable or terminal focus. */
export function listenForWorkspaceArchiveUndo(host: Window, undo: () => boolean): () => void {
  function keydown(event: KeyboardEvent): void {
    const modifiedUndo = (event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "z";
    const unavailable =
      event.defaultPrevented || event.isComposing || event.repeat || event.altKey || event.shiftKey;
    if (!modifiedUndo || unavailable || hasActiveWebOverlay()) return;
    const focused = host.document.activeElement;
    if (focused?.closest(EDITOR_SELECTOR)) return;
    if (
      event
        .composedPath()
        .some((target) => target instanceof Element && target.closest(EDITOR_SELECTOR))
    )
      return;
    if (undo()) event.preventDefault();
  }
  host.addEventListener("keydown", keydown);
  return () => host.removeEventListener("keydown", keydown);
}

export function WorkspaceArchiveUndoShortcutHost(): null {
  useEffect(() => listenForWorkspaceArchiveUndo(window, workspaceArchiveUndo.undoLatest), []);
  return null;
}
