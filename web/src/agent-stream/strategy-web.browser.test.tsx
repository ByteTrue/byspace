import React from "react";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it } from "vitest";
import type { StreamItem } from "@/types/stream";
import type { StreamViewportHandle } from "./strategy";
import { createWebStreamStrategy } from "./strategy-web";

function nextFrame(): Promise<void> {
  return new Promise((resolve) => requestAnimationFrame(() => resolve()));
}

function userMessage(index: number): StreamItem {
  return {
    kind: "user_message",
    id: `message-${index}`,
    text: `Message ${index}`,
    timestamp: new Date(`2026-04-20T00:00:${String(index % 60).padStart(2, "0")}.000Z`),
  };
}

describe("createWebStreamStrategy in the browser", () => {
  let root: ReturnType<typeof createRoot> | null = null;
  let container: HTMLDivElement | null = null;

  afterEach(() => {
    root?.unmount();
    root = null;
    container?.remove();
    container = null;
  });

  it("measures virtualized history rows without recursive rerenders", async () => {
    let rowRenderCount = 0;
    const strategy = createWebStreamStrategy({ isMobileBreakpoint: true });
    const historyVirtualized = Array.from({ length: 16 }, (_, index) => userMessage(index));
    container = document.createElement("div");
    container.style.width = "400px";
    container.style.height = "300px";
    document.body.appendChild(container);
    root = createRoot(container);

    flushSync(() => {
      root?.render(
        strategy.render({
          agentId: "agent",
          segments: {
            historyVirtualized,
            historyMounted: [],
            liveHead: [],
          },
          boundary: {
            hasVirtualizedHistory: true,
            hasMountedHistory: false,
            hasLiveHead: false,
          },
          renderers: {
            estimateHistoryRowHeight: () => 120,
            renderHistoryVirtualizedRow: (item) => {
              rowRenderCount += 1;
              return <div style={{ height: 24 }}>{item.id}</div>;
            },
            renderHistoryMountedRow: (item) => <div>{item.id}</div>,
            renderLiveHeadRow: (item) => <div>{item.id}</div>,
            renderLiveAuxiliary: () => null,
          },
          listEmptyComponent: null,
          viewportRef: React.createRef<StreamViewportHandle>(),
          routeBottomAnchorRequest: null,
          isAuthoritativeHistoryReady: true,
          onNearBottomChange: () => {},
          onNearHistoryStart: () => true,
          isLoadingOlderHistory: false,
          hasOlderHistory: false,
          olderHistoryProgressKey: null,
          scrollEnabled: true,
        }),
      );
    });
    await nextFrame();

    expect(rowRenderCount).toBeGreaterThan(0);
    expect(rowRenderCount).toBeLessThanOrEqual(historyVirtualized.length);
  });
});
