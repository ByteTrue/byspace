import { useEffect, type RefObject } from "react";
import { useExplorerRevealStore } from "./reveal-request";

/**
 * Scrolls the DOM Files tree to the entry a reveal asked for, once the tree is rendered and holds
 * the row.
 */
export function useScrollToRevealedEntry({
  stateKey,
  listRef,
  rowPaths,
}: {
  stateKey: string | null;
  listRef: RefObject<HTMLDivElement | null>;
  rowPaths: readonly (string | null)[];
}): void {
  const requestedPath = useExplorerRevealStore((state) =>
    stateKey ? (state.pathByStateKey[stateKey] ?? null) : null,
  );
  const index = requestedPath === null ? -1 : rowPaths.indexOf(requestedPath);

  useEffect(() => {
    if (!stateKey || index < 0) return;
    const frame = requestAnimationFrame(() => {
      const container = listRef.current;
      if (!container || container.clientHeight === 0) return;
      const rowEl = container.querySelector<HTMLElement>(
        `[data-testid="file-explorer-row-${index}"]`,
      );
      rowEl?.scrollIntoView({ block: "center" });
      useExplorerRevealStore.getState().consume(stateKey);
    });
    return () => cancelAnimationFrame(frame);
  }, [index, listRef, stateKey]);
}
