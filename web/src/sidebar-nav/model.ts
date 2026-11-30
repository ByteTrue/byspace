import { z } from "zod";

export const BUILTIN_SIDEBAR_NAV_IDS = [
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
] as const;
export type BuiltinSidebarNavId = (typeof BUILTIN_SIDEBAR_NAV_IDS)[number];

/**
 * The items the Workspaces header carries as its own icon buttons.
 *
 * They are still builtins — same labels, same routes, same visibility switches — but their place
 * is fixed by the surface that draws them rather than by the nav rows' order, so the Sidebar
 * section in Appearance offers no Move up/down or compact toggle for them.
 */
export const HEADER_SIDEBAR_NAV_IDS = ["new-workspace", "history"] as const;
export type HeaderSidebarNavId = (typeof HEADER_SIDEBAR_NAV_IDS)[number];

export function isHeaderSidebarNavId(id: BuiltinSidebarNavId): id is HeaderSidebarNavId {
  return (HEADER_SIDEBAR_NAV_IDS as readonly string[]).includes(id);
}

/**
 * The entries drawn in the top sidebar region above the workspace list, in the user's stored order.
 *
 * New workspace + History live on the Workspaces header, so neither is in the top region or
 * reorderable among them.
 */
export function isMenuSidebarNavId(id: BuiltinSidebarNavId): boolean {
  return !isHeaderSidebarNavId(id);
}

/**
 * Items that default to being folded into the right-pinned "More" (`⋯`) overflow menu
 * (`compact: false`) rather than directly in the top icon toolbar (`compact: true`).
 */
export const DEFAULT_OVERFLOW_SIDEBAR_NAV_IDS = [
  "schedules",
  "tunnels",
  "import-session",
  "help",
] as const;

export function defaultSidebarNavItemCompact(id: BuiltinSidebarNavId): boolean {
  return !(DEFAULT_OVERFLOW_SIDEBAR_NAV_IDS as readonly string[]).includes(id);
}

/** Persisted shape. Array order is the display order. */
export const SidebarNavPreferenceSchema = z.object({
  key: z.string(),
  visible: z.boolean(),
  compact: z.boolean().optional(),
});
export type SidebarNavPreference = z.infer<typeof SidebarNavPreferenceSchema>;

export interface BuiltinSidebarNavItem {
  kind: "builtin";
  key: BuiltinSidebarNavId;
  id: BuiltinSidebarNavId;
  visible: boolean;
  compact: boolean;
}

export type SidebarNavItem = BuiltinSidebarNavItem;

const BUILTIN_LABEL_KEYS: Record<BuiltinSidebarNavId, string> = {
  "new-workspace": "sidebar.actions.newWorkspace",
  history: "sidebar.sections.sessions",
  "add-project": "sidebar.actions.addProject",
  search: "sidebar.sections.search",
  schedules: "sidebar.sections.schedules",
  tunnels: "sidebar.sections.tunnels",
  hosts: "sidebar.actions.hosts",
  "import-session": "importSession.title",
  help: "sidebar.help.sectionHelp",
  settings: "sidebar.actions.settings",
};

export function builtinSidebarNavLabelKey(id: BuiltinSidebarNavId): string {
  return BUILTIN_LABEL_KEYS[id];
}

/**
 * Shortcut action ids (`resolveShortcutKeysForAction`) for the builtins that have one.
 * Both the sidebar row and the Appearance settings row read the badge from here so the
 * two never disagree about which shortcut belongs to which item.
 */
const BUILTIN_SHORTCUT_ACTIONS: Record<BuiltinSidebarNavId, string | null> = {
  "new-workspace": "new-workspace",
  history: null,
  "add-project": "new-agent",
  search: "toggle-command-center",
  schedules: null,
  tunnels: null,
  hosts: null,
  "import-session": null,
  help: null,
  settings: "toggle-settings",
};

export function builtinSidebarNavShortcutAction(id: BuiltinSidebarNavId): string | null {
  return BUILTIN_SHORTCUT_ACTIONS[id];
}

function isBuiltinSidebarNavId(key: string): key is BuiltinSidebarNavId {
  return (BUILTIN_SIDEBAR_NAV_IDS as readonly string[]).includes(key);
}

export function resolveSidebarNavItems(input: {
  preferences: readonly SidebarNavPreference[];
}): SidebarNavItem[] {
  const items: SidebarNavItem[] = [];
  const placed = new Set<string>();

  for (const preference of input.preferences) {
    if (placed.has(preference.key)) continue;
    if (isBuiltinSidebarNavId(preference.key)) {
      placed.add(preference.key);
      items.push({
        kind: "builtin",
        key: preference.key,
        id: preference.key,
        visible: preference.visible,
        compact: preference.compact ?? defaultSidebarNavItemCompact(preference.key),
      });
    }
  }

  for (const id of BUILTIN_SIDEBAR_NAV_IDS) {
    if (placed.has(id)) continue;
    items.push({
      kind: "builtin",
      key: id,
      id,
      visible: true,
      compact: defaultSidebarNavItemCompact(id),
    });
  }
  return items;
}

/**
 * Resolved items lead; entries for keys that are not currently available follow
 * so an unrelated edit does not erase them.
 */
function toPreferences(
  items: readonly SidebarNavItem[],
  previous: readonly SidebarNavPreference[],
): SidebarNavPreference[] {
  const remaining = items.map(({ id, key, visible, compact }) =>
    compact === defaultSidebarNavItemCompact(id) ? { key, visible } : { key, visible, compact },
  );
  const availableKeys = new Set<string>(remaining.map((preference) => preference.key));
  const preferences: SidebarNavPreference[] = [];
  const seenPrevious = new Set<string>();

  for (const preference of previous) {
    if (seenPrevious.has(preference.key)) continue;
    seenPrevious.add(preference.key);

    if (availableKeys.has(preference.key)) {
      const next = remaining.shift();
      if (next) preferences.push(next);
      continue;
    }

    preferences.push(
      preference.compact === undefined
        ? { key: preference.key, visible: preference.visible }
        : { key: preference.key, visible: preference.visible, compact: preference.compact },
    );
  }

  preferences.push(...remaining);
  return preferences;
}

export function setSidebarNavItemVisible(input: {
  items: readonly SidebarNavItem[];
  key: string;
  visible: boolean;
  previous: readonly SidebarNavPreference[];
}): SidebarNavPreference[] {
  const items = input.items.map((item) =>
    item.key === input.key ? { ...item, visible: input.visible } : item,
  );
  return toPreferences(items, input.previous);
}

export function setSidebarNavItemCompact(input: {
  items: readonly SidebarNavItem[];
  key: string;
  compact: boolean;
  previous: readonly SidebarNavPreference[];
}): SidebarNavPreference[] {
  const items = input.items.map((item) =>
    item.key === input.key && isMenuSidebarNavId(item.id)
      ? { ...item, compact: input.compact }
      : item,
  );
  return toPreferences(items, input.previous);
}

/**
 * Moves one entry within the top sidebar region's run.
 *
 * The header's items keep their slots, so an "up" that would have stepped past one of them lands
 * where it would have without them. That matters because the user cannot see the header items in
 * this list: an up that moved an entry past an invisible neighbour would look like nothing
 * happened.
 */
export function moveSidebarNavItem(input: {
  items: readonly SidebarNavItem[];
  key: string;
  direction: "up" | "down";
  previous: readonly SidebarNavPreference[];
}): SidebarNavPreference[] {
  const reorderable = input.items.filter((item) => isMenuSidebarNavId(item.id));
  const from = reorderable.findIndex((item) => item.key === input.key);
  const to = input.direction === "up" ? from - 1 : from + 1;
  const canMove = from !== -1 && to >= 0 && to < reorderable.length;
  if (!canMove) {
    return toPreferences(input.items, input.previous);
  }
  const reordered = [...reorderable];
  const [moved] = reordered.splice(from, 1);
  reordered.splice(to, 0, moved);

  let cursor = 0;
  const items = input.items.map((item) =>
    !isMenuSidebarNavId(item.id) ? item : reordered[cursor++],
  );
  return toPreferences(items, input.previous);
}
