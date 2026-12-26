const INTERACTIVE_TARGET_SELECTOR = [
  "a",
  "button",
  "select",
  "[role='button']",
  "[role='link']",
  "[data-byspace-pane-focus-exempt='true']",
].join(", ");

interface ClosestTarget {
  closest(selector: string): unknown;
}

function isClosestTarget(value: unknown): value is ClosestTarget {
  return Boolean(
    value !== null &&
    (typeof value === "object" || typeof value === "function") &&
    "closest" in value &&
    typeof value.closest === "function",
  );
}

export function shouldFocusPaneFromEventTarget(
  target: EventTarget | ClosestTarget | null,
): boolean {
  if (!isClosestTarget(target)) {
    return true;
  }

  return !target.closest(INTERACTIVE_TARGET_SELECTOR);
}
