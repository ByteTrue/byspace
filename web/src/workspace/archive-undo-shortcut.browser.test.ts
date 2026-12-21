import { afterEach, expect, it } from "vitest";
import { listenForWorkspaceArchiveUndo } from "./archive-undo-shortcut";

const cleanups: Array<() => void> = [];
afterEach(() => {
  cleanups.splice(0).forEach((cleanup) => cleanup());
  document.body.replaceChildren();
});

it("only claims plain Cmd/Ctrl+Z outside editors while an archive is undoable", () => {
  let undone = 0;
  let available = true;
  cleanups.push(
    listenForWorkspaceArchiveUndo(window, () => {
      if (!available) return false;
      undone++;
      return true;
    }),
  );
  function press(target: HTMLElement, modifiers: Partial<KeyboardEventInit> = {}) {
    const event = new KeyboardEvent("keydown", {
      key: "z",
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
      ...modifiers,
    });
    target.dispatchEvent(event);
    return event.defaultPrevented;
  }
  for (const tag of ["input", "textarea", "select"]) {
    const editor = document.createElement(tag);
    document.body.append(editor);
    editor.focus();
    expect(press(editor)).toBe(false);
    editor.remove();
  }
  const editor = document.createElement("div");
  editor.contentEditable = "true";
  const child = document.createElement("span");
  editor.append(child);
  document.body.append(editor);
  expect(press(child)).toBe(false);
  editor.remove();
  const terminal = document.createElement("div");
  terminal.className = "xterm";
  document.body.append(terminal);
  expect(press(terminal)).toBe(false);
  terminal.remove();
  expect(press(document.body, { shiftKey: true })).toBe(false);
  expect(press(document.body, { isComposing: true })).toBe(false);
  expect(press(document.body)).toBe(true);
  expect(undone).toBe(1);
  available = false;
  expect(press(document.body, { ctrlKey: false, metaKey: true })).toBe(false);
  expect(undone).toBe(1);
});
