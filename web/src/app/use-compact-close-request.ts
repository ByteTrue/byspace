import { useEffect } from "react";
import { useStableEvent } from "@/lib/use-stable-event";

declare const CloseWatcher: new () => EventTarget & { destroy(): void };

// A system close request comes after the IME dismisses. Do not synthesize history entries.
export function useCompactCloseRequest(active: boolean, close: () => void) {
  const onClose = useStableEvent(close);
  useEffect(() => {
    if (!active || typeof CloseWatcher === "undefined") return;
    const watcher = new CloseWatcher();
    watcher.addEventListener("close", onClose);
    return () => watcher.destroy();
  }, [active, onClose]);
}
