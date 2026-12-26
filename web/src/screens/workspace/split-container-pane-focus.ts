const INTERACTIVE_TARGET_SELECTOR = [
  "a",
  "button",
  "select",
  "[role='button']",
  "[role='link']",
  "[data-byspace-pane-focus-exempt='true']",
].join(", ");

function isInteractiveTarget(
  target: EventTarget | null,
): target is EventTarget & { closest(selector: string): Element | null } {
  return target !== null && "closest" in target && typeof target.closest === "function";
}

export function shouldFocusPaneFromEventTarget(target: EventTarget | null): boolean {
  if (!isInteractiveTarget(target)) {
    return true;
  }

  return !target.closest(INTERACTIVE_TARGET_SELECTOR);
}
