import { useSyncExternalStore } from "react";

type PointerSource = Pick<MediaQueryList, "matches" | "addEventListener" | "removeEventListener">;

export function createHardwareKeyboardPresence(
  pointer: PointerSource | null,
  events: EventTarget | null,
) {
  let observedKeyboard = false;
  const listeners = new Set<() => void>();
  const notify = () => {
    for (const listener of listeners) listener();
  };
  const onKeyDown = (event: Event) => {
    if (!(event instanceof KeyboardEvent) || event.isComposing) return;
    if (observedKeyboard || !(event.altKey || event.ctrlKey || event.metaKey || event.shiftKey))
      return;
    observedKeyboard = true;
    notify();
  };
  return {
    getSnapshot: () => observedKeyboard || pointer?.matches === true,
    subscribe(listener: () => void) {
      listeners.add(listener);
      if (listeners.size === 1) {
        pointer?.addEventListener("change", notify);
        events?.addEventListener("keydown", onKeyDown, true);
      }
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
          pointer?.removeEventListener("change", notify);
          events?.removeEventListener("keydown", onKeyDown, true);
        }
      };
    },
  };
}

const browser = typeof window === "undefined" ? null : window;
const finePointer = browser?.matchMedia?.("(hover: hover) and (pointer: fine)") ?? null;
export const hardwareKeyboardPresence = createHardwareKeyboardPresence(finePointer, browser);

export function useHardwareKeyboardPresent(): boolean {
  return useSyncExternalStore(
    hardwareKeyboardPresence.subscribe,
    hardwareKeyboardPresence.getSnapshot,
    () => false,
  );
}

export const useKeyboardShortcutsAvailable = useHardwareKeyboardPresent;
