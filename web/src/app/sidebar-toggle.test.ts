import { describe, expect, it } from "vitest";
import { resolveLeftSidebarToggleOwner } from "./sidebar-toggle";

describe("resolveLeftSidebarToggleOwner", () => {
  it("gives the toggle to mobile regardless of desktop expansion or focus state", () => {
    expect(
      resolveLeftSidebarToggleOwner({
        isCompact: true,
        isSidebarExpanded: true,
        isFocusModeEnabled: false,
        isRouteOwningSidebar: false,
      }),
    ).toBe("mobile");
    expect(
      resolveLeftSidebarToggleOwner({
        isCompact: true,
        isSidebarExpanded: false,
        isFocusModeEnabled: true,
        isRouteOwningSidebar: false,
      }),
    ).toBe("mobile");
  });

  it("hides the toggle in desktop focus mode and when a route owns the sidebar", () => {
    expect(
      resolveLeftSidebarToggleOwner({
        isCompact: false,
        isSidebarExpanded: false,
        isFocusModeEnabled: true,
        isRouteOwningSidebar: false,
      }),
    ).toBe("none");
    expect(
      resolveLeftSidebarToggleOwner({
        isCompact: false,
        isSidebarExpanded: true,
        isFocusModeEnabled: false,
        isRouteOwningSidebar: true,
      }),
    ).toBe("none");
  });

  it("hosts the desktop toggle in the sidebar when expanded and in the content header when collapsed", () => {
    expect(
      resolveLeftSidebarToggleOwner({
        isCompact: false,
        isSidebarExpanded: true,
        isFocusModeEnabled: false,
        isRouteOwningSidebar: false,
      }),
    ).toBe("sidebar");
    expect(
      resolveLeftSidebarToggleOwner({
        isCompact: false,
        isSidebarExpanded: false,
        isFocusModeEnabled: false,
        isRouteOwningSidebar: false,
      }),
    ).toBe("content");
  });
});
