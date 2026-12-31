import { useLayoutEffect, useRef } from "react";
import { useFileDropContext } from "./context";
import type { FileDropSink } from "./types";

interface UseFileDropOptions {
  /** When true, the zone hides the backdrop and rejects drops atomically (e.g. while submitting). */
  disabled?: boolean;
  /** Suppress new drops without cancelling a mixed drop's own upload. */
  busy?: boolean;
  /** A draft change invalidates work already awaiting native resolution. */
  receiverKey?: string;
}

/**
 * Receive files dropped onto the surrounding FileDropZone. The sink is read through
 * a ref, so passing a fresh object every render neither re-registers nor re-renders.
 * No-ops when rendered without a FileDropZone ancestor.
 */
export function useFileDrop(sink: FileDropSink, options?: UseFileDropOptions): void {
  const ctx = useFileDropContext();
  const sinkRef = useRef(sink);
  useLayoutEffect(() => {
    sinkRef.current = sink;
  });
  const receiverKey = options?.receiverKey;
  const disabled = options?.disabled ?? false;

  const blockNewDrops = disabled || !!options?.busy;
  const registerSink = ctx?.registerSink;
  useLayoutEffect(() => {
    // Re-enabling creates a new registration. An old async result stays cancelled.
    if (!registerSink || disabled) return;
    if (receiverKey === undefined) return registerSink(() => sinkRef.current);
    // Stable for this registration only, with the latest committed handlers.
    const receiver: FileDropSink = {
      get onGenericFiles() {
        return sinkRef.current.onGenericFiles;
      },
      get onFiles() {
        return sinkRef.current.onFiles;
      },
    };
    return registerSink(() => receiver);
  }, [registerSink, receiverKey, disabled]);

  const suppressed = ctx?.suppressed;
  useLayoutEffect(() => {
    if (!suppressed) return;
    suppressed.value = blockNewDrops;
    return () => {
      suppressed.value = false;
    };
  }, [suppressed, blockNewDrops]);
}
