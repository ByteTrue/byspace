// @vitest-environment jsdom
import { act, createElement, type KeyboardEvent } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it, vi } from "vitest";
import { ComposerTrackBar, ComposerTrackPill, handleTrackNavigation } from "./tracks";
import { ComposerDiffStatPill } from "./diff-stat-pill";
import { DiffStat } from "@/widgets/diff-stat";

function dispatch(target: HTMLElement, currentTarget: HTMLElement, key: string) {
  let prevented = false;
  handleTrackNavigation({
    key,
    target,
    currentTarget,
    preventDefault: () => {
      prevented = true;
    },
  } as unknown as KeyboardEvent<HTMLDivElement>);
  return prevented;
}

describe("composer track presentation", () => {
  it("keeps non-overflowing accessories opaque without an edge mask", () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    const container = document.createElement("div");
    const root = createRoot(container);
    act(() => {
      root.render(createElement(ComposerTrackBar, null, createElement("span", null, "+2.9k -225")));
    });

    const track = container.querySelector<HTMLElement>("[data-testid=composer-track-bar] > div");
    expect(track?.className).toContain("overflow-x-auto");
    expect(track?.className).not.toContain("mask-image");

    act(() => root.unmount());
    vi.unstubAllGlobals();
  });

  it("matches track pill and diff stat pill sizing and weight while leaving standalone DiffStat normal", () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    const container = document.createElement("div");
    const root = createRoot(container);
    act(() => {
      root.render(
        <ComposerTrackBar>
          <ComposerTrackPill
            segments={[{ bucket: "failed", text: "3 failed" }]}
            panelTitle="Subagents"
            testID="subagents-track"
          >
            <div>row</div>
          </ComposerTrackPill>
          <ComposerDiffStatPill additions={918} deletions={317} onPress={() => {}} />
          <DiffStat additions={1} deletions={2} testID="meta-diff-stat" />
        </ComposerTrackBar>,
      );
    });

    const trackPill = container.querySelector<HTMLElement>("[data-testid=subagents-track]");
    const diffPill = container.querySelector<HTMLElement>("[data-testid=composer-diff-stat-pill]");
    const diffPillText = diffPill?.querySelector("span");
    const metaDiff = container.querySelector<HTMLElement>("[data-testid=meta-diff-stat]");

    expect(trackPill?.dataset.size).toBe("sm");
    expect(diffPill?.dataset.size).toBe("sm");
    expect(diffPillText?.className).toContain("font-medium");
    expect(diffPillText?.className).toContain("tabular-nums");
    expect(metaDiff?.className).toContain("font-normal");

    act(() => root.unmount());
    vi.unstubAllGlobals();
  });
});

describe("composer track keyboard navigation", () => {
  it("moves between rows, wraps, and honors Home and End", () => {
    const panel = document.createElement("div");
    document.body.appendChild(panel);
    const rows = [0, 1, 2].map(() => {
      const row = document.createElement("div");
      row.tabIndex = -1;
      row.dataset.composerTrackRow = "";
      panel.appendChild(row);
      return row;
    });
    rows[0]!.tabIndex = 0;
    expect(dispatch(rows[0]!, panel, "ArrowDown")).toBe(true);
    expect(document.activeElement).toBe(rows[1]);
    expect(rows.map((row) => row.tabIndex)).toEqual([-1, 0, -1]);
    dispatch(rows[1], panel, "End");
    expect(document.activeElement).toBe(rows[2]);
    dispatch(rows[2], panel, "ArrowDown");
    expect(document.activeElement).toBe(rows[0]);
    dispatch(rows[0], panel, "ArrowUp");
    expect(document.activeElement).toBe(rows[2]);
    dispatch(rows[2]!, panel, "Home");
    expect(document.activeElement).toBe(rows[0]);
    expect(rows.map((row) => row.tabIndex)).toEqual([0, -1, -1]);
  });

  it("moves focus away from a disabled row and clears its tab stop", () => {
    const panel = document.createElement("div");
    document.body.appendChild(panel);
    const disabled = document.createElement("button");
    const enabled = document.createElement("button");
    disabled.setAttribute("aria-disabled", "true");
    for (const row of [disabled, enabled]) {
      row.dataset.composerTrackRow = "";
      row.tabIndex = 0;
      panel.appendChild(row);
    }
    disabled.focus();
    expect(dispatch(disabled, panel, "ArrowDown")).toBe(true);
    expect(document.activeElement).toBe(enabled);
    expect(disabled.tabIndex).toBe(-1);
    expect(enabled.tabIndex).toBe(0);
  });
});
