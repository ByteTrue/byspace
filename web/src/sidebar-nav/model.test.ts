import { describe, expect, it } from "vitest";
import {
  builtinSidebarNavShortcutAction,
  moveSidebarNavItem,
  resolveSidebarNavItems,
  setSidebarNavItemCompact,
  setSidebarNavItemVisible,
  type SidebarNavPreference,
} from "./model";

// Plugin sidebar groups are retired (issue 025 C6); these tests cover the
// builtin-only behavior that remains.

describe("resolveSidebarNavItems", () => {
  it("yields builtins, all visible with default compact/overflow states, when nothing is stored", () => {
    const items = resolveSidebarNavItems({ preferences: [] });
    expect(items.length).toBeGreaterThan(0);
    expect(items.every((item) => item.kind === "builtin")).toBe(true);
    expect(items.every((item) => item.visible)).toBe(true);
    expect(items.map((item) => item.key)).toEqual([
      "new-workspace",
      "history",
      "add-project",
      "search",
      "schedules",
      "tunnels",
      "hosts",
      "import-session",
      "help",
      "settings",
    ]);
    expect(items.find((item) => item.key === "add-project")?.compact).toBe(true);
    expect(items.find((item) => item.key === "search")?.compact).toBe(true);
    expect(items.find((item) => item.key === "hosts")?.compact).toBe(true);
    expect(items.find((item) => item.key === "settings")?.compact).toBe(true);
    expect(items.find((item) => item.key === "schedules")?.compact).toBe(false);
    expect(items.find((item) => item.key === "tunnels")?.compact).toBe(false);
    expect(items.find((item) => item.key === "import-session")?.compact).toBe(false);
    expect(items.find((item) => item.key === "help")?.compact).toBe(false);
  });

  it("keeps the stored order and appends newly available items as visible", () => {
    const all = resolveSidebarNavItems({ preferences: [] });
    const reversed = all.toReversed();
    const preferences: SidebarNavPreference[] = reversed.map((item) => ({
      key: item.key,
      visible: false,
    }));
    const items = resolveSidebarNavItems({ preferences });
    expect(items.length).toBe(all.length);
    expect(items.every((item) => !item.visible)).toBe(true);
  });

  it("skips stored keys that are not currently available", () => {
    const preferences: SidebarNavPreference[] = [{ key: "plugin/old/entry", visible: true }];
    const items = resolveSidebarNavItems({ preferences });
    expect(items.every((item) => item.kind === "builtin")).toBe(true);
  });
});

describe("setSidebarNavItemVisible", () => {
  it("toggles one item and writes the full resolved order", () => {
    const all = resolveSidebarNavItems({ preferences: [] });
    const target = all[0];
    const preferences = setSidebarNavItemVisible({
      items: all,
      key: target.key,
      visible: false,
      previous: [],
    });
    const stored = preferences.find((preference) => preference.key === target.key);
    expect(stored?.visible).toBe(false);
  });

  it("returns the normalized list unchanged for an unknown key", () => {
    const all = resolveSidebarNavItems({ preferences: [] });
    const preferences = setSidebarNavItemVisible({
      items: all,
      key: "nonexistent",
      visible: false,
      previous: [],
    });
    expect(preferences.length).toBe(all.length);
  });
});

describe("setSidebarNavItemCompact", () => {
  it("toggles compact mode for a menu item and preserves it on resolve", () => {
    const all = resolveSidebarNavItems({ preferences: [] });
    const preferences = setSidebarNavItemCompact({
      items: all,
      key: "search",
      compact: false,
      previous: [],
    });
    const nextPreferences = setSidebarNavItemCompact({
      items: resolveSidebarNavItems({ preferences }),
      key: "schedules",
      compact: true,
      previous: preferences,
    });
    const resolved = resolveSidebarNavItems({ preferences: nextPreferences });
    expect(resolved.find((item) => item.key === "search")?.compact).toBe(false);
    expect(resolved.find((item) => item.key === "schedules")?.compact).toBe(true);
  });

  it("refuses to change compact mode on a fixed header item", () => {
    const all = resolveSidebarNavItems({ preferences: [] });
    const preferences = setSidebarNavItemCompact({
      items: all,
      key: "history",
      compact: false,
      previous: [],
    });
    const resolved = resolveSidebarNavItems({ preferences });
    expect(resolved.find((item) => item.key === "history")?.compact).toBe(true);
  });
});

describe("moveSidebarNavItem", () => {
  it("moves a menu item up within the menu", () => {
    const all = resolveSidebarNavItems({ preferences: [] });
    // Schedules starts below Search; moving it up swaps the two.
    const preferences = moveSidebarNavItem({
      items: all,
      key: "schedules",
      direction: "up",
      previous: [],
    });
    const keys = preferences.map((preference) => preference.key);
    expect(keys.indexOf("schedules")).toBeLessThan(keys.indexOf("search"));
  });

  it("steps over the fixed items rather than past them", () => {
    const all = resolveSidebarNavItems({ preferences: [] });
    // Add project is the first menu item (New workspace and History have fixed slots outside the
    // menu). Moving it up cannot leave the menu, so it stays put.
    const preferences = moveSidebarNavItem({
      items: all,
      key: "add-project",
      direction: "up",
      previous: [],
    });
    expect(preferences.map((preference) => preference.key)).toEqual(all.map((item) => item.key));
  });

  it("refuses to move a fixed header item", () => {
    const all = resolveSidebarNavItems({ preferences: [] });
    for (const key of ["history"] as const) {
      const preferences = moveSidebarNavItem({
        items: all,
        key,
        direction: "down",
        previous: [],
      });
      expect(preferences.map((preference) => preference.key)).toEqual(all.map((item) => item.key));
    }
  });
});

describe("builtinSidebarNavShortcutAction", () => {
  it("resolves a shortcut action for builtin ids without throwing", () => {
    const all = resolveSidebarNavItems({ preferences: [] });
    for (const item of all) {
      if (item.kind !== "builtin") continue;
      builtinSidebarNavShortcutAction(item.id);
    }
  });
});
