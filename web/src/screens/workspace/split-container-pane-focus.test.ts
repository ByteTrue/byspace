import { describe, expect, it } from "vitest";
import { shouldFocusPaneFromEventTarget } from "@/screens/workspace/split-container-pane-focus";

describe("shouldFocusPaneFromEventTarget", () => {
  it("returns false for links and buttons", () => {
    expect(
      shouldFocusPaneFromEventTarget({
        closest: () => ({ tagName: "A" }),
      }),
    ).toBe(false);
    expect(
      shouldFocusPaneFromEventTarget({
        closest: () => ({ tagName: "BUTTON" }),
      }),
    ).toBe(false);
  });

  it("returns true for non-interactive pane content", () => {
    expect(
      shouldFocusPaneFromEventTarget({
        closest: () => null,
      }),
    ).toBe(true);
    expect(shouldFocusPaneFromEventTarget(null)).toBe(true);
  });

  it("returns true for composer text inputs so focusing the composer focuses the pane", () => {
    expect(
      shouldFocusPaneFromEventTarget({
        closest: (selector: string) => (selector.includes("input") ? { tagName: "INPUT" } : null),
      }),
    ).toBe(true);
  });
});
