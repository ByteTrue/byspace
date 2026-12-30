import { useMemo } from "react";
import type { StreamItem } from "@/types/stream";
import type { StreamHistoryRowRevision } from "./strategy";

const historyRowDisplayVariants = new WeakMap<StreamItem, Map<string | boolean, StreamItem>>();

function getHistoryRowDisplayVariant(item: StreamItem, display: string | boolean): StreamItem {
  let variants = historyRowDisplayVariants.get(item);
  if (!variants) {
    variants = new Map();
    historyRowDisplayVariants.set(item, variants);
  }
  let row = variants.get(display);
  if (!row) {
    row = { ...item };
    variants.set(display, row);
  }
  return row;
}

// Item identity is the render signal for history rows: the row boundary in view.tsx bails out
// until its item changes. Every viewport runs its history through this hook so a history host
// whose tool-call group keeps updating from the live head, a group whose expanded state changed,
// or a breakpoint change reaches the row as a fresh identity. Unchanged rows keep their identity,
// which is what limits a live update to the rows it touched.
export function useRevisedHistoryRows(
  items: StreamItem[],
  revision: StreamHistoryRowRevision | undefined,
): StreamItem[] {
  const globalDisplayState = revision?.globalDisplayState ?? false;
  const displayStateById = revision?.displayStateById;
  const contentById = revision?.contentById;
  const globallyRevisedRows = useMemo(
    () => items.map((item) => getHistoryRowDisplayVariant(item, globalDisplayState)),
    [items, globalDisplayState],
  );
  const displayStateRevisedRows = useMemo(
    () => globallyRevisedRows.map((item) => (displayStateById?.has(item.id) ? { ...item } : item)),
    [globallyRevisedRows, displayStateById],
  );
  return useMemo(
    () => displayStateRevisedRows.map((item) => (contentById?.has(item.id) ? { ...item } : item)),
    [displayStateRevisedRows, contentById],
  );
}
